package app

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Attachment struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Mime   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type Reaction struct {
	Emoji string   `json:"emoji"`
	Users []string `json:"users"`
}

type Reply struct {
	ID      string `json:"id"`
	Author  User   `json:"author"`
	Content string `json:"content"`
}

type Message struct {
	ID          string       `json:"id"`
	ChannelID   string       `json:"channel_id"`
	Author      User         `json:"author"`
	Content     string       `json:"content"`
	ReplyTo     string       `json:"reply_to"`
	Reply       *Reply       `json:"reply"` // nil if the original was deleted.
	CreatedAt   int64        `json:"created_at"`
	EditedAt    int64        `json:"edited_at"`
	Pinned      bool         `json:"pinned"`
	Attachments []Attachment `json:"attachments"`
	Reactions   []Reaction   `json:"reactions"`
}

const maxAttachments = 10

var (
	mentionRE     = regexp.MustCompile(`<@([0-9a-z]{26})>`)
	everyoneRE    = regexp.MustCompile(`@(everyone|here)\b`)
	customEmojiRE = regexp.MustCompile(`^[A-Za-z0-9_]{2,32}:([0-9a-z]{26})$`)
	asciiWordRE   = regexp.MustCompile(`[A-Za-z<>&"/\\]`)
)

// queryMessages loads messages and everything attached to them, in the order
// the query returns.
func (a *App) queryMessages(ctx context.Context, where string, args ...any) ([]Message, error) {
	msgs, err := list(ctx, a.db, func(r *sql.Rows, m *Message) error {
		m.Attachments, m.Reactions = []Attachment{}, []Reaction{}
		return r.Scan(append(m.Author.fields(), &m.ID, &m.ChannelID, &m.Content, &m.ReplyTo, &m.CreatedAt, &m.EditedAt, &m.Pinned)...)
	}, "SELECT "+userCols+`, m.id, m.channel_id, m.content, m.reply_to, m.created_at, m.edited_at, m.pinned
		FROM messages m JOIN users u ON u.id = m.author_id `+where, args...)
	if err != nil || len(msgs) == 0 {
		return msgs, err
	}
	byID := map[string]*Message{}
	var ids, replies []string
	for i := range msgs {
		byID[msgs[i].ID] = &msgs[i]
		ids = append(ids, msgs[i].ID)
		if msgs[i].ReplyTo != "" {
			replies = append(replies, msgs[i].ReplyTo)
		}
	}
	ph, idArgs := placeholders(ids)

	type att struct {
		msg string
		Attachment
	}
	atts, err := list(ctx, a.db, func(r *sql.Rows, v *att) error {
		return r.Scan(&v.msg, &v.ID, &v.Name, &v.Size, &v.Mime, &v.Width, &v.Height)
	}, "SELECT message_id, id, name, size, mime, width, height FROM files WHERE message_id IN ("+ph+") ORDER BY id", idArgs...)
	if err != nil {
		return nil, err
	}
	for _, v := range atts {
		byID[v.msg].Attachments = append(byID[v.msg].Attachments, v.Attachment)
	}

	reacts, err := list(ctx, a.db, func(r *sql.Rows, v *[3]string) error { return r.Scan(&v[0], &v[1], &v[2]) },
		"SELECT message_id, emoji, user_id FROM reactions WHERE message_id IN ("+ph+") ORDER BY created_at, rowid", idArgs...)
	if err != nil {
		return nil, err
	}
	for _, v := range reacts {
		m := byID[v[0]]
		i := slices.IndexFunc(m.Reactions, func(r Reaction) bool { return r.Emoji == v[1] })
		if i < 0 {
			i = len(m.Reactions)
			m.Reactions = append(m.Reactions, Reaction{Emoji: v[1]})
		}
		m.Reactions[i].Users = append(m.Reactions[i].Users, v[2])
	}

	if len(replies) > 0 {
		ph, args := placeholders(replies)
		rs, err := list(ctx, a.db, func(r *sql.Rows, v *Reply) error {
			return r.Scan(append(v.Author.fields(), &v.ID, &v.Content)...)
		}, "SELECT "+userCols+", m.id, substr(m.content, 1, 200) FROM messages m JOIN users u ON u.id = m.author_id WHERE m.id IN ("+ph+")", args...)
		if err != nil {
			return nil, err
		}
		for i := range msgs {
			for j := range rs {
				if rs[j].ID == msgs[i].ReplyTo {
					msgs[i].Reply = &rs[j]
				}
			}
		}
	}
	return msgs, nil
}

func (a *App) oneMessage(ctx context.Context, id string) (*Message, error) {
	msgs, err := a.queryMessages(ctx, "WHERE m.id = ?", id)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, errNotFound
	}
	return &msgs[0], nil
}

