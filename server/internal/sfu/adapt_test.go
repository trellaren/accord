package sfu

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// simLink is a connection with a fixed capacity and a queue in front of it.
type simLink struct {
	t        *testing.T
	link     *link
	adapter  adapter
	stream   *adaptStream
	capacity float64
	jitter   time.Duration

	now      time.Time
	seq      uint16
	freeAt   time.Time // When the queue will have drained.
	pending  []arrival
	due      []time.Time
	padding  float64
	debt     float64
	maxQueue time.Duration
	spent    [levels]time.Duration
}

const simMaxQueue = 400 * time.Millisecond

func newSim(t *testing.T, capacity float64) *simLink {
	return &simLink{
		t: t, link: newLink(), capacity: capacity, now: time.Unix(1000, 0),
		stream: &adaptStream{level: levelNone, pinned: levelAuto, screen: true, levels: [levels]levelInfo{{true, 1.2e6}, {true, 10e6}, {true, 40e6}}},
	}
}

func (s *simLink) run(d time.Duration) {
	const tick = 5 * time.Millisecond
	for end := s.now.Add(d); s.now.Before(end); s.now = s.now.Add(tick) {
		s.debt += (s.stream.rate() + s.padding + 100e3) / 8 * tick.Seconds()
		for ; s.debt > 0; s.debt -= 1200 {
			s.link.onSent(s.seq, 1200, s.now)
			if s.freeAt.Before(s.now) {
				s.freeAt = s.now
			}
			a := arrival{seq: s.seq}
			queue := s.freeAt.Sub(s.now)
			s.maxQueue = max(s.maxQueue, queue)
			if queue < simMaxQueue {
				s.freeAt = s.freeAt.Add(time.Duration(1200 * 8 / s.capacity * float64(time.Second)))
				a.got = true
				// The viewer's clock is unrelated to ours.
				a.at = s.freeAt.Sub(time.Unix(0, 0)) - 500*time.Second + 20*time.Millisecond
				if s.jitter > 0 {
					a.at += rand.N(s.jitter)
				}
			}
			s.seq++
			s.pending = append(s.pending, a)
			s.due = append(s.due, s.freeAt.Add(40*time.Millisecond))
		}
		if s.now.UnixMilli()%50 == 0 {
			n := 0
			for n < len(s.due) && !s.due[n].After(s.now) {
				n++
			}
			if n > 0 {
				s.link.onFeedback(s.pending[:n], s.now)
				s.pending, s.due = s.pending[n:], s.due[n:]
			}
		}
		if s.now.UnixMilli()%100 == 0 {
			s.padding = s.adapter.step(s.now, s.link.status(s.now), map[any]*adaptStream{"screen": s.stream})
		}
		if s.stream.level != levelNone {
			s.spent[s.stream.level] += tick
		}
	}
}

func (s *simLink) expect(level int) {
	s.t.Helper()
	if s.stream.level != level {
		s.t.Errorf("level %d on %.0f Mbps, want %d (time per level %v)", s.stream.level, s.capacity/1e6, level, s.spent)
	}
}

func TestFastViewerGetsTheFullStreamQuickly(t *testing.T) {
	s := newSim(t, 100e6)
	s.run(8 * time.Second)
	s.expect(levelHigh)
}

func TestSlowViewersSettle(t *testing.T) {
	for capacity, want := range map[float64]int{2e6: levelLow, 6e6: levelLow, 15e6: levelMedium, 25e6: levelMedium} {
		s := newSim(t, capacity)
		s.run(3 * time.Minute)
		s.expect(want)
		if wrong := s.spent[want] * 100 / (3 * time.Minute); wrong < 90 {
			t.Errorf("%.0f Mbps: only %d%% of the time at the right level: %v", capacity/1e6, wrong, s.spent)
		}
	}
}

func TestProbingDoesNotDisturb(t *testing.T) {
	// 15 Mbps carries the medium size but not the large one.
	s := newSim(t, 15e6)
	s.run(30 * time.Second)
	s.maxQueue = 0
	s.run(2 * time.Minute)
	if s.maxQueue > 350*time.Millisecond {
		t.Errorf("probing delayed the stream by %v", s.maxQueue)
	}
	s.expect(levelMedium)
}

func TestFollowsAChangingConnection(t *testing.T) {
	s := newSim(t, 100e6)
	s.run(10 * time.Second)
	s.expect(levelHigh)
	s.capacity = 4e6
	s.run(4 * time.Second)
	s.expect(levelLow)
	s.capacity = 100e6
	s.run(time.Minute)
	s.expect(levelHigh)
}

func TestOrdinaryJitterIsIgnored(t *testing.T) {
	s := newSim(t, 100e6)
	s.jitter = 80 * time.Millisecond
	s.run(20 * time.Second)
	s.expect(levelHigh)
}

func TestPinnedAndMissingLevels(t *testing.T) {
	s := newSim(t, 100e6)
	s.stream.pinned = levelLow
	s.run(10 * time.Second)
	s.expect(levelLow)
	s.stream.pinned = levelAuto
	s.stream.levels[levelHigh].live = false
	s.run(20 * time.Second)
	s.expect(levelMedium)
	// A streamer who sends one size leaves nothing to choose.
	s.stream.levels = [levels]levelInfo{levelHigh: {true, 40e6}}
	s.capacity = 5e6
	s.run(5 * time.Second)
	s.expect(levelHigh)
}

