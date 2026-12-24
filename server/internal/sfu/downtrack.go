package sfu

import (
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// rewriter joins packets of different sizes of a video, and padding, into what
// looks like a single uninterrupted stream to the viewer.
type rewriter struct {
	started bool
	// Which offset applies from which incoming sequence number on. Padding
	// shifts later packets, but a late one must keep the number it would have had.
	segments []segment
	tsOffset uint32
	lastIn   uint16
	lastOut  uint16
	lastTS   uint32
	lastAt   time.Time
	atEnd    bool // The newest packet ended a frame.
}

type segment struct{ from, offset uint16 }

const (
	maxSegments = 128
	lateWindow  = 4096
)

func after(a, b uint16) bool { return int16(a-b) > 0 }

// begin makes the next packet, which starts a keyframe, continue the stream.
func (r *rewriter) begin(h *rtp.Header, now time.Time) {
	offset := uint16(0)
	if r.started {
		offset = r.lastOut + 1 - h.SequenceNumber
		r.tsOffset = r.lastTS + max(1, uint32(now.Sub(r.lastAt).Milliseconds()*90)) - h.Timestamp
	}
	r.started = true
	r.segments = append(r.segments[:0], segment{h.SequenceNumber, offset})
	r.lastIn = h.SequenceNumber - 1
}

// apply renumbers a packet, or reports that it is too late to matter.
func (r *rewriter) apply(h *rtp.Header, now time.Time) bool {
	in := h.SequenceNumber
	i := len(r.segments) - 1
	for i >= 0 && after(r.segments[i].from, in) {
		i--
	}
	if i < 0 {
		return false
	}
	h.SequenceNumber = in + r.segments[i].offset
	h.Timestamp += r.tsOffset
	if after(in, r.lastIn) {
		r.lastIn, r.lastOut, r.lastTS, r.lastAt, r.atEnd = in, h.SequenceNumber, h.Timestamp, now, h.Marker
		// Sequence numbers wrap, so the start of the segment has to keep up.
		if last := &r.segments[len(r.segments)-1]; in-last.from > 2*lateWindow {
			last.from = in - lateWindow
			r.segments = append(r.segments[:0], *last)
		}
	}
	return true
}

// pad returns the header of an extra packet. Only allowed between frames.
func (r *rewriter) pad() rtp.Header {
	r.lastOut++
	next := r.lastIn + 1
	if last := &r.segments[len(r.segments)-1]; last.from == next {
		last.offset++
	} else {
		if len(r.segments) == maxSegments {
			r.segments = append(r.segments[:0], r.segments[1:]...)
		}
		r.segments = append(r.segments, segment{next, last.offset + 1})
	}
	return rtp.Header{Version: 2, Padding: true, PaddingSize: 255, SequenceNumber: r.lastOut, Timestamp: r.lastTS}
}

// paddingWire is roughly what a padding packet takes on the network.
const paddingWire = 255 + 24

// downTrack is one video on its way to one viewer.
type downTrack struct {
	track *pubTrack
	local *webrtc.TrackLocalStaticRTP

	mu      sync.Mutex
	rw      rewriter
	current int // The size being forwarded, or levelNone.
	target  int // The size wanted. Switching waits for one of its keyframes.
	pinned  int
	hold    bool // Send nothing until the switch, so a full connection can drain.
	link    *link
	ssrc    uint32
	padding int // Bytes waiting for the end of a frame.
	told    [2]int
}

func newDownTrack(t *pubTrack, pinned int) (*downTrack, error) {
	local, err := webrtc.NewTrackLocalStaticRTP(t.codec, t.key.kind, t.key.owner+"_"+t.key.kind)
	return &downTrack{track: t, local: local, current: levelNone, target: levelNone, pinned: pinned}, err
}

func (d *downTrack) write(level int, pkt *rtp.Packet, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if level != d.current && level == d.target && startsKeyframe(d.track.codec.MimeType, pkt.Payload) {
		d.current = level
		d.hold = false
		d.rw.begin(&pkt.Header, now)
		d.link.onSwitch(d.ssrc, pkt.SequenceNumber+d.rw.segments[0].offset)
	}
	if level != d.current || d.hold {
		return
	}
	out := *pkt
	if !d.rw.apply(&out.Header, now) {
		return
	}
	_ = d.local.WriteRTP(&out)
	d.flushPadding()
}

// pad queues padding, which leaves as soon as the current frame is complete.
func (d *downTrack) pad(bytes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.padding = min(d.padding+bytes, int(maxProbeRate/8/10)) // 100 ms worth at most.
	d.flushPadding()
}

func (d *downTrack) flushPadding() {
	if d.current == levelNone || d.hold || !d.rw.atEnd {
		return
	}
	for ; d.padding >= paddingWire; d.padding -= paddingWire {
		_ = d.local.WriteRTP(&rtp.Packet{Header: d.rw.pad()})
	}
}

// aim changes the wanted size and asks for the keyframe that is needed first.
func (d *downTrack) aim(level int, hurry bool) {
	d.mu.Lock()
	if level != d.target {
		d.hold = hurry && d.current != levelNone && level != d.current
	}
	d.target = level
	waiting := level != levelNone && d.current != level
	d.mu.Unlock()
	if waiting {
		d.track.requestKeyframe(level)
	}
}

// refresh is called when the viewer can't decode without a new keyframe.
func (d *downTrack) refresh() {
	d.mu.Lock()
	level := d.current
	if level == levelNone {
		level = d.target
	}
	d.mu.Unlock()
	if level != levelNone {
		d.track.requestKeyframe(level)
	}
}

// startsKeyframe reports whether an RTP payload is the first of a keyframe.
func startsKeyframe(mime string, p []byte) bool {
	if len(p) < 2 {
		return false
	}
	switch strings.ToLower(mime) {
	case "video/vp8": // RFC 7741
		start := p[0]&0x10 != 0 && p[0]&0x07 == 0
		i := 1
		if p[0]&0x80 != 0 {
			x := p[1]
			i = 2
			if x&0x80 != 0 {
				if i >= len(p) {
					return false
				}
				if p[i]&0x80 != 0 {
					i++
				}
				i++
			}
			if x&0x40 != 0 {
				i++
			}
			if x&0x30 != 0 {
				i++
			}
		}
		return start && i < len(p) && p[i]&0x01 == 0
	case "video/vp9": // RFC 9628: begins a frame, not predicted from another.
		return p[0]&0x08 != 0 && p[0]&0x40 == 0
	case "video/h264": // RFC 6184: a sequence parameter set, alone or bundled.
		switch p[0] & 0x1f {
		case 7:
			return true
		case 24:
			for i := 1; i+2 < len(p); i += 2 + int(p[i])<<8 + int(p[i+1]) {
				if p[i+2]&0x1f == 7 {
					return true
				}
			}
		}
		return false
	case "video/av1": // Starts a new coded video sequence.
		return p[0]&0x08 != 0
	}
	return true // Unknown codecs are never sent in more than one size.
}