// listMessages returns up to limit messages, oldest first. before, after and
// around take message ids; with none of them it returns the newest.
func (a *App) listMessages(r *http.Request, me *session) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	ac, err := a.access(ctx, me.ID, r.PathValue("cid"), PermView)
	if err != nil {
		return nil, err
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	cid := ac.channel.ID
	older := func(op, id string, n int) ([]Message, error) {
		ms, err := a.queryMessages(ctx, "WHERE m.channel_id = ? AND m.id "+op+" ? ORDER BY m.id DESC LIMIT ?", cid, id, n)
		slices.Reverse(ms)
		return ms, err
	}
	newer := func(id string, n int) ([]Message, error) {
		return a.queryMessages(ctx, "WHERE m.channel_id = ? AND m.id > ? ORDER BY m.id LIMIT ?", cid, id, n)
	}
	switch {
	case q.Get("around") != "":
		first, err := older("<=", q.Get("around"), limit/2)
		if err != nil {
			return nil, err
		}
		rest, err := newer(q.Get("around"), limit/2)
		return append(first, rest...), err
	case q.Get("after") != "":
		return newer(q.Get("after"), limit)
	case q.Get("before") != "":
		return older("<", q.Get("before"), limit)
	}
	return older("<", "~", limit) // "~" sorts after every id.
}

func (a *App) checkContent(me *session, content string, hasFiles bool) (string, error) {
	content = strings.TrimSpace(strings.ToValidUTF8(content, "\uFFFD"))
	if content == "" && !hasFiles {
		return "", badRequest("Write something first.")
	}
	if maxLen := a.configFor(me.Uncapped).MaxMessageLength; utf8.RuneCountInString(content) > maxLen {
		return "", badRequest("Messages can be up to " + strconv.Itoa(maxLen) + " characters.")
	}
	return content, nil
}

// defuseEveryone breaks @everyone and @here for people who may not use them.
func defuseEveryone(content string, perms Perm) string {
	if perms.has(PermMentionEveryone) {
		return content
	}
	return everyoneRE.ReplaceAllString(content, "@\u200b$1")
}

