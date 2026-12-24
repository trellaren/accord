package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/trellaren/accord/server/internal/sfu"
)

type env struct {
	t   *testing.T
	app *App
	srv *httptest.Server
	dir string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	voice, err := sfu.New(sfu.Config{Port: port, Loopback: true})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a, err := New(Options{DataDir: dir, Voice: voice, Web: fstest.MapFS{"index.html": {Data: []byte("<html>")}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(func() { a.hub.closeAll(); srv.Close(); a.Close(); voice.Close() })
	return &env{t, a, srv, dir}
}

type user struct {
	*env
	name, id string
	http     *http.Client
}

func (e *env) guest(name string) *user {
	jar, _ := cookiejar.New(nil)
	return &user{env: e, name: name, http: &http.Client{Jar: jar}}
}

func (e *env) signup(name, invite string) *user {
	e.t.Helper()
	u := e.guest(name)
	u.must("POST", "/api/auth/register", obj{"username": name, "password": "password123", "invite": invite}, nil)
	if err := e.app.db.QueryRow("SELECT id FROM users WHERE username = ?", name).Scan(&u.id); err != nil {
		e.t.Fatal(err)
	}
	return u
}

type obj map[string]any

func (u *user) do(method, path string, body any, out any) int {
	u.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, u.srv.URL+path, rd)
	res, err := u.http.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			u.t.Fatalf("%s %s: %v in %q", method, path, err, raw)
		}
	}
	return res.StatusCode
}

func (u *user) must(method, path string, body any, out any) {
	u.t.Helper()
	if code := u.do(method, path, body, out); code >= 300 {
		u.t.Fatalf("%s: %s %s returned %d", u.name, method, path, code)
	}
}

func (u *user) want(code int, method, path string, body any) {
	u.t.Helper()
	if got := u.do(method, path, body, nil); got != code {
		u.t.Errorf("%s: %s %s returned %d, want %d", u.name, method, path, got, code)
	}
}

func (u *user) upload(name string, data []byte) string {
	u.t.Helper()
	var up struct{ ID string }
	u.must("POST", "/api/uploads", obj{"name": name, "size": len(data)}, &up)
	u.must("PUT", "/api/uploads/"+up.ID+"?offset=0", data, nil)
	return up.ID
}

type gateway struct {
	t  *testing.T
	ws *websocket.Conn
}

func (u *user) connect() *gateway {
	u.t.Helper()
	ws, _, err := websocket.Dial(context.Background(), u.srv.URL+"/gateway", &websocket.DialOptions{HTTPClient: u.http})
	if err != nil {
		u.t.Fatal(err)
	}
	ws.SetReadLimit(1 << 24)
	u.t.Cleanup(func() { ws.CloseNow() })
	return &gateway{u.t, ws}
}

// wait reads events until one matches.
func (g *gateway) wait(op string, match func(json.RawMessage) bool) json.RawMessage {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, b, err := g.ws.Read(ctx)
		if err != nil {
			g.t.Fatalf("waiting for %s: %v", op, err)
		}
		var m struct {
			Op string
			D  json.RawMessage
		}
		_ = json.Unmarshal(b, &m)
		if m.Op == op && (match == nil || match(m.D)) {
			return m.D
		}
	}
}

func (g *gateway) send(op string, d any) {
	b, _ := json.Marshal(obj{"op": op, "d": d})
	if err := g.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		g.t.Fatal(err)
	}
}

// world is a server owned by alice with bob as an ordinary member.
type world struct {
	*env
	alice, bob        *user
	gid, invite       string
	text, voice       string
	guildURL, textURL string
}

