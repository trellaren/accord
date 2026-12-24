package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	sendQueue    = 512
	pingInterval = 25 * time.Second
	writeTimeout = 20 * time.Second
	maxFrame     = 512 << 10 // Session descriptions are the largest thing clients send.
)

// client is one open browser tab.
type client struct {
	me     *session
	out    chan []byte
	cancel context.CancelFunc
	call   *call // Guarded by hub.mu.
}

// push queues a frame. A client that can't keep up is dropped; it reconnects
// and starts again from a fresh snapshot.
func (c *client) push(op string, data any) {
	b, err := json.Marshal(map[string]any{"op": op, "d": data})
	if err != nil {
		slog.Error("encode event", "op", op, "err", err)
		return
	}
	c.pushRaw(b)
}

func (c *client) pushRaw(b []byte) {
	select {
	case c.out <- b:
	default:
		c.cancel()
	}
}

type hub struct {
	app *App

	mu      sync.Mutex
	clients map[string]map[*client]bool // By user id.
	status  map[string]string           // Chosen status of connected users.
	calls   map[string]map[string]*call // Channel id -> user id.
}

func newHub(a *App) *hub {
	return &hub{app: a, clients: map[string]map[*client]bool{}, status: map[string]string{}, calls: map[string]map[string]*call{}}
}

func (h *hub) connected(userID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients[userID]) > 0
}

// visibleStatus is what other people see.
func (h *hub) visibleStatus(userID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients[userID]) == 0 || h.status[userID] == "invisible" {
		return "offline"
	}
	return h.status[userID]
}

func (h *hub) setStatus(userID, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients[userID]) > 0 {
		h.status[userID] = status
	}
}

func (h *hub) send(userIDs []string, op string, data any) {
	b, err := json.Marshal(map[string]any{"op": op, "d": data})
	if err != nil {
		slog.Error("encode event", "op", op, "err", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range userIDs {
		for c := range h.clients[id] {
			c.pushRaw(b)
		}
	}
}

func (h *hub) broadcast(op string, data any) {
	h.mu.Lock()
	ids := make([]string, 0, len(h.clients))
	for id := range h.clients {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	h.send(ids, op, data)
}

func (h *hub) disconnect(match func(*client) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, cs := range h.clients {
		for c := range cs {
			if match(c) {
				c.cancel()
			}
		}
	}
}

func (h *hub) closeAll() { h.disconnect(func(*client) bool { return true }) }

type ReadState struct {
	ChannelID  string `json:"channel_id"`
	LastReadID string `json:"last_read_id"`
	Mentions   int    `json:"mentions"`
}

func (a *App) broadcastPresence(ctx context.Context, userID string) {
	ids, err := a.contacts(ctx, userID)
	if err != nil {
		slog.Error("presence", "err", err)
		return
	}
	a.hub.send(ids, "presence", map[string]string{"user_id": userID, "status": a.hub.visibleStatus(userID)})
}

// ready is the full snapshot a client starts from.
func (a *App) ready(ctx context.Context, me *session) (map[string]any, error) {
	ids, err := list(ctx, a.db, scanString, "SELECT guild_id FROM members WHERE user_id = ? ORDER BY guild_id", me.ID)
	if err != nil {
		return nil, err
	}
	guilds := []any{}
	for _, id := range ids {
		g, err := a.guild(ctx, id)
		if err != nil {
			return nil, err
		}
		if g != nil {
			guilds = append(guilds, a.guildPayload(g, me.ID))
		}
	}
	dms, err := list(ctx, a.db, scanChannel, "SELECT "+channelCols+" FROM channels c JOIN dm_members d ON d.channel_id = c.id WHERE d.user_id = ?", me.ID)
	if err != nil {
		return nil, err
	}
	voice, presence := map[string][]VoiceState{}, map[string]string{}
	for i := range dms {
		if dms[i].Recipients, err = a.dmRecipients(ctx, dms[i].ID); err != nil {
			return nil, err
		}
		dms[i].Permissions = permDM
		voice[dms[i].ID] = a.hub.voiceStates(dms[i].ID)
		for _, u := range dms[i].Recipients {
			presence[u.ID] = a.hub.visibleStatus(u.ID)
		}
	}
	reads, err := list(ctx, a.db, func(r *sql.Rows, s *ReadState) error { return r.Scan(&s.ChannelID, &s.LastReadID, &s.Mentions) },
		"SELECT channel_id, last_read_id, mentions FROM read_states WHERE user_id = ?", me.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"user": me.User, "is_admin": me.IsAdmin, "status": me.Status, "settings": a.configFor(me.Uncapped),
		"guilds": guilds, "dms": dms, "voice": voice, "presence": presence, "read_states": reads,
	}, nil
}

func (a *App) handleGateway(w http.ResponseWriter, r *http.Request) {
	me, err := a.authenticate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// Accept rejects other origins, so other sites can't open a logged-in socket.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxFrame)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	c := &client{me: me, out: make(chan []byte, sendQueue), cancel: cancel}
	// Register before taking the snapshot, so nothing that happens in between is
	// lost: those events queue up and are written after "ready".
	h := a.hub
	h.mu.Lock()
	first := len(h.clients[me.ID]) == 0
	if first {
		h.clients[me.ID] = map[*client]bool{}
	}
	h.status[me.ID] = me.Status
	h.clients[me.ID][c] = true
	h.mu.Unlock()
	defer a.dropClient(c)

	// The session may have been revoked between authenticating and registering.
	if _, err := a.authenticate(r); err != nil {
		return
	}
	ready, err := a.ready(ctx, me)
	if err != nil {
		slog.Error("build ready", "err", err)
		return
	}
	b, err := json.Marshal(map[string]any{"op": "ready", "d": ready})
	if err != nil {
		return
	}
	if err := writeFrame(ctx, ws, b); err != nil {
		return
	}
	if first {
		a.broadcastPresence(ctx, me.ID)
	}
	go func() {
		defer cancel()
		ping := time.NewTicker(pingInterval)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-c.out:
				if writeFrame(ctx, ws, b) != nil {
					return
				}
			case <-ping.C:
				pctx, done := context.WithTimeout(ctx, writeTimeout)
				err := ws.Ping(pctx)
				done()
				if err != nil {
					return
				}
			}
		}
	}()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var msg struct {
			Op string          `json:"op"`
			D  json.RawMessage `json:"d"`
		}
		if json.Unmarshal(data, &msg) != nil {
			return
		}
		a.handleOp(ctx, c, msg.Op, msg.D)
	}
}