func (a *App) sendMessage(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	var in struct {
		Content     string   `json:"content"`
		ReplyTo     string   `json:"reply_to"`
		Attachments []string `json:"attachments"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	need := PermSend
	if len(in.Attachments) > 0 {
		need |= PermAttach
	}
	ac, err := a.access(ctx, me.ID, r.PathValue("cid"), need)
	if err != nil {
		return nil, err
	}
	if ac.channel.Type == "category" {
		return nil, errNotFound
	}
	if len(in.Attachments) > maxAttachments {
		return nil, badRequest("You can attach up to 10 files to a message.")
	}
	content, err := a.checkContent(me, in.Content, len(in.Attachments) > 0)
	if err != nil {
		return nil, err
	}
	if !a.limits.allow("message:"+me.ID, 10, 500*time.Millisecond) {
		return nil, errRateLimited
	}
	content = defuseEveryone(content, ac.perms)

	id, cid := newID(), ac.channel.ID
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		var replyAuthor string
		if in.ReplyTo != "" {
			if err := tx.QueryRow("SELECT author_id FROM messages WHERE id = ? AND channel_id = ?", in.ReplyTo, cid).Scan(&replyAuthor); err != nil {
				return badRequest("The message you're replying to was deleted.")
			}
		}
		if _, err := tx.Exec("INSERT INTO messages (id, channel_id, author_id, content, reply_to, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			id, cid, me.ID, content, in.ReplyTo, time.Now().UnixMilli()); err != nil {
			return err
		}
		for _, f := range in.Attachments {
			res, err := tx.Exec("UPDATE files SET state = 'attached', message_id = ? WHERE id = ? AND owner_id = ? AND state = 'ready'", id, f, me.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return badRequest("One of the files wasn't uploaded correctly.")
			}
		}
		if _, err := tx.Exec("UPDATE channels SET last_message_id = ? WHERE id = ?", id, cid); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO read_states (user_id, channel_id, last_read_id, mentions) VALUES (?, ?, ?, 0)
			ON CONFLICT DO UPDATE SET last_read_id = excluded.last_read_id, mentions = 0`, me.ID, cid, id); err != nil {
			return err
		}
		for _, uid := range a.mentioned(ac, content, replyAuthor) {
			if uid == me.ID {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO read_states (user_id, channel_id, mentions) VALUES (?, ?, 1)
				ON CONFLICT DO UPDATE SET mentions = mentions + 1`, uid, cid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ac.guild != nil {
		a.setLastMessage(ac.guild.ID, cid, id)
	}
	m, err := a.oneMessage(ctx, id)
	if err != nil {
		return nil, err
	}
	a.hub.send(ac.viewers(), "message_create", m)
	return m, nil
}

// setLastMessage keeps the cached guild current without reloading it for every
// message. Snapshots are shared, so it swaps in a copy.
func (a *App) setLastMessage(guildID, channelID, messageID string) {
	a.guildMu.Lock()
	defer a.guildMu.Unlock()
	if g := a.guilds[guildID]; g != nil {
		cp := *g
		cp.Channels = slices.Clone(g.Channels)
		if c := cp.channel(channelID); c != nil && c.LastMessageID < messageID {
			c.LastMessageID = messageID
		}
		a.guilds[guildID] = &cp
	}
}

// mentioned lists who should get a notification badge.
func (a *App) mentioned(ac *access, content, replyAuthor string) []string {
	viewers := ac.viewers()
	if ac.guild == nil || strings.Contains(content, "@everyone") {
		return viewers
	}
	here := strings.Contains(content, "@here")
	named := map[string]bool{replyAuthor: true}
	for _, m := range mentionRE.FindAllStringSubmatch(content, -1) {
		named[m[1]] = true
	}
	return slices.DeleteFunc(viewers, func(id string) bool {
		return !named[id] && !(here && a.hub.connected(id))
	})
}

// messageAccess loads a message and checks access to its channel.
func (a *App) messageAccess(r *http.Request, me *session, need Perm) (*Message, *access, error) {
	m, err := a.oneMessage(r.Context(), r.PathValue("mid"))
	if err != nil {
		return nil, nil, err
	}
	ac, err := a.access(r.Context(), me.ID, m.ChannelID, need)
	return m, ac, err
}

func (a *App) announceEdit(ctx context.Context, ac *access, id string) error {
	m, err := a.oneMessage(ctx, id)
	if err == nil {
		a.hub.send(ac.viewers(), "message_update", m)
	}
	return err
}

func (a *App) editMessage(r *http.Request, me *session) (any, error) {
	m, ac, err := a.messageAccess(r, me, PermSend)
	if err != nil {
		return nil, err
	}
	if m.Author.ID != me.ID {
		return nil, errForbidden
	}
	var in struct{ Content string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	content, err := a.checkContent(me, in.Content, len(m.Attachments) > 0)
	if err != nil {
		return nil, err
	}
	if _, err := a.db.ExecContext(r.Context(), "UPDATE messages SET content = ?, edited_at = ? WHERE id = ?",
		defuseEveryone(content, ac.perms), time.Now().UnixMilli(), m.ID); err != nil {
		return nil, err
	}
	return nil, a.announceEdit(r.Context(), ac, m.ID)
}

func (a *App) deleteMessage(r *http.Request, me *session) (any, error) {
	m, ac, err := a.messageAccess(r, me, PermView)
	if err != nil {
		return nil, err
	}
	if m.Author.ID != me.ID && !ac.perms.has(PermManageMessages) {
		return nil, errForbidden
	}
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM messages WHERE id = ?", m.ID); err != nil {
		return nil, err
	}
	a.hub.send(ac.viewers(), "message_delete", map[string]string{"id": m.ID, "channel_id": m.ChannelID})
	if len(m.Attachments) > 0 {
		a.sweepSoon()
	}
	return nil, nil
}

func (a *App) pinMessage(on bool) authed {
	return func(r *http.Request, me *session) (any, error) {
		m, ac, err := a.messageAccess(r, me, PermView)
		if err != nil {
			return nil, err
		}
		if ac.guild != nil && !ac.perms.has(PermManageMessages) {
			return nil, errForbidden
		}
		if _, err := a.db.ExecContext(r.Context(), "UPDATE messages SET pinned = ? WHERE id = ?", on, m.ID); err != nil {
			return nil, err
		}
		return nil, a.announceEdit(r.Context(), ac, m.ID)
	}
}

func (a *App) listPins(r *http.Request, me *session) (any, error) {
	ac, err := a.access(r.Context(), me.ID, r.PathValue("cid"), PermView)
	if err != nil {
		return nil, err
	}
	return a.queryMessages(r.Context(), "WHERE m.channel_id = ? AND m.pinned = 1 ORDER BY m.id DESC LIMIT 200", ac.channel.ID)
}

func (a *App) react(on bool) authed {
	return func(r *http.Request, me *session) (any, error) {
		ctx, emoji := r.Context(), r.PathValue("emoji")
		if !a.limits.allow("react:"+me.ID, 20, 250*time.Millisecond) {
			return nil, errRateLimited
		}
		need := PermView
		if on {
			need = PermReact
		}
		m, ac, err := a.messageAccess(r, me, need)
		if err != nil {
			return nil, err
		}
		if on {
			exists := slices.ContainsFunc(m.Reactions, func(r Reaction) bool { return r.Emoji == emoji })
			if !exists {
				if len(m.Reactions) >= 50 {
					return nil, badRequest("This message has too many reactions.")
				}
				if err := a.checkEmoji(ctx, me.ID, emoji); err != nil {
					return nil, err
				}
			}
			_, err = a.db.ExecContext(ctx, "INSERT OR IGNORE INTO reactions (message_id, emoji, user_id, created_at) VALUES (?, ?, ?, ?)",
				m.ID, emoji, me.ID, time.Now().UnixMilli())
		} else {
			_, err = a.db.ExecContext(ctx, "DELETE FROM reactions WHERE message_id = ? AND emoji = ? AND user_id = ?", m.ID, emoji, me.ID)
		}
		if err != nil {
			return nil, err
		}
		return nil, a.announceEdit(ctx, ac, m.ID)
	}
}

// checkEmoji accepts Unicode emoji, and custom ones ("name:id") from any server
// the user is in. Using them everywhere is not a paid feature here.
func (a *App) checkEmoji(ctx context.Context, userID, emoji string) error {
	if m := customEmojiRE.FindStringSubmatch(emoji); m != nil {
		var ok bool
		err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM emojis e JOIN members m ON m.guild_id = e.guild_id
			WHERE e.id = ? AND m.user_id = ?)`, m[1], userID).Scan(&ok)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	} else if emoji != "" && len(emoji) <= 64 && utf8.ValidString(emoji) && !asciiWordRE.MatchString(emoji) {
		return nil
	}
	return badRequest("Unknown emoji.")
}

