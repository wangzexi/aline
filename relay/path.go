package relay

import (
	"slices"
	"time"
)

const (
	lateAfter     = 200 * time.Millisecond
	lostAfter     = 2 * time.Second
	keepSamples   = 2 * time.Minute
	troubleWindow = 20 * time.Second
	troubleCount  = 3 // this many bad probes within the window means trouble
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

// the two directions of a path
const (
	upward = iota
	downward
)

// Path is one way to reach the server: through a proxy node, or directly.
type Path struct {
	Name  string
	Entry string // paths sharing an entry address tend to fail together
	Send  func([]byte)
	Ready func() bool // nil = always; no probes until a path has connected

	id        byte
	pending   []probe  // unanswered, oldest first
	samples   []sample // the last two minutes
	lastEcho  time.Time
	nextProbe time.Time
	delay     [2]delayTrack // queueing delay in each direction
}

// expire gives up on old probes and forgets old samples.
func (p *Path) expire(now time.Time) {
	for len(p.pending) > 0 && now.Sub(p.pending[0].sent) >= lostAfter {
		p.samples = append(p.samples, sample{p.pending[0].sent, lost})
		p.pending = p.pending[1:]
	}
	for len(p.samples) > 0 && now.Sub(p.samples[0].sent) > keepSamples {
		p.samples = p.samples[1:]
	}
}

// echo records the reply to a probe; server is zero if the reply carried no time.
func (p *Path) echo(seq uint32, server, now time.Time) {
	i := slices.IndexFunc(p.pending, func(pr probe) bool { return pr.seq == seq })
	if i < 0 {
		return
	}
	sent := p.pending[i].sent
	p.pending = slices.Delete(p.pending, i, i+1)
	p.samples = append(p.samples, sample{sent, now.Sub(sent)})
	p.lastEcho = now
	if !server.IsZero() {
		p.delay[upward].add(server.Sub(sent), now)
		p.delay[downward].add(now.Sub(server), now)
	}
}

// stalled: a probe has waited so long that data would only queue up behind it.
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
	if n >= troubleCount {
		return "probes lost or late"
	}
	return ""
}

// health ranks how fit a path is to carry data: lower is better.
func (p *Path) health(now time.Time) int {
	switch {
	case p.stalled(now):
		return 2
	case p.trouble(now) != "":
		return 1
	}
	return 0
}

func (p *Path) dead(now time.Time, limit time.Duration) bool { return now.Sub(p.lastEcho) > limit }

// score is lower-is-better in ms: 80th percentile rtt plus 1000 x the share of
// bad probes. There is none until enough probes have been seen.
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
	base := lateAfter
	if len(good) > 0 {
		base = good[len(good)*8/10]
	}
	return float64(base.Milliseconds()) + 1000*(1-float64(len(good))/float64(len(p.samples))), true
}

func (p *Path) scoreOr(unknown float64) float64 {
	if s, ok := p.score(); ok {
		return s
	}
	return unknown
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
