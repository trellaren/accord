// Package sfu is a small selective forwarding unit: every participant uploads
// each of their streams once and the server relays the untouched packets to the
// people watching. Nothing is transcoded, so quality is decided by the sender.
//
// Signalling model, per participant:
//   - Publishing uses one short-lived PeerConnection per group ("mic", "camera",
//     "screen"). The client offers, the server answers, and stopping the stream
//     closes the connection. Publisher connections are never renegotiated.
//   - Receiving uses one long-lived PeerConnection where the server is the
//     offerer and renegotiates whenever the set of forwarded tracks changes.
package sfu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// Track kinds. Screen video and audio are published together as one group.
const (
	KindMic         = "mic"
	KindCamera      = "camera"
	KindScreen      = "screen"
	KindScreenAudio = "screenaudio"
)

var groupKinds = map[string]map[string]bool{
	"mic":    {KindMic: true},
	"camera": {KindCamera: true},
	"screen": {KindScreen: true, KindScreenAudio: true},
}

const (
	udpBuffer       = 8 << 20
	nackBuffer      = 8192 // ~1.5 s of packets at 50 Mbit/s, needed for 4K60 retransmits.
	gatherTimeout   = 3 * time.Second
	keyframeSpacing = 500 * time.Millisecond
)

type Config struct {
	Port      int      // UDP and TCP port shared by every call.
	PublicIPs []string // IPs or hostnames advertised in addition to local interfaces.
	Loopback  bool     // Also offer 127.0.0.1, for local development and tests.
}

type SFU struct {
	cfg    Config
	udpMux *ice.MultiUDPMuxDefault
	tcpMux *ice.TCPMuxDefault

	mu    sync.Mutex
	rooms map[string]*room

	ips  atomic.Pointer[[]string]
	done chan struct{}
}

func New(cfg Config) (*SFU, error) {
	opts := []ice.UDPMuxFromPortOption{
		ice.UDPMuxFromPortWithReadBufferSize(udpBuffer),
		ice.UDPMuxFromPortWithWriteBufferSize(udpBuffer),
	}
	if cfg.Loopback {
		opts = append(opts, ice.UDPMuxFromPortWithLoopback())
	}
	udpMux, err := ice.NewMultiUDPMuxFromPort(cfg.Port, opts...)
	if err != nil {
		return nil, fmt.Errorf("listen for voice on udp port %d: %w", cfg.Port, err)
	}
	// TCP is the fallback for networks that block UDP.
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{Port: cfg.Port})
	if err != nil {
		_ = udpMux.Close()
		return nil, fmt.Errorf("listen for voice on tcp port %d: %w", cfg.Port, err)
	}
	tcpMux := ice.NewTCPMuxDefault(ice.TCPMuxParams{Listener: ln, ReadBufferSize: 1024, WriteBufferSize: 4 << 20})
	s := &SFU{cfg: cfg, udpMux: udpMux, tcpMux: tcpMux, rooms: map[string]*room{}, done: make(chan struct{})}
	s.refreshIPs()
	go s.watchIPs()
	return s, nil
}

func (s *SFU) Close() {
	close(s.done)
	s.mu.Lock()
	rooms := make([]*room, 0, len(s.rooms))
	for _, r := range s.rooms {
		rooms = append(rooms, r)
	}
	s.mu.Unlock()
	for _, r := range rooms {
		r.mu.Lock()
		peers := make([]*Peer, 0, len(r.peers))
		for _, p := range r.peers {
			peers = append(peers, p)
		}
		r.mu.Unlock()
		for _, p := range peers {
			p.Close()
		}
	}
	_ = s.tcpMux.Close()
	_ = s.udpMux.Close()
}

// refreshIPs resolves the configured addresses. Hostnames are looked up again
// every minute in the background so dynamic DNS keeps working.
func (s *SFU) refreshIPs() {
	var out []string
	for _, addr := range s.cfg.PublicIPs {
		if net.ParseIP(addr) != nil {
			out = append(out, addr)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", addr)
		cancel()
		if err != nil {
			slog.Warn("could not resolve public voice address", "addr", addr, "err", err)
			if s.ips.Load() != nil {
				return // Keep the last good answer.
			}
			continue
		}
		for _, ip := range ips {
			out = append(out, ip.String())
		}
	}
	s.ips.Store(&out)
}

func (s *SFU) watchIPs() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.refreshIPs()
		}
	}
}