func (a *App) ackChannel(r *http.Request, me *session) (any, error) {
	ac, err := a.access(r.Context(), me.ID, r.PathValue("cid"), PermView)
	if err != nil {
		return nil, err
	}
	var last string
	err = a.db.QueryRowContext(r.Context(), `INSERT INTO read_states (user_id, channel_id, last_read_id, mentions)
		SELECT ?, id, last_message_id, 0 FROM channels WHERE id = ?
		ON CONFLICT DO UPDATE SET last_read_id = excluded.last_read_id, mentions = 0 RETURNING last_read_id`,
		me.ID, ac.channel.ID).Scan(&last)
	if err != nil {
		return nil, err
	}
	a.hub.send([]string{me.ID}, "read_state", ReadState{ChannelID: ac.channel.ID, LastReadID: last})
	return nil, nil
}

func (a *App) searchMessages(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	g, err := a.guildAccess(ctx, me.ID, r.PathValue("gid"), 0)
	if err != nil {
		return nil, err
	}
	if !a.limits.allow("search:"+me.ID, 10, time.Second) {
		return nil, errRateLimited
	}
	// Quote every word so user input can't be read as FTS syntax.
	var terms []string
	for _, w := range strings.Fields(r.URL.Query().Get("q")) {
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
	}
	var visible []string
	for i := range g.Channels {
		if g.perms(me.ID, &g.Channels[i]).has(PermView) {
			visible = append(visible, g.Channels[i].ID)
		}
	}
	if len(terms) == 0 || len(visible) == 0 {
		return []Message{}, nil
	}
	ph, args := placeholders(visible)
	args = append(args, strings.Join(terms, " "))
	return a.queryMessages(ctx, "WHERE m.channel_id IN ("+ph+`)
		AND m.rid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?) ORDER BY m.id DESC LIMIT 50`, args...)
}

// ---- Direct messages ----

func (a *App) openDM(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	var in struct {
		UserID string `json:"user_id"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	known, err := a.contacts(ctx, me.ID)
	if err != nil {
		return nil, err
	}
	if in.UserID == me.ID || !slices.Contains(known, in.UserID) {
		return nil, badRequest("You can only message people you share a server with.")
	}
	var id string
	created := false
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		err := tx.QueryRow("SELECT a.channel_id FROM dm_members a JOIN dm_members b ON b.channel_id = a.channel_id WHERE a.user_id = ? AND b.user_id = ?",
			me.ID, in.UserID).Scan(&id)
		if err != sql.ErrNoRows {
			return err
		}
		id, created = newID(), true
		if _, err := tx.Exec("INSERT INTO channels (id, type) VALUES (?, 'dm')", id); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO dm_members (channel_id, user_id) VALUES (?, ?), (?, ?)", id, me.ID, id, in.UserID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if created {
		ac, err := a.access(ctx, me.ID, id, PermView)
		if err != nil {
			return nil, err
		}
		ac.channel.Permissions = permDM
		a.hub.send(ac.viewers(), "dm_create", ac.channel)
	}
	return map[string]string{"id": id}, nil
}
