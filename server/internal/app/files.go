package app

import (
	"context"
	"database/sql"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"
)

// Uploads are sent in chunks. That keeps memory flat for huge files, survives a
// dropped connection, and fits through proxies that cap request bodies (for
// example Cloudflare's 100 MB).
const (
	maxChunk      = 64 << 20
	maxAsset      = 25 << 20
	diskReserve   = 512 << 20
	abandonedHour = 24
)

func (a *App) filePath(id string) string { return filepath.Join(a.opts.DataDir, "files", id) }

func (a *App) createUpload(r *http.Request, me *session) (any, error) {
	var in struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	name := strings.Map(func(c rune) rune {
		if c < 32 || c == 127 || c == '/' || c == '\\' {
			return '_'
		}
		return c
	}, strings.ToValidUTF8(in.Name, "_"))
	name, err := cleanText(name, "The file name", 1, 255)
	if err != nil {
		return nil, err
	}
	cfg := a.configFor(me.Uncapped)
	if in.Size <= 0 {
		return nil, badRequest("That file is empty.")
	}
	if cfg.MaxUploadBytes > 0 && in.Size > cfg.MaxUploadBytes {
		return nil, &httpError{http.StatusRequestEntityTooLarge, "That file is larger than this instance allows."}
	}
	if !a.limits.allow("upload:"+me.ID, 60, 2*time.Second) {
		return nil, errRateLimited
	}
	if free, ok := freeDisk(a.opts.DataDir); ok && free < uint64(in.Size)+diskReserve {
		return nil, &httpError{http.StatusInsufficientStorage, "The server is running out of disk space."}
	}
	id := newID()
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		if cfg.UserQuotaBytes > 0 {
			var used int64
			if err := tx.QueryRow("SELECT COALESCE(SUM(size), 0) FROM files WHERE owner_id = ?", me.ID).Scan(&used); err != nil {
				return err
			}
			if used+in.Size > cfg.UserQuotaBytes {
				return &httpError{http.StatusInsufficientStorage, "You've used all of your storage on this instance."}
			}
		}
		_, err := tx.Exec("INSERT INTO files (id, owner_id, name, size, state, created_at) VALUES (?, ?, ?, ?, 'uploading', ?)",
			id, me.ID, name, in.Size, time.Now().Unix())
		return err
	})
	return map[string]any{"id": id}, err
}

// writeUpload appends one chunk at ?offset=N. Re-sending a chunk that already
// arrived is safe: the reply says where to continue from.
func (a *App) writeUpload(r *http.Request, me *session) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	lock, _ := a.uploads.LoadOrStore(id, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, &httpError{http.StatusConflict, "This file is already being uploaded."}
	}
	defer func() { mu.Unlock(); a.uploads.Delete(id) }()

	var name string
	var size, received int64
	if err := a.db.QueryRowContext(ctx, "SELECT name, size, received FROM files WHERE id = ? AND owner_id = ? AND state = 'uploading'",
		id, me.ID).Scan(&name, &size, &received); err != nil {
		return nil, err
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil {
		return nil, badRequest("Missing offset.")
	}
	if offset == received {
		f, err := os.OpenFile(a.filePath(id), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
		n, copyErr := io.Copy(f, io.LimitReader(r.Body, min(maxChunk, size-received)))
		if err := f.Close(); err != nil {
			return nil, err
		}
		received += n
		// Keep whatever arrived even if the connection dropped part way.
		if _, err := a.db.ExecContext(context.WithoutCancel(ctx), "UPDATE files SET received = ? WHERE id = ?", received, id); err != nil {
			return nil, err
		}
		if copyErr != nil {
			return nil, badRequest("The upload was interrupted.")
		}
	}
	if received == size {
		if err := a.finishUpload(ctx, id, name); err != nil {
			return nil, err
		}
	}
	return map[string]any{"received": received, "done": received == size}, nil
}

func (a *App) finishUpload(ctx context.Context, id, name string) error {
	f, err := os.Open(a.filePath(id))
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return err
	}
	// Trust the content first; use the extension only when sniffing is vague.
	kind := http.DetectContentType(head[:n])
	if kind == "application/octet-stream" || strings.HasPrefix(kind, "text/plain") {
		if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); strings.HasPrefix(byExt, "audio/") || strings.HasPrefix(byExt, "video/") {
			kind = byExt
		}
	}
	kind, _, _ = strings.Cut(kind, ";")
	var w, h int
	if strings.HasPrefix(kind, "image/") {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if c, _, err := image.DecodeConfig(f); err == nil {
			w, h = c.Width, c.Height
		}
	}
	_, err = a.db.ExecContext(ctx, "UPDATE files SET state = 'ready', mime = ?, width = ?, height = ? WHERE id = ?", kind, w, h, id)
	return err
}

