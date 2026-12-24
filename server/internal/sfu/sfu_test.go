package sfu

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func offer(t *testing.T, pc *webrtc.PeerConnection) string {
	t.Helper()
	o, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	sdp, err := setLocalAndGather(pc, o)
	if err != nil {
		t.Fatal(err)
	}
	return sdp
}

type viewer struct {
	peer   *Peer
	tracks chan string
	offers chan string
}

// view joins the room and answers every offer like a browser would.
func view(t *testing.T, s *SFU, room, id string, packets ...func(*rtp.Packet)) *viewer {
	t.Helper()
	v := &viewer{tracks: make(chan string, 16), offers: make(chan string, 16)}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if _, _, err := tr.ReadRTP(); err == nil {
			v.tracks <- tr.StreamID()
		}
		for len(packets) > 0 {
			pkt, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			packets[0](pkt)
		}
	})
	v.peer = s.Join(room, id, true, true, func(op string, d map[string]any) {
		if op == "voice_offer" {
			v.offers <- d["sdp"].(string)
		}
	})
	go func() {
		for sdp := range v.offers {
			answer, err := answerOffer(pc, sdp)
			if pc.SignalingState() == webrtc.SignalingStateClosed {
				return // The test is over.
			}
			if err != nil {
				t.Error(err)
				return
			}
			if err := v.peer.Answer(answer); err != nil {
				t.Error(err)
			}
		}
	}()
	return v
}