func (s *SFU) newPC() (*webrtc.PeerConnection, error) {
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(s.udpMux)
	se.SetICETCPMux(s.tcpMux)
	se.SetNetworkTypes([]webrtc.NetworkType{
		webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6, webrtc.NetworkTypeTCP4, webrtc.NetworkTypeTCP6,
	})
	// The server is always directly reachable, so clients do all the probing.
	se.SetLite(true)
	// Browsers may hide their address behind an mDNS name. Being ICE-lite we never dial them, so there is nothing to look up.
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetIncludeLoopbackCandidate(s.cfg.Loopback)
	se.SetICETimeouts(7*time.Second, 20*time.Second, 2*time.Second)
	se.SetReceiveMTU(8192)
	if ips := *s.ips.Load(); len(ips) > 0 {
		var v4, v6 []string
		for _, ip := range ips {
			if strings.Contains(ip, ":") {
				v6 = append(v6, ip)
			} else {
				v4 = append(v4, ip)
			}
		}
		var rules []webrtc.ICEAddressRewriteRule
		add := func(ips []string, nets ...webrtc.NetworkType) {
			if len(ips) > 0 {
				rules = append(rules, webrtc.ICEAddressRewriteRule{
					External: ips, AsCandidateType: webrtc.ICECandidateTypeHost,
					Mode: webrtc.ICEAddressRewriteAppend, Networks: nets,
				})
			}
		}
		add(v4, webrtc.NetworkTypeUDP4, webrtc.NetworkTypeTCP4)
		add(v6, webrtc.NetworkTypeUDP6, webrtc.NetworkTypeTCP6)
		if err := se.SetICEAddressRewriteRules(rules...); err != nil {
			return nil, err
		}
	}

	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	reg := &interceptor.Registry{}
	if err := webrtc.ConfigureNackWithOptions(me, reg,
		[]nack.GeneratorOption{nack.GeneratorSize(nackBuffer)},
		nack.ResponderSize(nackBuffer)); err != nil {
		return nil, err
	}
	if err := webrtc.ConfigureRTCPReports(reg); err != nil {
		return nil, err
	}
	// Bandwidth feedback, which lets the sending browser ramp up to high bitrates.
	if err := webrtc.ConfigureTWCCSender(me, reg); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(reg), webrtc.WithSettingEngine(se))
	return api.NewPeerConnection(webrtc.Configuration{BundlePolicy: webrtc.BundlePolicyMaxBundle})
}

type trackKey struct{ owner, kind string }

type pubTrack struct {
	key     trackKey
	group   string
	local   *webrtc.TrackLocalStaticRTP
	ssrc    webrtc.SSRC
	video   bool
	pub     *publication
	room    *room
	lastPLI time.Time
	// A throttled keyframe request is waiting to go out.
	pliPending bool
}

type publication struct {
	pc *webrtc.PeerConnection
}

type room struct {
	id     string
	mu     sync.Mutex // Guards every field of the room, its peers and tracks.
	peers  map[string]*Peer
	tracks map[trackKey]*pubTrack
}

// Peer is one participant in one room.
type Peer struct {
	id   string
	sfu  *SFU
	room *room
	send func(op string, data map[string]any)

	canSpeak, canVideo atomic.Bool

	pubs     map[string]*publication
	watching map[string]bool
	sub      *webrtc.PeerConnection
	senders  map[trackKey]*webrtc.RTPSender
	sent     map[trackKey]*pubTrack
	dirty    bool // Another negotiation is needed once the current one ends.
	closed   bool
}

// Join adds a participant. send must not block; it is called with room locks held.
func (s *SFU) Join(roomID, userID string, canSpeak, canVideo bool, send func(string, map[string]any)) *Peer {
	p := &Peer{
		id: userID, sfu: s, send: send,
		pubs: map[string]*publication{}, watching: map[string]bool{},
		senders: map[trackKey]*webrtc.RTPSender{}, sent: map[trackKey]*pubTrack{},
	}
	p.canSpeak.Store(canSpeak)
	p.canVideo.Store(canVideo)

	s.mu.Lock()
	r := s.rooms[roomID]
	if r == nil {
		r = &room{id: roomID, peers: map[string]*Peer{}, tracks: map[trackKey]*pubTrack{}}
		s.rooms[roomID] = r
	}
	r.mu.Lock()
	s.mu.Unlock()
	defer r.mu.Unlock()
	p.room = r
	r.peers[userID] = p
	p.sync()
	return p
}

