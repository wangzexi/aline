package relay

import (
	"slices"
	"time"
)

const (
	troubleWindow = 20 * time.Second // probes that decide whether the primary is clean
	badProbes     = 3                // lost or late within the window turns mirroring on
	lateAfter     = 200 * time.Millisecond
	lostAfter     = 2 * time.Second
	keepSamples   = 120 * time.Second
	lost          = time.Duration(-1)
)

type probe struct {
	seq  uint32
	sent time.Time
}

type sample struct {
	sent time.Time
	rtt  time.Duration // lost if no echo came back
}

func (s sample) bad() bool { return s.rtt == lost || s.rtt > lateAfter }

// Path is one way to reach the server: through a proxy node, or directly.
type Path struct {
	Name  string
	Entry string // paths sharing an entry address tend to fail together
	Send  func([]byte)
	Ready func() bool // nil = always; no probes until a path has connected once

	id        byte
	pending   []probe // oldest first
	samples   []sample
	lastEcho  time.Time
	nextProbe time.Time
	up, down  delayTrack // queueing delay towards the server and back
}

func (p *Path) expire(now time.Time) {
	for len(p.pending) > 0 && now.Sub(p.pending[0].sent) >= lostAfter {
		p.samples = append(p.samples, sample{p.pending[0].sent, lost})
		p.pending = p.pending[1:]
	}
	for len(p.samples) > 0 && now.Sub(p.samples[0].sent) > keepSamples {
		p.samples = p.samples[1:]
	}
}

// echo records the reply to a probe; serverTime is zero if the reply carried none.
func (p *Path) echo(seq uint32, serverTime, now time.Time) {
	for i, pr := range p.pending {
		if pr.seq == seq {
			p.samples = append(p.samples, sample{pr.sent, now.Sub(pr.sent)})
			p.pending = slices.Delete(p.pending, i, i+1)
			p.lastEcho = now
			if !serverTime.IsZero() {
				p.up.add(serverTime.Sub(pr.sent), now)
				p.down.add(now.Sub(serverTime), now)
			}
			return
		}
	}
}

// stalled: the oldest unanswered probe is old enough that data would only queue up.
func (p *Path) stalled(now time.Time) bool {
	return len(p.pending) > 0 && now.Sub(p.pending[0].sent) > time.Second
}

// trouble says why large packets should not rely on this path alone, or "".
func (p *Path) trouble(now time.Time) string {
	if len(p.pending) >= 2 && now.Sub(p.pending[1].sent) > 500*time.Millisecond {
		return "two probes unanswered for 0.5s"
	}
	n := 0
	for _, s := range p.samples {
		if now.Sub(s.sent) < troubleWindow && s.bad() {
			n++
		}
	}
	if n >= badProbes {
		return "probes lost or late"
	}
	return ""
}

func (p *Path) dead(now time.Time, limit time.Duration) bool { return now.Sub(p.lastEcho) > limit }

// score is lower-is-better in ms: 80th percentile rtt plus 1000 x share of bad probes.
func (p *Path) score() (float64, bool) {
	if len(p.samples) < 15 {
		return 0, false
	}
	var good []time.Duration
	for _, s := range p.samples {
		if !s.bad() {
			good = append(good, s.rtt)
		}
	}
	slices.Sort(good)
	base := 200.0
	if len(good) > 0 {
		base = ms(good[len(good)*8/10])
	}
	return base + 1000*(1-float64(len(good))/float64(len(p.samples))), true
}

func (p *Path) scoreOr(d float64) float64 {
	if s, ok := p.score(); ok {
		return s
	}
	return d
}

func (p *Path) badSeconds() map[int64]bool {
	m := map[int64]bool{}
	for _, s := range p.samples {
		if s.bad() {
			m[s.sent.Unix()] = true
		}
	}
	return m
}

// together is the penalty for two paths going bad in the same second.
func together(x, y *Path) float64 {
	a, n := x.badSeconds(), 0
	for sec := range y.badSeconds() {
		if a[sec] {
			n++
		}
	}
	return 1000 * float64(n) / keepSamples.Seconds()
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
