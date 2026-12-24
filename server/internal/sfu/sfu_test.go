package sfu

import (
	"net"
	"testing"
	"time"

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
func view(t *testing.T, s *SFU, room, id string) *viewer {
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
	})
	v.peer = s.Join(room, id, true, true, func(op string, d map[string]any) { v.offers <- d["sdp"].(string) })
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