// Close removes the participant and everything they publish.
func (p *Peer) Close() {
	r, s := p.room, p.sfu
	s.mu.Lock()
	r.mu.Lock()
	if p.closed {
		r.mu.Unlock()
		s.mu.Unlock()
		return
	}
	p.closed = true
	var pcs []*webrtc.PeerConnection
	for g := range p.pubs {
		pcs = append(pcs, p.dropPub(g))
	}
	if p.sub != nil {
		pcs = append(pcs, p.sub)
	}
	if r.peers[p.id] == p {
		delete(r.peers, p.id)
	}
	if len(r.peers) == 0 {
		delete(s.rooms, r.id)
	}
	r.syncAll()
	r.mu.Unlock()
	s.mu.Unlock()
	for _, pc := range pcs {
		_ = pc.Close()
	}
}

// SetPermissions takes effect immediately, including on streams already running.
func (p *Peer) SetPermissions(canSpeak, canVideo bool) {
	p.canSpeak.Store(canSpeak)
	p.canVideo.Store(canVideo)
}

func (p *Peer) allowed(kind string) bool {
	if kind == KindMic {
		return p.canSpeak.Load()
	}
	return p.canVideo.Load()
}

// Publish answers a client's offer. kinds maps SDP mids to track kinds.
func (p *Peer) Publish(group, sdp string, kinds map[string]string) (string, error) {
	valid := groupKinds[group]
	if valid == nil || !p.allowed(group) {
		return "", errors.New("not allowed to publish this")
	}
	for _, k := range kinds {
		if !valid[k] {
			return "", errors.New("unknown track kind")
		}
	}
	pc, err := p.sfu.newPC()
	if err != nil {
		return "", err
	}
	pub := &publication{pc: pc}
	pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		for _, tr := range pc.GetTransceivers() {
			if tr.Receiver() == recv {
				if kind := kinds[tr.Mid()]; kind != "" {
					p.forward(pub, group, kind, remote)
				}
				return
			}
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if st == webrtc.PeerConnectionStateFailed {
			p.unpublish(group, pub)
		}
	})
	answer, err := answerOffer(pc, sdp)
	if err != nil {
		_ = pc.Close()
		return "", err
	}

	p.room.mu.Lock()
	if p.closed {
		p.room.mu.Unlock()
		_ = pc.Close()
		return "", errors.New("left the call")
	}
	var old *webrtc.PeerConnection
	if p.pubs[group] != nil {
		old = p.dropPub(group)
		p.room.syncAll()
	}
	p.pubs[group] = pub
	p.room.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return answer, nil
}

func answerOffer(pc *webrtc.PeerConnection, sdp string) (string, error) {
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return "", err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	return setLocalAndGather(pc, answer)
}

// setLocalAndGather returns a description that already contains every candidate,
// so there is no trickle signalling.
func setLocalAndGather(pc *webrtc.PeerConnection, d webrtc.SessionDescription) (string, error) {
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(d); err != nil {
		return "", err
	}
	select {
	case <-done:
	case <-time.After(gatherTimeout):
	}
	return pc.LocalDescription().SDP, nil
}

// Unpublish stops a group of tracks.
func (p *Peer) Unpublish(group string) { p.unpublish(group, nil) }

func (p *Peer) unpublish(group string, only *publication) {
	p.room.mu.Lock()
	cur := p.pubs[group]
	if cur == nil || (only != nil && cur != only) {
		p.room.mu.Unlock()
		return
	}
	pc := p.dropPub(group)
	p.room.syncAll()
	p.room.mu.Unlock()
	_ = pc.Close()
}

// dropPub forgets a publication; the caller closes the returned connection
// after releasing the room lock.
func (p *Peer) dropPub(group string) *webrtc.PeerConnection {
	pub := p.pubs[group]
	delete(p.pubs, group)
	for k, t := range p.room.tracks {
		if t.pub == pub {
			delete(p.room.tracks, k)
		}
	}
	return pub.pc
}

