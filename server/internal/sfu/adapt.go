package sfu

import "time"

// Sizes of a stream, lowest first. A stream sent in one size uses levelHigh.
const (
	levelLow = iota
	levelMedium
	levelHigh
	levels
	levelNone = -1
	levelAuto = -1
)

const (
	startBudget  = 5e6 // Assumed until a viewer's connection has been measured.
	probeLength  = 2 * time.Second
	probeRamp    = time.Second
	probeTail    = 300 * time.Millisecond // Time for the last reports to arrive.
	maxProbeRate = 12e6
	minBackoff   = 5 * time.Second
	maxBackoff   = 2 * time.Minute
	trialBackoff = time.Minute // After a step up that passed the test but still failed.
	settleTime   = 1500 * time.Millisecond
	trialTime    = 5 * time.Second // A step that is too large shows within this time.
)

// levelInfo is what the server currently receives of one size.
type levelInfo struct {
	live bool
	rate float64 // Bits per second, a slowly falling peak.
}

// adaptStream is one video a viewer receives.
type adaptStream struct {
	levels [levels]levelInfo
	level  int // What they get now, or levelNone.
	pinned int // Chosen by hand, or levelAuto.
	screen bool
	hurry  bool // Set when stepping down because the connection is full.
}

func (s *adaptStream) rate() float64 {
	if s.level == levelNone {
		return 0
	}
	return s.levels[s.level].rate
}

// nearest returns the best live level at or below want, or else the lowest one above it.
func (s *adaptStream) nearest(want int) int {
	for l := want; l >= 0; l-- {
		if s.levels[l].live {
			return l
		}
	}
	for l := want + 1; l < levels; l++ {
		if s.levels[l].live {
			return l
		}
	}
	return levelNone
}

// next returns the live level just above the current one.
func (s *adaptStream) next() int {
	for l := s.level + 1; l < levels; l++ {
		if s.levels[l].live {
			return l
		}
	}
	return levelNone
}

// adapter picks the size of every video for one viewer. It steps down when
// their connection fills up. To step up it first sends padding worth the extra
// bitrate, so a connection that can't take it never delays a real picture for long.
type adapter struct {
	settled   time.Time // No decisions before this.
	nextProbe time.Time
	backoff   time.Duration
	lastUp    time.Time

	// A step up that passed its test but was too much after all. Other steps
	// aren't held back by it.
	trialKey     any
	trialLevel   int
	blockedUntil time.Time
	blockedFor   time.Duration
	testing      bool // The last change was a step up.

	probeKey   any
	probeStart time.Time
	probeRate  float64
}

func (l linkStatus) congested() bool {
	n := len(l.queues)
	return l.stalled ||
		n >= 2 && min(l.queues[n-1], l.queues[n-2]) > 120*time.Millisecond ||
		l.packets >= 50 && l.loss > 0.12 && l.losing
}

// strained is the more careful test used while sending padding.
func (l linkStatus) strained() bool {
	n := len(l.queues)
	return l.stalled || n > 0 && l.queues[n-1] > 60*time.Millisecond || l.recent > 0.05
}

