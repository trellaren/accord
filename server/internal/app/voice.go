package app

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/trellaren/accord/server/internal/sfu"
)

type VoiceState struct {
	UserID string `json:"user_id"`
	Mute   bool   `json:"mute"`
	Deaf   bool   `json:"deaf"`
	Camera bool   `json:"camera"`
	Screen bool   `json:"screen"`
}

// call is one person's presence in one voice channel or DM call.
type call struct {
	session   string
	channelID string
	client    *client
	peer      *sfu.Peer
	state     VoiceState // Guarded by hub.mu.
}

func (h *hub) voiceStates(channelID string) []VoiceState {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []VoiceState{}
	for _, c := range h.calls[channelID] {
		out = append(out, c.state)
	}
	slices.SortFunc(out, func(a, b VoiceState) int { return strings.Compare(a.UserID, b.UserID) })
	return out
}

func (a *App) announceCall(ctx context.Context, channelID, userID string) {
	ac, err := a.access(context.WithoutCancel(ctx), userID, channelID, PermView)
	if err != nil {
		return // They lost access; guildChanged sends everyone fresh state.
	}
	a.hub.send(ac.viewers(), "voice_states", map[string]any{"channel_id": channelID, "users": a.hub.voiceStates(channelID)})
}

func (a *App) joinCall(ctx context.Context, c *client, channelID string, mute, deaf bool) error {
	ac, err := a.access(ctx, c.me.ID, channelID, PermConnect)
	if err != nil {
		return err
	}
	if ac.channel.Type != "voice" && ac.channel.Type != "dm" {
		return errNotFound
	}
	// A person is in one call at a time, on one device. Joining moves them.
	a.hub.mu.Lock()
	var previous []*call
	for _, users := range a.hub.calls {
		if cl := users[c.me.ID]; cl != nil {
			previous = append(previous, cl)
		}
	}
	a.hub.mu.Unlock()
	for _, cl := range previous {
		reason := ""
		if cl.client != c {
			reason = "You joined a call from another tab or device."
		}
		a.endCall(cl, reason)
	}

	cl := &call{session: newID(), channelID: channelID, client: c, state: VoiceState{UserID: c.me.ID, Mute: mute, Deaf: deaf}}
	a.hub.mu.Lock()
	users := a.hub.calls[channelID]
	if limit := ac.channel.UserLimit; limit > 0 && len(users) >= limit && !ac.perms.has(PermManageChannels) {
		a.hub.mu.Unlock()
		return badRequest("This voice channel is full.")
	}
	if users[c.me.ID] != nil {
		a.hub.mu.Unlock()
		return badRequest("You're already joining this call.")
	}
	if users == nil {
		users = map[string]*call{}
		a.hub.calls[channelID] = users
	}
	c.push("voice_joined", map[string]any{"channel_id": channelID, "session": cl.session, "bitrate": ac.channel.Bitrate})
	cl.peer = a.sfu.Join(channelID, c.me.ID, ac.perms.has(PermSpeak), ac.perms.has(PermVideo), func(op string, d map[string]any) {
		d["session"] = cl.session
		c.push(op, d)
	})
	users[c.me.ID] = cl
	c.call = cl
	a.hub.mu.Unlock()
	a.announceCall(ctx, channelID, c.me.ID)
	return nil
}

func (a *App) leaveCall(c *client) {
	a.hub.mu.Lock()
	cl := c.call
	a.hub.mu.Unlock()
	if cl != nil {
		a.endCall(cl, "")
	}
}

// endCall removes someone from a call. A reason is shown to them, except
// "retry", which makes their client rejoin.
func (a *App) endCall(cl *call, reason string) {
	a.hub.mu.Lock()
	if cl.client.call != cl {
		a.hub.mu.Unlock()
		return
	}
	cl.client.call = nil
	users := a.hub.calls[cl.channelID]
	delete(users, cl.state.UserID)
	if len(users) == 0 {
		delete(a.hub.calls, cl.channelID)
	}
	a.hub.mu.Unlock()
	cl.peer.Close()
	cl.client.push("voice_closed", map[string]string{"session": cl.session, "reason": reason})
	a.announceCall(context.Background(), cl.channelID, cl.state.UserID)
}

func (a *App) callsIn(channelID string) []*call {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	var out []*call
	for _, cl := range a.hub.calls[channelID] {
		out = append(out, cl)
	}
	return out
}

func (a *App) closeCall(channelID string) {
	for _, cl := range a.callsIn(channelID) {
		a.endCall(cl, "This channel was deleted.")
	}
}

func (a *App) updateCall(ctx context.Context, cl *call, change func(*VoiceState)) {
	a.hub.mu.Lock()
	before := cl.state
	change(&cl.state)
	changed := cl.state != before
	a.hub.mu.Unlock()
	if changed {
		a.announceCall(ctx, cl.channelID, cl.state.UserID)
	}
}

func (a *App) setLive(ctx context.Context, cl *call, group string, on bool) {
	a.updateCall(ctx, cl, func(s *VoiceState) {
		switch group {
		case "camera":
			s.Camera = on
		case "screen":
			s.Screen = on
		}
	})
}

// recheckVoice applies permission changes to calls that are already running.
func (a *App) recheckVoice(g *Guild) {
	for i := range g.Channels {
		c := &g.Channels[i]
		for _, cl := range a.callsIn(c.ID) {
			p := g.perms(cl.state.UserID, c)
			if !p.has(PermConnect) {
				a.endCall(cl, "You no longer have access to this voice channel.")
				continue
			}
			cl.peer.SetPermissions(p.has(PermSpeak), p.has(PermVideo))
			if !p.has(PermVideo) {
				for _, group := range []string{"camera", "screen"} {
					cl.peer.Unpublish(group)
					a.setLive(context.Background(), cl, group, false)
				}
			}
		}
	}
	slog.Debug("rechecked voice permissions", "guild", g.ID)
}