func writeFrame(ctx context.Context, ws *websocket.Conn, b []byte) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, b)
}

func (a *App) dropClient(c *client) {
	a.leaveCall(c)
	h := a.hub
	h.mu.Lock()
	delete(h.clients[c.me.ID], c)
	last := len(h.clients[c.me.ID]) == 0
	if last {
		delete(h.clients, c.me.ID)
		delete(h.status, c.me.ID)
	}
	h.mu.Unlock()
	if last {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if a.db.PingContext(ctx) == nil { // Skip while shutting down.
			a.broadcastPresence(ctx, c.me.ID)
		}
	}
}

func (a *App) handleOp(ctx context.Context, c *client, op string, raw json.RawMessage) {
	if !a.limits.allow("gateway:"+c.me.ID, 100, 50*time.Millisecond) {
		return
	}
	var d struct {
		ChannelID string            `json:"channel_id"`
		UserID    string            `json:"user_id"`
		Group     string            `json:"group"`
		SDP       string            `json:"sdp"`
		Kinds     map[string]string `json:"kinds"`
		Session   string            `json:"session"`
		Mute      bool              `json:"mute"`
		Deaf      bool              `json:"deaf"`
		On        bool              `json:"on"`
		Quality   string            `json:"quality"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &d) != nil {
		return
	}
	if op == "typing" {
		if ac, err := a.access(ctx, c.me.ID, d.ChannelID, PermSend); err == nil {
			ids := slices.DeleteFunc(ac.viewers(), func(id string) bool { return id == c.me.ID })
			a.hub.send(ids, "typing", map[string]string{"channel_id": d.ChannelID, "user_id": c.me.ID})
		}
		return
	}
	if op == "voice_join" {
		if err := a.joinCall(ctx, c, d.ChannelID, d.Mute, d.Deaf); err != nil {
			msg := "Couldn't join the call."
			if he, ok := err.(*httpError); ok {
				msg = he.msg
			} else {
				slog.Error("join call", "err", err)
			}
			c.push("voice_closed", map[string]string{"reason": msg})
		}
		return
	}
	if op == "voice_leave" {
		a.leaveCall(c)
		return
	}
	a.hub.mu.Lock()
	cl := c.call
	a.hub.mu.Unlock()
	// Messages about a call the client has already left are out of date.
	if cl == nil || cl.session != d.Session {
		return
	}
	switch op {
	case "voice_state":
		a.updateCall(ctx, cl, func(s *VoiceState) { s.Mute, s.Deaf = d.Mute, d.Deaf })
	case "voice_publish":
		sdp, err := cl.peer.Publish(d.Group, d.SDP, d.Kinds)
		if err != nil {
			slog.Warn("publish", "group", d.Group, "err", err)
			c.push("voice_publish_failed", map[string]string{"session": cl.session, "group": d.Group})
			return
		}
		c.push("voice_answer", map[string]string{"session": cl.session, "group": d.Group, "sdp": sdp})
		a.setLive(ctx, cl, d.Group, true)
	case "voice_unpublish":
		cl.peer.Unpublish(d.Group)
		a.setLive(ctx, cl, d.Group, false)
	case "voice_watch":
		cl.peer.Watch(d.UserID, d.On)
	case "voice_quality":
		cl.peer.SetQuality(d.UserID, d.Group, d.Quality)
	case "voice_receive":
		if err := cl.peer.Answer(d.SDP); err != nil {
			slog.Warn("voice answer", "err", err)
			a.endCall(cl, "retry")
		}
	}
}
