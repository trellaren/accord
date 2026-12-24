package sfu

import (
	"math"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
)

const (
	linkWindow   = 250 * time.Millisecond
	linkWindows  = 4
	baseLifetime = 20 * time.Second
	sentRing     = 1 << 14
)

// link watches how packets travel to one viewer. Browsers report when each
// packet arrived (transport-wide congestion control feedback), which shows a
// queue building up on a slow connection before anything is lost.
type link struct {
	mu   sync.Mutex
	sent [sentRing]sentPacket

	// The lowest delay seen recently is what the path takes with empty queues.
	base, oldBase time.Duration
	baseSince     time.Time

	cur     window
	windows []window // Finished ones, newest last.

	firstSent, lastSent, lastFeedback time.Time

	// Where each video last switched size, by SSRC. What was lost before that is
	// no longer of use, and resending it would keep a slow connection full.
	switched map[uint32]uint16

	resendBudget float64 // Packets that may be resent now on a full connection.
	resendAt     time.Time
}

type sentPacket struct {
	at   time.Time
	size int
	seq  uint16
}

type window struct {
	start    time.Time
	minDelay time.Duration
	bytes    int
	got      int
	lost     int
	length   time.Duration
	queue    time.Duration
}

// linkStatus summarises the last second.
type linkStatus struct {
	known   bool            // The viewer reports feedback at all.
	queues  []time.Duration // Per window, newest last.
	loss    float64
	recent  float64 // Loss in the newest window alone.
	losing  bool    // The newest window had losses too.
	packets int
	rate    float64 // Bits per second that arrived.
	stalled bool    // Packets go out but no feedback comes back.
	waited  time.Duration
}

func newLink() *link {
	return &link{base: math.MaxInt64, oldBase: math.MaxInt64, switched: map[uint32]uint16{}}
}

func (l *link) onSwitch(ssrc uint32, seq uint16) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.switched[ssrc] = seq
}

// filterNack drops requests for packets from before the last switch. On a full
// connection it also limits the rest to a fifth of what gets through, because
// resending would only push out newer packets.
func (l *link) filterNack(n *rtcp.TransportLayerNack, now time.Time) {
	s := l.status(now)
	full := s.congested()
	l.mu.Lock()
	defer l.mu.Unlock()
	first, switched := l.switched[n.MediaSSRC]
	perSecond := max(s.rate, 500e3) * 0.2 / 8 / 1200
	l.resendBudget = min(l.resendBudget+perSecond*now.Sub(l.resendAt).Seconds(), max(perSecond/4, 1))
	l.resendAt = now
	var keep []uint16
	for _, pair := range n.Nacks {
		for _, seq := range pair.PacketList() {
			if switched && after(first, seq) || full && l.resendBudget < 1 {
				continue
			}
			if full {
				l.resendBudget--
			}
			keep = append(keep, seq)
		}
	}
	n.Nacks = rtcp.NackPairsFromSequenceNumbers(keep)
}

func (l *link) onSent(seq uint16, size int, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent[seq%sentRing] = sentPacket{at: now, size: size, seq: seq}
	if l.firstSent.IsZero() {
		l.firstSent = now
	}
	l.lastSent = now
}

// arrival is one packet from a feedback report. at is on the viewer's clock.
type arrival struct {
	seq uint16
	got bool
	at  time.Duration
}

func parseFeedback(fb *rtcp.TransportLayerCC) []arrival {
	out := make([]arrival, 0, fb.PacketStatusCount)
	clock, delta := time.Duration(fb.ReferenceTime)*64*time.Millisecond, 0
	add := func(symbol uint16) {
		if len(out) >= int(fb.PacketStatusCount) {
			return
		}
		a := arrival{seq: fb.BaseSequenceNumber + uint16(len(out))}
		if (symbol == rtcp.TypeTCCPacketReceivedSmallDelta || symbol == rtcp.TypeTCCPacketReceivedLargeDelta) && delta < len(fb.RecvDeltas) {
			clock += time.Duration(fb.RecvDeltas[delta].Delta) * time.Microsecond
			delta++
			a.got, a.at = true, clock
		}
		out = append(out, a)
	}
	for _, chunk := range fb.PacketChunks {
		switch c := chunk.(type) {
		case *rtcp.RunLengthChunk:
			for range c.RunLength {
				add(c.PacketStatusSymbol)
			}
		case *rtcp.StatusVectorChunk:
			for _, s := range c.SymbolList {
				add(s)
			}
		}
	}
	return out
}