func (p *Peer) forward(pub *publication, group, kind string, remote *webrtc.TrackRemote) {
	local, err := webrtc.NewTrackLocalStaticRTP(remote.Codec().RTPCodecCapability, kind, p.id+"_"+kind)
	if err != nil {
		slog.Error("create forwarded track", "err", err)
		return
	}
	t := &pubTrack{
		key: trackKey{p.id, kind}, group: group, local: local, ssrc: remote.SSRC(),
		video: remote.Kind() == webrtc.RTPCodecTypeVideo, pub: pub, room: p.room,
	}
	r := p.room
	r.mu.Lock()
	// The client can't send media before it has our answer, which Publish only
	// returns once the publication is stored, so a mismatch means it was replaced.
	if p.closed || p.pubs[group] != pub {
		r.mu.Unlock()
		return
	}
	r.tracks[t.key] = t
	r.syncAll()
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		if r.tracks[t.key] == t {
			delete(r.tracks, t.key)
			r.syncAll()
		}
		r.mu.Unlock()
	}()
	for {
		pkt, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		if !p.allowed(kind) {
			continue
		}
		// Extension ids are negotiated per connection; the interceptors add
		// the ones each receiver expects.
		pkt.Extension, pkt.Extensions = false, nil
		if err := local.WriteRTP(pkt); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			slog.Debug("forward packet", "err", err)
		}
	}
}

// Watch opts in to, or out of, another participant's screen share.
func (p *Peer) Watch(owner string, on bool) {
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	if on {
		p.watching[owner] = true
	} else {
		delete(p.watching, owner)
	}
	p.sync()
}

func (r *room) syncAll() {
	for _, p := range r.peers {
		p.sync()
	}
}

func (p *Peer) wants(t *pubTrack) bool {
	if t.key.owner == p.id {
		return false
	}
	return t.group != "screen" || p.watching[t.key.owner]
}

// sync reconciles what this peer receives with what the room has. Room lock held.
func (p *Peer) sync() {
	if p.closed {
		return
	}
	changed := false
	for k, t := range p.sent {
		if p.room.tracks[k] != t || !p.wants(t) {
			if err := p.sub.RemoveTrack(p.senders[k]); err != nil {
				slog.Debug("remove track", "err", err)
			}
			delete(p.sent, k)
			delete(p.senders, k)
			changed = true
		}
	}
	for k, t := range p.room.tracks {
		if p.sent[k] != nil || !p.wants(t) {
			continue
		}
		if p.sub == nil {
			pc, err := p.sfu.newPC()
			if err != nil {
				slog.Error("create receiving connection", "err", err)
				return
			}
			p.sub = pc
		}
		sender, err := p.sub.AddTrack(t.local)
		if err != nil {
			slog.Error("add track", "err", err)
			continue
		}
		p.sent[k], p.senders[k] = t, sender
		changed = true
		go p.readFeedback(t, sender)
	}
	if changed {
		p.negotiate()
	}
}

func (p *Peer) negotiate() {
	if p.sub.SignalingState() != webrtc.SignalingStateStable {
		p.dirty = true
		return
	}
	p.dirty = false
	offer, err := p.sub.CreateOffer(nil)
	if err != nil {
		slog.Error("create offer", "err", err)
		return
	}
	sdp, err := setLocalAndGather(p.sub, offer)
	if err != nil {
		slog.Error("set offer", "err", err)
		return
	}
	p.send("voice_offer", map[string]any{"sdp": sdp})
}

// Answer completes a negotiation started by a voice_offer.
func (p *Peer) Answer(sdp string) error {
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	if p.closed || p.sub == nil {
		return nil
	}
	err := p.sub.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp})
	if err != nil {
		return err
	}
	for _, t := range p.sent {
		t.requestKeyframe()
	}
	if p.dirty {
		p.negotiate()
	}
	return nil
}

// readFeedback relays keyframe requests from a viewer to the publisher.
func (p *Peer) readFeedback(t *pubTrack, sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				p.room.mu.Lock()
				t.requestKeyframe()
				p.room.mu.Unlock()
			}
		}
	}
}

// requestKeyframe asks the publisher for a full frame, at most once per
// keyframeSpacing. Requests in between are answered at the end of that period
// rather than dropped, or the viewer who asked could be left with a black tile.
// Room lock held.
func (t *pubTrack) requestKeyframe() {
	if !t.video || t.pliPending {
		return
	}
	pc, ssrc := t.pub.pc, uint32(t.ssrc)
	pli := func() { _ = pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}}) }
	wait := keyframeSpacing - time.Since(t.lastPLI)
	if wait <= 0 {
		t.lastPLI = time.Now()
		go pli()
		return
	}
	t.pliPending = true
	time.AfterFunc(wait, func() {
		t.room.mu.Lock()
		t.pliPending, t.lastPLI = false, time.Now()
		t.room.mu.Unlock()
		pli()
	})
}