func TestFacesGiveWayToTheScreen(t *testing.T) {
	three := [levels]levelInfo{{true, 1e6}, {true, 4e6}, {true, 10e6}}
	face := &adaptStream{level: levelHigh, pinned: levelAuto, levels: three}
	screen := &adaptStream{level: levelHigh, pinned: levelAuto, levels: three, screen: true}
	slow := linkStatus{known: true, queues: []time.Duration{time.Second, time.Second}, rate: 15e6}
	var a adapter
	a.step(time.Unix(1, 0), slow, map[any]*adaptStream{1: face, 2: screen})
	if face.level != levelLow || screen.level != levelHigh {
		t.Errorf("face %d, screen %d", face.level, screen.level)
	}
}

func TestViewersWithoutFeedbackGetEverything(t *testing.T) {
	s := newSim(t, 0)
	var a adapter
	streams := map[any]*adaptStream{1: s.stream}
	a.step(s.now, linkStatus{}, streams)
	s.expect(levelLow)
	a.step(s.now, linkStatus{waited: 5 * time.Second}, streams)
	s.expect(levelHigh)
}

func TestParseFeedback(t *testing.T) {
	fb := &rtcp.TransportLayerCC{
		BaseSequenceNumber: 65535, PacketStatusCount: 4, ReferenceTime: 2,
		PacketChunks: []rtcp.PacketStatusChunk{
			&rtcp.RunLengthChunk{PacketStatusSymbol: rtcp.TypeTCCPacketReceivedSmallDelta, RunLength: 1},
			&rtcp.StatusVectorChunk{SymbolList: []uint16{rtcp.TypeTCCPacketNotReceived, rtcp.TypeTCCPacketReceivedLargeDelta, rtcp.TypeTCCPacketReceivedSmallDelta, 0, 0, 0}},
		},
		RecvDeltas: []*rtcp.RecvDelta{{Delta: 1000}, {Delta: -500}, {Delta: 250}},
	}
	want := []arrival{{65535, true, 129 * time.Millisecond}, {0, false, 0}, {1, true, 128500 * time.Microsecond}, {2, true, 128750 * time.Microsecond}}
	got := parseFeedback(fb)
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("packet %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestRewriterIsSeamless(t *testing.T) {
	var r rewriter
	now := time.Unix(1, 0)
	apply := func(seq uint16, ts uint32, marker bool) (uint16, uint32, bool) {
		h := rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: marker}
		ok := r.apply(&h, now)
		return h.SequenceNumber, h.Timestamp, ok
	}
	r.begin(&rtp.Header{SequenceNumber: 65534, Timestamp: 100}, now)
	apply(65534, 100, false)
	// 65535 is late. Padding goes out in the meantime and must not take its number.
	if seq, _, _ := apply(0, 100, true); seq != 0 || !r.atEnd {
		t.Fatalf("seq %d, end %v", seq, r.atEnd)
	}
	if a, b := r.pad(), r.pad(); a.SequenceNumber != 1 || b.SequenceNumber != 2 || b.Timestamp != 100 {
		t.Fatalf("padding %d %d", a.SequenceNumber, b.SequenceNumber)
	}
	if seq, _, ok := apply(65535, 100, false); !ok || seq != 65535 {
		t.Errorf("late packet became %d, %v", seq, ok)
	}
	if seq, ts, _ := apply(1, 3100, true); seq != 3 || ts != 3100 {
		t.Errorf("after padding: %d at %d", seq, ts)
	}
	// Another size has unrelated numbers.
	now = now.Add(20 * time.Millisecond)
	r.begin(&rtp.Header{SequenceNumber: 40000, Timestamp: 7}, now)
	if seq, ts, _ := apply(40000, 7, true); seq != 4 || ts != 3100+1800 {
		t.Errorf("after switching: %d at %d", seq, ts)
	}
	if _, _, ok := apply(39999, 7, false); ok {
		t.Error("a packet from before the switch got through")
	}
	// Numbers wrap many times during a long stream.
	for i := range 300_000 {
		if seq, _, ok := apply(uint16(40001+i), 7, true); !ok || seq != uint16(5+i) {
			t.Fatalf("packet %d became %d, %v", i, seq, ok)
		}
	}
}

func TestStartsKeyframe(t *testing.T) {
	for _, c := range []struct {
		mime    string
		payload []byte
		want    bool
	}{
		{"video/VP8", []byte{0x10, 0x10}, true},
		{"video/VP8", []byte{0x10, 0x11}, false},
		{"video/VP8", []byte{0x90, 0x80, 0x81, 0x23, 0x10}, true}, // 15 bit picture id.
		{"video/VP8", []byte{0x80, 0x80, 0x81, 0x23, 0x10}, false},
		{"video/VP9", []byte{0x88, 0}, true},
		{"video/VP9", []byte{0xc8, 0}, false},
		{"video/VP9", []byte{0x80, 0}, false},
		{"video/H264", []byte{0x67, 1}, true},
		{"video/H264", []byte{0x78, 0, 2, 0x09, 0x10, 0, 2, 0x67, 1}, true},
		{"video/H264", []byte{0x61, 1}, false},
		{"video/AV1", []byte{0x18, 0}, true},
		{"video/AV1", []byte{0x10, 0}, false},
		{"video/AV1", nil, false},
	} {
		if got := startsKeyframe(c.mime, c.payload); got != c.want {
			t.Errorf("%s %x: %v", c.mime, c.payload, got)
		}
	}
}

func TestNothingFromBeforeASwitchIsResent(t *testing.T) {
	l := newLink()
	l.onSwitch(7, 65535)
	n := &rtcp.TransportLayerNack{MediaSSRC: 7, Nacks: rtcp.NackPairsFromSequenceNumbers([]uint16{65530, 65534, 65535, 3})}
	l.filterNack(n, time.Unix(1, 0))
	var got []uint16
	for _, p := range n.Nacks {
		got = append(got, p.PacketList()...)
	}
	if len(got) != 2 || got[0] != 65535 || got[1] != 3 {
		t.Errorf("resending %v", got)
	}
}
