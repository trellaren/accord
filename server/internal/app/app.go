// Package app is the Accord server: HTTP API, realtime gateway and storage.
package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/trellaren/accord/server/internal/sfu"
)

type Options struct {
	DataDir    string
	TrustProxy bool // Believe X-Forwarded-For and X-Forwarded-Proto.
	Voice      *sfu.SFU
	Web        fs.FS
}

type App struct {
	opts Options
	db   *sql.DB
	hub  *hub
	sfu  *sfu.SFU

	guildMu sync.Mutex
	guilds  map[string]*Guild

	settingsMu sync.RWMutex
	settings   Settings

	limits  *limiters
	uploads sync.Map // Upload id -> *sync.Mutex, held while a chunk is written.
	sweep   chan struct{}
	stop    context.CancelFunc
}

func New(opts Options) (*App, error) {
	for _, d := range []string{opts.DataDir, filepath.Join(opts.DataDir, "files")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	db, err := openDB(filepath.Join(opts.DataDir, "accord.db"))
	if err != nil {
		return nil, err
	}
	a := &App{
		opts: opts, db: db, sfu: opts.Voice, guilds: map[string]*Guild{},
		limits: &limiters{m: map[string]*limiter{}}, sweep: make(chan struct{}, 1),
	}
	a.hub = newHub(a)
	if err := a.loadSettings(); err != nil {
		db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stop = cancel
	go a.housekeeping(ctx)
	return a, nil
}

func (a *App) Close() error {
	a.stop()
	a.hub.closeAll()
	return a.db.Close()
}

func (a *App) housekeeping(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := a.sweepFiles(ctx); err != nil && ctx.Err() == nil {
			slog.Error("clean up files", "err", err)
		}
		if _, err := a.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < ?", time.Now().Unix()); err != nil && ctx.Err() == nil {
			slog.Error("clean up sessions", "err", err)
		}
		a.limits.prune()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.sweep:
		}
	}
}

func (a *App) sweepSoon() {
	select {
	case a.sweep <- struct{}{}:
	default:
	}
}

// ---- Settings ----

// Settings are instance-wide and edited in the admin panel. The defaults give
// everyone 550 MB uploads, 4000 character messages and 4K 60 fps streams.
type Settings struct {
	Name             string `json:"name"`
	Registration     string `json:"registration"`     // open, invite or closed
	MaxUploadBytes   int64  `json:"max_upload_bytes"` // 0 = unlimited, only through uncapped
	UserQuotaBytes   int64  `json:"user_quota_bytes"` // 0 = unlimited
	MaxMessageLength int    `json:"max_message_length"`
	MaxStreamHeight  int    `json:"max_stream_height"`
	MaxStreamFPS     int    `json:"max_stream_fps"`
	MaxStreamKbps    int    `json:"max_stream_kbps"`
}

// The highest limits an admin can set.
const (
	maxMessageLength = 20_000
	maxStreamHeight  = 4320
	maxStreamFPS     = 240
	maxStreamKbps    = 200_000
)

func defaultSettings() Settings {
	return Settings{
		Name: "Accord", Registration: "invite",
		MaxUploadBytes: 550 << 20, MaxMessageLength: 4000,
		MaxStreamHeight: 2160, MaxStreamFPS: 60, MaxStreamKbps: 50_000,
	}
}

func (s Settings) validate() error {
	switch {
	case strings.TrimSpace(s.Name) == "" || len(s.Name) > 100:
		return badRequest("The instance name must be 1 to 100 characters.")
	case s.Registration != "open" && s.Registration != "invite" && s.Registration != "closed":
		return badRequest("Unknown registration mode.")
	case s.MaxUploadBytes < 1<<20:
		return badRequest("The upload limit must be at least 1 MB.")
	case s.UserQuotaBytes < 0:
		return badRequest("The storage quota can't be negative.")
	case s.MaxMessageLength < 100 || s.MaxMessageLength > maxMessageLength:
		return badRequest("The message length must be 100 to 20,000 characters.")
	case s.MaxStreamHeight < 360 || s.MaxStreamHeight > maxStreamHeight:
		return badRequest("The stream resolution must be 360p to 4320p.")
	case s.MaxStreamFPS < 5 || s.MaxStreamFPS > maxStreamFPS:
		return badRequest("The stream frame rate must be 5 to 240.")
	case s.MaxStreamKbps < 500 || s.MaxStreamKbps > maxStreamKbps:
		return badRequest("The stream bitrate must be 500 to 200,000 kbps.")
	}
	return nil
}