// step updates the level of every stream and returns how many bits per second
// of padding to send until the next step. Keys identify streams between steps.
func (a *adapter) step(now time.Time, link linkStatus, streams map[any]*adaptStream) float64 {
	a.backoff = max(a.backoff, minBackoff)
	total := 0.0
	for _, s := range streams {
		if s.pinned != levelAuto {
			s.level = s.nearest(s.pinned)
		} else if s.level != levelNone && !s.levels[s.level].live {
			s.level = s.nearest(s.level) // The streamer stopped sending this size.
		}
		total += s.rate()
	}
	for _, s := range streams {
		if s.level != levelNone {
			continue
		}
		s.level = s.nearest(levelLow)
		for s.level != levelNone {
			up := s.next()
			// A size that only just started has no known rate yet.
			if up == levelNone || s.levels[up].rate == 0 || total+s.levels[up].rate > max(startBudget, link.rate) {
				break
			}
			s.level = up
		}
		total += s.rate()
	}

	if !link.known {
		// A browser without feedback can't be measured, so it gets everything.
		if link.waited > 4*time.Second {
			for _, s := range streams {
				if s.pinned == levelAuto {
					s.level = s.nearest(levelHigh)
				}
			}
		}
		return 0
	}

	if a.probeKey != nil {
		return a.continueProbe(now, link, streams[a.probeKey])
	}
	if now.Before(a.settled) {
		return 0
	}
	if link.congested() {
		a.stepDown(now, link, streams, total)
		return 0
	}
	if now.Sub(a.lastUp) > trialTime {
		a.backoff = minBackoff
	}
	if now.Before(a.nextProbe) || link.strained() {
		return 0
	}
	// Screens matter more than faces; after that, the cheapest step first.
	var best *adaptStream
	bestCost := 0.0
	for key, s := range streams {
		up := s.next()
		if s.pinned != levelAuto || s.level == levelNone || up == levelNone || s.levels[up].rate == 0 ||
			a.trialKey == key && up >= a.trialLevel && now.Before(a.blockedUntil) {
			continue
		}
		cost := s.levels[up].rate - s.rate()
		if best == nil || s.screen && !best.screen || s.screen == best.screen && cost < bestCost {
			best, bestCost, a.probeKey = s, cost, key
		}
	}
	if best == nil {
		return 0
	}
	a.probeStart = now
	a.probeRate = min(max(bestCost*1.15+best.rate()*0.1, 200e3), maxProbeRate)
	return a.continueProbe(now, link, best)
}

func (a *adapter) continueProbe(now time.Time, link linkStatus, s *adaptStream) float64 {
	elapsed := now.Sub(a.probeStart)
	switch {
	case s == nil || s.pinned != levelAuto || s.next() == levelNone:
		a.probeKey = nil
		return 0
	case link.strained():
		a.probeKey = nil
		a.fail(now)
		a.settled = now.Add(settleTime)
		return 0
	case elapsed < probeLength:
		return a.probeRate * min(1, elapsed.Seconds()/probeRamp.Seconds()+0.1)
	case elapsed < probeLength+probeTail:
		return 0
	}
	s.level = s.next()
	if a.trialKey != a.probeKey || a.trialLevel != s.level {
		a.trialKey, a.trialLevel, a.blockedFor = a.probeKey, s.level, trialBackoff
	}
	a.probeKey = nil
	a.lastUp = now
	a.testing = true
	a.settled = now.Add(settleTime)
	a.nextProbe = a.settled
	return 0
}

// fail waits longer before each new attempt.
func (a *adapter) fail(now time.Time) {
	a.nextProbe = now.Add(a.backoff)
	a.backoff = min(a.backoff*2, maxBackoff)
	a.testing = false
	a.lastUp = now // Keeps the backoff from being reset while attempts still fail.
}

func (a *adapter) stepDown(now time.Time, link linkStatus, streams map[any]*adaptStream, total float64) {
	budget := link.rate * 0.85
	if link.stalled {
		budget = 0
	}
	lowered := false
	for {
		// Give up faces before the screen, and the most expensive one first.
		var worst *adaptStream
		for _, s := range streams {
			if s.pinned != levelAuto || s.level <= 0 || !s.levels[s.nearest(s.level-1)].live || s.nearest(s.level-1) >= s.level {
				continue
			}
			if worst == nil || worst.screen && !s.screen || worst.screen == s.screen && s.rate() > worst.rate() {
				worst = s
			}
		}
		if worst == nil || lowered && total <= budget {
			break
		}
		total -= worst.rate()
		worst.level, worst.hurry = worst.nearest(worst.level-1), true
		total += worst.rate()
		lowered = true
	}
	if lowered {
		if a.testing && now.Sub(a.lastUp) < trialTime {
			a.blockedUntil = now.Add(a.blockedFor)
			a.blockedFor = min(a.blockedFor*2, 10*time.Minute)
		}
		a.fail(now)
		a.settled = now.Add(settleTime)
	}
}