func (l *link) onFeedback(arrivals []arrival, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastFeedback = now
	if now.Sub(l.baseSince) > baseLifetime {
		l.oldBase, l.base, l.baseSince = l.base, math.MaxInt64, now
	}
	if l.cur.start.IsZero() {
		l.cur = window{start: now, minDelay: math.MaxInt64}
	}
	for _, a := range arrivals {
		p := &l.sent[a.seq%sentRing]
		if p.at.IsZero() || p.seq != a.seq {
			continue // Already counted, or too old.
		}
		if a.got {
			// Both clocks have their own zero, so only differences mean anything.
			delay := a.at - time.Duration(p.at.UnixNano())
			l.base = min(l.base, delay)
			l.cur.minDelay = min(l.cur.minDelay, delay)
			l.cur.bytes += p.size
			l.cur.got++
		} else {
			l.cur.lost++
		}
		p.at = time.Time{}
	}
	if length := now.Sub(l.cur.start); length >= linkWindow {
		w := l.cur
		w.length = length
		if w.got > 0 {
			w.queue = w.minDelay - min(l.base, l.oldBase)
		}
		if l.windows = append(l.windows, w); len(l.windows) > linkWindows {
			l.windows = l.windows[1:]
		}
		l.cur = window{start: now, minDelay: math.MaxInt64}
	}
}

func (l *link) status(now time.Time) linkStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := linkStatus{known: !l.lastFeedback.IsZero()}
	if !l.firstSent.IsZero() {
		s.waited = now.Sub(l.firstSent)
	}
	// Quiet streams get little feedback, so silence only counts while sending.
	s.stalled = s.known && now.Sub(l.lastFeedback) > 1500*time.Millisecond && now.Sub(l.lastSent) < 200*time.Millisecond
	var bytes, lost int
	var length time.Duration
	for _, w := range l.windows {
		s.queues = append(s.queues, w.queue)
		bytes, lost, length = bytes+w.bytes, lost+w.lost, length+w.length
		s.packets += w.got + w.lost
		s.recent, s.losing = 0, w.lost > 0
		if n := w.got + w.lost; n >= 20 {
			s.recent = float64(w.lost) / float64(n)
		}
	}
	if s.packets > 0 {
		s.loss = float64(lost) / float64(s.packets)
	}
	if length > 0 {
		s.rate = float64(bytes) * 8 / length.Seconds()
	}
	return s
}

// linkInterceptor feeds a link from the packets of one connection. It has to be
// registered before the interceptor that numbers packets, to see the numbers.
type linkInterceptor struct {
	interceptor.NoOp
	link *link
}

func (i *linkInterceptor) NewInterceptor(string) (interceptor.Interceptor, error) { return i, nil }

func (i *linkInterceptor) BindLocalStream(info *interceptor.StreamInfo, next interceptor.RTPWriter) interceptor.RTPWriter {
	var ext uint8
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == sdp.TransportCCURI {
			ext = uint8(e.ID)
		}
	}
	if ext == 0 {
		return next
	}
	return interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, attrs interceptor.Attributes) (int, error) {
		var tcc rtp.TransportCCExtension
		if tcc.Unmarshal(h.GetExtension(ext)) == nil {
			i.link.onSent(tcc.TransportSequence, h.MarshalSize()+len(payload)+int(h.PaddingSize), time.Now())
		}
		return next.Write(h, payload, attrs)
	})
}

func (i *linkInterceptor) BindRTCPReader(next interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, attrs interceptor.Attributes) (int, interceptor.Attributes, error) {
		n, attrs, err := next.Read(b, attrs)
		if err != nil {
			return n, attrs, err
		}
		if attrs == nil {
			attrs = interceptor.Attributes{}
		}
		pkts, err := attrs.GetRTCPPackets(b[:n])
		if err != nil {
			return n, attrs, nil //nolint:nilerr // Unreadable reports are ignored, as elsewhere.
		}
		for _, pkt := range pkts {
			switch pkt := pkt.(type) {
			case *rtcp.TransportLayerCC:
				i.link.onFeedback(parseFeedback(pkt), time.Now())
			case *rtcp.TransportLayerNack:
				// The parsed packets are shared with the interceptor that resends.
				i.link.filterNack(pkt, time.Now())
			}
		}
		return n, attrs, nil
	})
}