func (v *viewer) expect(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-v.tracks:
		if got != want {
			t.Fatalf("received %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("never received %q", want)
	}
}

func (v *viewer) expectNothing(t *testing.T) {
	t.Helper()
	select {
	case got := <-v.tracks:
		t.Fatalf("unexpectedly received %q", got)
	case <-time.After(700 * time.Millisecond):
	}
}

// publish sends a stream of the given kind until the test ends.
func publish(t *testing.T, p *Peer, group, kind, mime string) {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: mime}, kind, kind)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	answer, err := p.Publish(group, offer(t, pc), map[string]string{"0": kind})
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for pc.ConnectionState() != webrtc.PeerConnectionStateClosed {
			_ = track.WriteSample(media.Sample{Data: []byte{0x10, 1, 2, 3}, Duration: 20 * time.Millisecond})
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func newSFU(t *testing.T) *SFU {
	t.Helper()
	s, err := New(Config{Port: freePort(t), Loopback: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestForwarding(t *testing.T) {
	s := newSFU(t)
	alice := view(t, s, "room", "alice")
	bob := view(t, s, "room", "bob")
	other := view(t, s, "elsewhere", "eve")

	publish(t, alice.peer, "mic", KindMic, webrtc.MimeTypeOpus)
	bob.expect(t, "alice_mic")

	// Screen shares are only sent to people who chose to watch.
	publish(t, alice.peer, "screen", KindScreen, webrtc.MimeTypeVP8)
	bob.expectNothing(t)
	bob.peer.Watch("alice", true)
	bob.expect(t, "alice_screen")

	// Someone joining late receives what is already being sent.
	carol := view(t, s, "room", "carol")
	carol.expect(t, "alice_mic")

	// Stopping and starting again reuses the viewer's connection.
	alice.peer.Unpublish("screen")
	publish(t, alice.peer, "screen", KindScreen, webrtc.MimeTypeVP8)
	bob.expect(t, "alice_screen")

	other.expectNothing(t)
	select {
	case got := <-alice.tracks:
		t.Fatalf("alice heard herself: %q", got)
	default:
	}
}

func TestPublishPermissions(t *testing.T) {
	s := newSFU(t)
	p := s.Join("room", "alice", false, false, func(string, map[string]any) {})
	for _, group := range []string{"mic", "camera", "screen", "nonsense"} {
		if _, err := p.Publish(group, "", nil); err == nil {
			t.Errorf("published %q without permission", group)
		}
	}

	// Revoking a permission silences a stream that is already running.
	alice := view(t, s, "room2", "alice")
	bob := view(t, s, "room2", "bob")
	publish(t, alice.peer, "mic", KindMic, webrtc.MimeTypeOpus)
	alice.peer.SetPermissions(false, true)
	bob.expectNothing(t)
	alice.peer.SetPermissions(true, true)
	bob.expect(t, "alice_mic")
}

func TestLastLeaverRemovesRoom(t *testing.T) {
	s := newSFU(t)
	a := s.Join("room", "a", true, true, func(string, map[string]any) {})
	b := s.Join("room", "b", true, true, func(string, map[string]any) {})
	a.Close()
	a.Close()
	b.Close()
	if len(s.rooms) != 0 {
		t.Fatal("room was not cleaned up")
	}
}

// publishSizes sends a video in three sizes, the way browsers do. The second
// byte of every payload tells which one it is.
func publishSizes(t *testing.T, p *Peer, kind string) {
	t.Helper()
	me := &webrtc.MediaEngine{}
	if err := errors.Join(me.RegisterDefaultCodecs(), webrtc.ConfigureSimulcastExtensionHeaders(me)); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	var tracks []*webrtc.TrackLocalStaticRTP
	var sender *webrtc.RTPSender
	for _, rid := range []string{"q", "h", "f"} {
		track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8}, kind, kind, webrtc.WithRTPStreamID(rid))
		if err != nil {
			t.Fatal(err)
		}
		if sender == nil {
			sender, err = pc.AddTrack(track)
		} else {
			err = sender.AddEncoding(track)
		}
		if err != nil {
			t.Fatal(err)
		}
		tracks = append(tracks, track)
	}
	answer, err := p.Publish(kind, offer(t, pc), map[string]string{"0": kind})
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]uint8{}
	for _, e := range sender.GetParameters().HeaderExtensions {
		ids[e.URI] = uint8(e.ID)
	}
	go func() {
		for seq := uint16(0); pc.ConnectionState() != webrtc.PeerConnectionStateClosed; seq++ {
			for level, track := range tracks {
				// All of them are keyframes, so every switch happens at once.
				pkt := &rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: seq + uint16(level)*20_000, Timestamp: uint32(seq) * 1800}, Payload: []byte{0x10, 0, byte(level)}}
				_ = pkt.SetExtension(ids[sdp.SDESMidURI], []byte("0"))
				_ = pkt.SetExtension(ids[sdp.SDESRTPStreamIDURI], []byte(track.RID()))
				_ = track.WriteRTP(pkt)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func TestSizesSwitchWithoutASeam(t *testing.T) {
	s := newSFU(t)
	owner := s.Join("room", "owner", true, true, func(string, map[string]any) {})
	var mu sync.Mutex
	var problem string
	seen := make(chan byte, 1000)
	var last *rtp.Packet
	v := view(t, s, "room", "viewer", func(pkt *rtp.Packet) {
		mu.Lock()
		defer mu.Unlock()
		if last != nil && (pkt.SequenceNumber != last.SequenceNumber+1 || int32(pkt.Timestamp-last.Timestamp) < 0) {
			problem = fmt.Sprintf("%d at %d followed %d at %d", pkt.SequenceNumber, pkt.Timestamp, last.SequenceNumber, last.Timestamp)
		}
		last = pkt
		if len(pkt.Payload) > 2 { // Padding has none.
			select {
			case seen <- pkt.Payload[2]:
			default:
			}
		}
	})
	v.peer.Watch("owner", true)
	publishSizes(t, owner, KindScreen)
	for _, c := range []struct {
		quality string
		level   byte
	}{{"low", levelLow}, {"high", levelHigh}, {"medium", levelMedium}, {"auto", levelHigh}} {
		v.peer.SetQuality("owner", KindScreen, c.quality)
		deadline := time.After(20 * time.Second)
		for got := byte(255); got != c.level; {
			select {
			case got = <-seen:
			case <-deadline:
				t.Fatalf("%s: still receiving size %d", c.quality, got)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if problem != "" {
		t.Error(problem)
	}
}