func newWorld(t *testing.T) *world {
	e := newEnv(t)
	w := &world{env: e, alice: e.signup("alice", "")}
	var g struct{ ID string }
	w.alice.must("POST", "/api/guilds", obj{"name": "Friends"}, &g)
	w.gid, w.guildURL = g.ID, "/api/guilds/"+g.ID
	var inv Invite
	w.alice.must("POST", w.guildURL+"/invites", obj{}, &inv)
	w.invite = inv.Code
	w.bob = e.signup("bob", inv.Code)
	w.bob.must("POST", "/api/invites/"+inv.Code+"/join", nil, nil)
	for _, c := range w.guild().Channels {
		switch c.Type {
		case "text":
			w.text = c.ID
		case "voice":
			w.voice = c.ID
		}
	}
	w.textURL = "/api/channels/" + w.text
	return w
}

func (w *world) guild() *Guild {
	g, err := w.app.guild(context.Background(), w.gid)
	if err != nil {
		w.t.Fatal(err)
	}
	return g
}

func (w *world) role(name string, p Perm) string {
	w.t.Helper()
	var r struct{ ID string }
	w.alice.must("POST", w.guildURL+"/roles", obj{"name": name, "permissions": p}, &r)
	return r.ID
}

func (w *world) giveRoles(u *user, roles ...string) {
	w.t.Helper()
	w.alice.must("PATCH", w.guildURL+"/members/"+u.id, obj{"roles": roles}, nil)
}

func TestDefaults(t *testing.T) {
	s := defaultSettings()
	if s.MaxUploadBytes != 550<<20 || s.MaxMessageLength < 4000 || s.MaxStreamHeight < 2160 || s.MaxStreamFPS < 60 {
		t.Errorf("unexpected defaults: %+v", s)
	}
	if err := s.validate(); err != nil {
		t.Error(err)
	}
}

func TestIDsAlwaysIncrease(t *testing.T) {
	last := ""
	for range 10_000 {
		id := newID()
		if id <= last || len(id) != 26 {
			t.Fatalf("%q came after %q", id, last)
		}
		last = id
	}
}

func TestRegistration(t *testing.T) {
	w := newWorld(t)
	var admin bool
	for name, want := range map[string]bool{"alice": true, "bob": false} {
		if err := w.app.db.QueryRow("SELECT is_admin FROM users WHERE username = ?", name).Scan(&admin); err != nil || admin != want {
			t.Errorf("%s admin = %v, %v", name, admin, err)
		}
	}
	reg := func(name, invite string) obj {
		return obj{"username": name, "password": "password123", "invite": invite}
	}
	g := w.guest("guest")
	g.want(403, "POST", "/api/auth/register", reg("carol", ""))
	g.want(409, "POST", "/api/auth/register", reg("ALICE", w.invite))
	g.want(400, "POST", "/api/auth/register", obj{"username": "carol", "password": "short", "invite": w.invite})
	w.bob.want(403, "PUT", "/api/admin/settings", obj{"registration": "open"})
	w.alice.must("PUT", "/api/admin/settings", obj{"registration": "open"}, nil)
	g.want(204, "POST", "/api/auth/register", reg("carol", ""))
	w.alice.must("PUT", "/api/admin/settings", obj{"registration": "closed"}, nil)
	w.guest("x").want(403, "POST", "/api/auth/register", reg("dave", w.invite))
}

func TestLoginAndSessions(t *testing.T) {
	w := newWorld(t)
	other := w.guest("bob-phone")
	other.want(401, "POST", "/api/auth/login", obj{"username": "bob", "password": "wrong-password"})
	other.want(401, "PATCH", "/api/me", obj{})
	other.must("POST", "/api/auth/login", obj{"username": "Bob", "password": "password123"}, nil)
	other.want(200, "PATCH", "/api/me", obj{"bio": "hi"})

	// Changing the password logs out other devices but not this one.
	w.bob.must("POST", "/api/me/password", obj{"current": "password123", "new": "password456"}, nil)
	other.want(401, "PATCH", "/api/me", obj{})
	w.bob.want(200, "PATCH", "/api/me", obj{})

	w.alice.must("PATCH", "/api/admin/users/"+w.bob.id, obj{"disabled": true}, nil)
	w.bob.want(401, "PATCH", "/api/me", obj{})
}