func (a *App) cancelUpload(r *http.Request, me *session) (any, error) {
	id := r.PathValue("id")
	res, err := a.db.ExecContext(r.Context(), "DELETE FROM files WHERE id = ? AND owner_id = ? AND state IN ('uploading', 'ready')", id, me.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		_ = os.Remove(a.filePath(id))
	}
	return nil, nil
}

// claimAsset validates an upload for use as an avatar, icon, banner or emoji and
// stores its id in dst. A nil id leaves dst alone; an empty one clears it.
func claimAsset(tx *sql.Tx, userID string, id *string, dst *string) error {
	if id == nil || *id == *dst {
		return nil
	}
	if *id != "" {
		var kind string
		var size int64
		err := tx.QueryRow("SELECT mime, size FROM files WHERE id = ? AND owner_id = ? AND state = 'ready'", *id, userID).Scan(&kind, &size)
		if err != nil {
			return badRequest("That image wasn't uploaded correctly.")
		}
		if !inlineImage(kind) {
			return badRequest("Use a PNG, JPEG, GIF or WebP image.")
		}
		if size > maxAsset {
			return badRequest("Profile and server images can be up to 25 MB.")
		}
		if _, err := tx.Exec("UPDATE files SET state = 'asset' WHERE id = ?", *id); err != nil {
			return err
		}
	}
	*dst = *id
	return nil
}

func inlineImage(kind string) bool {
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	if err := a.download(w, r); err != nil {
		writeError(w, r, err)
	}
}

func (a *App) download(w http.ResponseWriter, r *http.Request) error {
	me, err := a.authenticate(r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	var owner, name, kind, state, channel string
	err = a.db.QueryRowContext(r.Context(), `SELECT f.owner_id, f.name, f.mime, f.state, COALESCE(m.channel_id, '')
		FROM files f LEFT JOIN messages m ON m.id = f.message_id WHERE f.id = ?`, id).
		Scan(&owner, &name, &kind, &state, &channel)
	if err != nil {
		return err
	}
	switch state {
	case "asset":
	case "attached":
		if channel == "" {
			return errNotFound
		}
		if _, err := a.access(r.Context(), me.ID, channel, PermView); err != nil {
			return err
		}
	case "ready":
		if owner != me.ID {
			return errNotFound
		}
	default:
		return errNotFound
	}
	f, err := os.Open(a.filePath(id))
	if err != nil {
		return err
	}
	defer f.Close()
	// Anything a browser could run (HTML, SVG...) is only ever offered as a download.
	disposition := "attachment"
	if inlineImage(kind) || strings.HasPrefix(kind, "video/") || strings.HasPrefix(kind, "audio/") {
		if r.URL.Query().Get("download") == "" {
			disposition = "inline"
		}
	} else {
		kind = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "default-src 'none'; media-src 'self'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("ETag", `"`+id+`"`) // Files never change, and this makes resumed range requests safe.
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// sweepFiles deletes uploads nobody finished or posted, and files whose message
// or owner no longer uses them.
func (a *App) sweepFiles(ctx context.Context) error {
	ids, err := list(ctx, a.db, scanString, `SELECT id FROM files f WHERE
		(state IN ('uploading', 'ready') AND created_at < ?)
		OR (state = 'attached' AND NOT EXISTS (SELECT 1 FROM messages WHERE id = f.message_id))
		OR (state = 'asset'
			AND NOT EXISTS (SELECT 1 FROM users WHERE avatar = f.id OR banner = f.id)
			AND NOT EXISTS (SELECT 1 FROM guilds WHERE icon = f.id OR banner = f.id)
			AND NOT EXISTS (SELECT 1 FROM emojis WHERE id = f.id))`,
		time.Now().Add(-abandonedHour*time.Hour).Unix())
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := os.Remove(a.filePath(id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if _, err := a.db.ExecContext(ctx, "DELETE FROM files WHERE id = ?", id); err != nil {
			return err
		}
	}
	return nil
}