// uncapped lifts every limit as far as Accord can go, for accounts an admin
// marked. Uploads are then bounded only by free disk space.
func (s Settings) uncapped() Settings {
	s.MaxUploadBytes, s.UserQuotaBytes = 0, 0
	s.MaxMessageLength = maxMessageLength
	s.MaxStreamHeight, s.MaxStreamFPS, s.MaxStreamKbps = maxStreamHeight, maxStreamFPS, maxStreamKbps
	return s
}

// configFor returns the settings with the limits that apply to one person.
func (a *App) configFor(uncapped bool) Settings {
	if uncapped {
		return a.config().uncapped()
	}
	return a.config()
}

func (a *App) loadSettings() error {
	s := defaultSettings()
	var raw string
	err := a.db.QueryRow("SELECT value FROM settings WHERE key = 'instance'").Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	} else if err == sql.ErrNoRows {
		err = nil
	}
	a.settings = s
	return err
}

func (a *App) config() Settings {
	a.settingsMu.RLock()
	defer a.settingsMu.RUnlock()
	return a.settings
}

func (a *App) saveSettings(ctx context.Context, s Settings) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('instance', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, string(raw)); err != nil {
		return err
	}
	a.settings = s
	return nil
}

// ---- Errors and HTTP helpers ----

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(msg string) error { return &httpError{http.StatusBadRequest, msg} }

var (
	errNotFound     = &httpError{http.StatusNotFound, "Not found."}
	errForbidden    = &httpError{http.StatusForbidden, "You don't have permission to do that."}
	errUnauthorized = &httpError{http.StatusUnauthorized, "Please log in."}
	errRateLimited  = &httpError{http.StatusTooManyRequests, "You're doing that too fast. Try again in a moment."}
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpError
	switch {
	case errors.As(err, &he):
	case errors.Is(err, sql.ErrNoRows):
		he = errNotFound
	default:
		if r.Context().Err() == nil {
			slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		he = &httpError{http.StatusInternalServerError, "Something went wrong on the server."}
	}
	writeJSON(w, he.status, map[string]string{"error": he.msg})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return badRequest("The request could not be read.")
	}
	return nil
}

func (a *App) clientIP(r *http.Request) string {
	if a.opts.TrustProxy {
		// The proxy appends the address it saw, so only the last entry is trustworthy.
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (a *App) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || a.opts.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https"
}

// ---- Rate limiting ----

type limiter struct {
	*rate.Limiter
	used time.Time
}

type limiters struct {
	mu sync.Mutex
	m  map[string]*limiter
}

// allow permits burst actions at once, refilling one every interval.
func (l *limiters) allow(key string, burst int, every time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	lim := l.m[key]
	if lim == nil {
		lim = &limiter{Limiter: rate.NewLimiter(rate.Every(every), burst)}
		l.m[key] = lim
	}
	lim.used = time.Now()
	return lim.Allow()
}

func (l *limiters) prune() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range l.m {
		if time.Since(v.used) > time.Hour {
			delete(l.m, k)
		}
	}
}

// ---- Ids ----

var idEncoding = base32.NewEncoding("0123456789abcdefghjkmnpqrstvwxyz").WithPadding(base32.NoPadding)

var idState struct {
	sync.Mutex
	last [16]byte
}

// newID returns a 26 character id that sorts by creation time and has 80 random
// bits. Ids from one process always increase, even within a millisecond.
func newID() string {
	var b [16]byte
	ms := time.Now().UnixMilli()
	for i := range 6 {
		b[i] = byte(ms >> (40 - 8*i))
	}
	_, _ = rand.Read(b[6:])
	idState.Lock()
	defer idState.Unlock()
	if string(b[:6]) <= string(idState.last[:6]) {
		b = idState.last
		for i := 15; i >= 0; i-- {
			b[i]++
			if b[i] != 0 {
				break
			}
		}
	}
	idState.last = b
	return idEncoding.EncodeToString(b[:])
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return idEncoding.EncodeToString(b)
}