func TestCrossSiteWritesAreRejected(t *testing.T) {
	w := newWorld(t)
	req, _ := http.NewRequest("POST", w.srv.URL+w.guildURL+"/leave", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := w.bob.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("cross-site write returned %d", res.StatusCode)
	}
}

func TestChannelPermissions(t *testing.T) {
	w := newWorld(t)
	send := obj{"content": "hello"}
	w.bob.want(200, "POST", w.textURL+"/messages", send)

	// Read-only for everyone, except a role that may post.
	w.alice.must("PUT", w.textURL+"/overwrites/"+w.gid, obj{"deny": PermSend}, nil)
	w.bob.want(403, "POST", w.textURL+"/messages", send)
	poster := w.role("poster", 0)
	w.alice.must("PUT", w.textURL+"/overwrites/"+poster, obj{"allow": PermSend}, nil)
	w.giveRoles(w.bob, poster)
	w.bob.want(200, "POST", w.textURL+"/messages", send)

	// A private channel looks like it doesn't exist, everywhere.
	var c struct{ ID string }
	w.alice.must("POST", w.guildURL+"/channels", obj{"type": "text", "name": "secret", "private": true}, &c)
	var m Message
	w.alice.must("POST", "/api/channels/"+c.ID+"/messages", obj{"content": "xyzzy"}, &m)
	w.bob.want(404, "GET", "/api/channels/"+c.ID+"/messages", nil)
	w.bob.want(404, "PUT", "/api/messages/"+m.ID+"/reactions/%F0%9F%91%8D", nil)
	var found []Message
	w.bob.must("GET", w.guildURL+"/search?q=xyzzy", nil, &found)
	if len(found) != 0 {
		t.Error("search leaked a private message")
	}
	for _, ch := range w.guild().viewFor(w.bob.id, w.app.hub.visibleStatus).Channels {
		if ch.ID == c.ID {
			t.Error("private channel is in bob's channel list")
		}
	}
	w.alice.must("GET", w.guildURL+"/search?q="+"xyz", nil, &found)
	if len(found) != 1 {
		t.Errorf("alice found %d messages, want 1", len(found))
	}
}

func TestRoleHierarchy(t *testing.T) {
	w := newWorld(t)
	mod := w.role("mod", PermManageRoles|PermKick)
	low := w.role("low", 0) // New roles go to the bottom, below mod.
	carol := w.signup("carol", w.invite)
	carol.must("POST", "/api/invites/"+w.invite+"/join", nil, nil)
	w.bob.want(403, "PATCH", w.guildURL+"/members/"+carol.id, obj{"roles": []string{low}})
	w.giveRoles(w.bob, mod)

	w.bob.want(204, "PATCH", w.guildURL+"/members/"+carol.id, obj{"roles": []string{low}})
	w.bob.want(403, "PATCH", w.guildURL+"/members/"+carol.id, obj{"roles": []string{mod}})
	w.bob.want(403, "PATCH", w.guildURL+"/roles/"+mod, obj{"permissions": PermAdmin})
	w.bob.want(403, "PATCH", w.guildURL+"/roles/"+low, obj{"permissions": PermAdmin})
	w.bob.want(403, "PATCH", w.guildURL+"/roles/"+low, obj{"permissions": PermBan})
	w.bob.want(204, "PATCH", w.guildURL+"/roles/"+low, obj{"permissions": PermKick})
	w.bob.want(403, "PUT", w.guildURL+"/roles", []string{low, mod})
	w.bob.want(403, "DELETE", w.guildURL+"/members/"+w.alice.id, nil)
	w.bob.want(403, "DELETE", w.guildURL, nil)
	w.bob.want(204, "DELETE", w.guildURL+"/members/"+carol.id, nil)
	carol.want(404, "GET", w.textURL+"/messages", nil)
}

func TestBanBlocksRejoining(t *testing.T) {
	w := newWorld(t)
	w.alice.must("PUT", w.guildURL+"/bans/"+w.bob.id, obj{"reason": "spam"}, nil)
	w.bob.want(403, "POST", "/api/invites/"+w.invite+"/join", nil)
	w.alice.must("DELETE", w.guildURL+"/bans/"+w.bob.id, nil, nil)
	w.bob.want(200, "POST", "/api/invites/"+w.invite+"/join", nil)
}

func TestInviteLimits(t *testing.T) {
	w := newWorld(t)
	var inv Invite
	w.alice.must("POST", w.guildURL+"/invites", obj{"max_uses": 1}, &inv)
	w.bob.must("POST", "/api/invites/"+inv.Code+"/join", nil, nil) // Already a member: not counted.
	carol := w.signup("carol", inv.Code)
	carol.must("POST", "/api/invites/"+inv.Code+"/join", nil, nil)
	w.guest("x").want(404, "GET", "/api/invites/"+inv.Code, nil)
}

func TestMessages(t *testing.T) {
	w := newWorld(t)
	gw := w.bob.connect()
	gw.wait("ready", nil)

	var first, reply Message
	w.alice.must("POST", w.textURL+"/messages", obj{"content": "hi <@" + w.bob.id + ">"}, &first)
	gw.wait("message_create", func(d json.RawMessage) bool { return strings.Contains(string(d), first.ID) })
	var mentions int
	_ = w.app.db.QueryRow("SELECT mentions FROM read_states WHERE user_id = ? AND channel_id = ?", w.bob.id, w.text).Scan(&mentions)
	if mentions != 1 {
		t.Errorf("bob has %d mentions, want 1", mentions)
	}
	w.bob.must("POST", w.textURL+"/ack", nil, nil)
	_ = w.app.db.QueryRow("SELECT mentions FROM read_states WHERE user_id = ? AND channel_id = ?", w.bob.id, w.text).Scan(&mentions)
	if mentions != 0 {
		t.Errorf("mentions not cleared: %d", mentions)
	}

	w.bob.must("POST", w.textURL+"/messages", obj{"content": "hey @everyone", "reply_to": first.ID}, &reply)
	if reply.Reply == nil || reply.Reply.ID != first.ID {
		t.Error("reply is not linked")
	}
	if strings.Contains(reply.Content, "@everyone") {
		t.Error("bob could ping everyone without permission")
	}
	w.alice.want(403, "PATCH", "/api/messages/"+reply.ID, obj{"content": "forged"})
	w.bob.want(204, "PATCH", "/api/messages/"+reply.ID, obj{"content": "edited"})
	w.bob.want(403, "DELETE", "/api/messages/"+first.ID, nil)
	w.bob.want(403, "PUT", "/api/messages/"+first.ID+"/pin", nil)
	w.bob.want(204, "PUT", "/api/messages/"+first.ID+"/reactions/%F0%9F%91%8D", nil)
	w.bob.want(400, "PUT", "/api/messages/"+first.ID+"/reactions/%3Cb%3E", nil)
	w.alice.want(204, "DELETE", "/api/messages/"+first.ID, nil)
	var list []Message
	w.bob.must("GET", w.textURL+"/messages", nil, &list)
	if len(list) != 1 || list[0].Reply != nil || list[0].ReplyTo != first.ID || list[0].Content != "edited" {
		t.Errorf("unexpected history: %+v", list)
	}
	w.bob.want(400, "POST", w.textURL+"/messages", obj{"content": strings.Repeat("a", 4001)})
	w.bob.want(200, "POST", w.textURL+"/messages", obj{"content": strings.Repeat("é", 4000)})
}

func TestHistoryPaging(t *testing.T) {
	w := newWorld(t)
	for i := range 30 {
		_, err := w.app.db.Exec("INSERT INTO messages (id, channel_id, author_id, content, created_at) VALUES (?, ?, ?, ?, 0)",
			newID(), w.text, w.alice.id, fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
	}
	contents := func(query string) string {
		var ms []Message
		w.bob.must("GET", w.textURL+"/messages?"+query, nil, &ms)
		var s []string
		for _, m := range ms {
			s = append(s, m.Content)
		}
		return strings.Join(s, " ")
	}
	var ms []Message
	w.bob.must("GET", w.textURL+"/messages", nil, &ms)
	id := ms[10].ID
	for query, want := range map[string]string{
		"limit=3":                "27 28 29",
		"limit=3&before=" + id:   "7 8 9",
		"limit=3&after=" + id:    "11 12 13",
		"limit=4&around=" + id:   "9 10 11 12",
		"limit=3&before=" + "0":  "",
		"limit=500&after=" + "0": contents("limit=100"),
	} {
		if got := contents(query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
}

func TestUploads(t *testing.T) {
	w := newWorld(t)
	data := bytes.Repeat([]byte("0123456789"), 1000)
	var up struct{ ID string }
	w.bob.must("POST", "/api/uploads", obj{"name": "big.bin", "size": len(data)}, &up)
	url := "/api/uploads/" + up.ID
	var st struct {
		Received int
		Done     bool
	}
	w.bob.must("PUT", url+"?offset=0", data[:4000], &st)
	w.bob.must("PUT", url+"?offset=0", data[:4000], &st) // A retried chunk changes nothing.
	if st.Received != 4000 || st.Done {
		t.Fatalf("after first chunk: %+v", st)
	}
	w.alice.want(404, "PUT", url+"?offset=4000", data[4000:])
	w.bob.want(400, "POST", w.textURL+"/messages", obj{"attachments": []string{up.ID}}) // Not finished.
	w.bob.must("PUT", url+"?offset=4000", append(data[4000:], "extra"...), &st)
	if st.Received != len(data) || !st.Done {
		t.Fatalf("after last chunk: %+v", st)
	}
	w.alice.want(400, "POST", w.textURL+"/messages", obj{"attachments": []string{up.ID}}) // Not hers.
	var m Message
	w.bob.must("POST", w.textURL+"/messages", obj{"attachments": []string{up.ID}}, &m)

	fileURL := w.srv.URL + "/files/" + up.ID + "/big.bin"
	req, _ := http.NewRequest("GET", fileURL, nil)
	req.Header.Set("Range", "bytes=10-19")
	res, err := w.alice.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || string(part) != "0123456789" {
		t.Errorf("range request: %d %q", res.StatusCode, part)
	}
	w.guest("x").want(401, "GET", "/files/"+up.ID+"/big.bin", nil)
	w.alice.must("PUT", w.textURL+"/overwrites/"+w.gid, obj{"deny": PermView}, nil)
	w.bob.want(404, "GET", "/files/"+up.ID+"/big.bin", nil)

	// Deleting the message deletes the file from disk.
	w.alice.must("DELETE", "/api/messages/"+m.ID, nil, nil)
	path := filepath.Join(w.dir, "files", up.ID)
	for range 100 {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("file is still on disk")
	}
}

func TestUploadLimits(t *testing.T) {
	w := newWorld(t)
	w.bob.want(413, "POST", "/api/uploads", obj{"name": "x", "size": 550<<20 + 1})
	w.bob.want(400, "POST", "/api/uploads", obj{"name": "x", "size": 0})
	w.alice.must("PUT", "/api/admin/settings", obj{"user_quota_bytes": 5000}, nil)
	w.bob.want(200, "POST", "/api/uploads", obj{"name": "x", "size": 4000})
	w.bob.want(507, "POST", "/api/uploads", obj{"name": "x", "size": 4000})
}

func TestUncappedAccounts(t *testing.T) {
	w := newWorld(t)
	big, long := obj{"name": "x", "size": 550<<20 + 1}, obj{"content": strings.Repeat("a", 4001)}
	bob := "/api/admin/users/" + w.bob.id
	w.alice.must("PUT", "/api/admin/settings", obj{"user_quota_bytes": 5000}, nil)
	w.bob.want(403, "PATCH", bob, obj{"uncapped": true})

	w.alice.must("PATCH", bob, obj{"uncapped": true}, nil)
	w.bob.want(200, "POST", "/api/uploads", big)
	w.bob.want(200, "POST", w.textURL+"/messages", long)
	w.alice.want(413, "POST", "/api/uploads", big) // Being an admin isn't enough.

	// Other changes leave the mark alone.
	w.alice.must("PATCH", bob, obj{"is_admin": false}, nil)
	w.bob.want(200, "POST", "/api/uploads", big)

	w.alice.must("PATCH", bob, obj{"uncapped": false}, nil)
	w.bob.want(413, "POST", "/api/uploads", big)
	w.bob.want(400, "POST", w.textURL+"/messages", long)

	// Admins may mark themselves, but not change their own rights.
	alice := "/api/admin/users/" + w.alice.id
	w.alice.must("PATCH", alice, obj{"uncapped": true}, nil)
	w.alice.want(200, "POST", "/api/uploads", big)
	w.alice.want(400, "PATCH", alice, obj{"uncapped": true, "is_admin": false})
}

func TestActiveContentIsNeverInline(t *testing.T) {
	w := newWorld(t)
	for name, body := range map[string]string{
		"a.html": "<html><script>alert(1)</script></html>",
		"a.svg":  `<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`,
	} {
		id := w.bob.upload(name, []byte(body))
		res, err := w.bob.http.Get(w.srv.URL + "/files/" + id + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if d := res.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
			t.Errorf("%s disposition = %q", name, d)
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("%s type = %q", name, ct)
		}
		w.bob.want(400, "PATCH", "/api/me", obj{"avatar": id})
	}
}

func TestDirectMessages(t *testing.T) {
	w := newWorld(t)
	var dm, again struct{ ID string }
	w.alice.must("POST", "/api/dms", obj{"user_id": w.bob.id}, &dm)
	w.bob.must("POST", "/api/dms", obj{"user_id": w.alice.id}, &again)
	if dm.ID != again.ID {
		t.Error("two conversations for the same pair")
	}
	w.bob.want(200, "POST", "/api/channels/"+dm.ID+"/messages", obj{"content": "psst"})
	carol := w.signup("carol", w.invite) // Has an account but shares no server.
	carol.want(404, "GET", "/api/channels/"+dm.ID+"/messages", nil)
	carol.want(400, "POST", "/api/dms", obj{"user_id": w.alice.id})
}

func TestVoicePresenceAndEviction(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.alice.connect(), w.bob.connect()
	alice.wait("ready", nil)
	bob.wait("ready", nil)
	bob.send("voice_join", obj{"channel_id": w.voice, "mute": true})
	bob.wait("voice_joined", nil)
	alice.wait("voice_states", func(d json.RawMessage) bool {
		return strings.Contains(string(d), w.bob.id) && strings.Contains(string(d), `"mute":true`)
	})

	// The same account joining elsewhere moves the call.
	tab := w.bob.connect()
	tab.wait("ready", nil)
	tab.send("voice_join", obj{"channel_id": w.voice})
	tab.wait("voice_joined", nil)
	bob.wait("voice_closed", nil)

	// Losing access ends the call at once.
	w.alice.must("PUT", "/api/channels/"+w.voice+"/overwrites/"+w.gid, obj{"deny": PermConnect}, nil)
	tab.wait("voice_closed", nil)
	alice.wait("voice_states", func(d json.RawMessage) bool { return strings.Contains(string(d), `"users":[]`) })
	tab.send("voice_join", obj{"channel_id": w.voice})
	tab.wait("voice_closed", nil)
}

func TestLogoutClosesGateway(t *testing.T) {
	w := newWorld(t)
	gw := w.bob.connect()
	gw.wait("ready", nil)
	w.bob.must("POST", "/api/auth/logout", nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := gw.ws.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Error("gateway stayed open after logout")
			}
			return
		}
	}
}

func TestDatabaseReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	for range 2 {
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}
