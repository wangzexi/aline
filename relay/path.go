package relay

import (
	"slices"
	"time"
)

// Path is one way to reach the server: through a proxy node, or directly.
type Path struct {
	Name  string
	Entry string // paths sharing an entry address tend to fail together
	Send  func([]byte)
	Ready func() bool // nil = always; nothing is probed until a path has connected
	Close func()      // nil = nothing to do; called when the path is dropped

	id        byte
	born      time.Time
	retired   bool // taken away; goes as soon as it is not needed
	meter     meter
	noted     time.Time // when we last sent it a note
	nextProbe time.Time
}

func (p *Path) close() {
	if p.Close != nil {
		p.Close()
	}
}

const (
	troubleWindow = 20 * time.Second
	troubleLosses = 3    // this many losses within the window,
	troubleShare  = 0.02 // and at least this share, means trouble
)

// health ranks how fit a path is to carry data right now: lower is better.
func (p *Path) health(now time.Time) int {
	if p.meter.stalled(now) {
		return 2
	}
	sent, bad := 0, 0
	for _, s := range p.meter.samples {
		if now.Sub(s.at) < troubleWindow {
			sent += s.sent
			bad += s.lost
			if s.rtt > lateAfter {
				bad++
			}
		}
	}
	if bad >= troubleLosses && float64(bad) >= troubleShare*float64(sent) {
		return 1
	}
	return 0
}

// quality is the typical round trip and the share of packets lost or late.
func (p *Path) quality() (rtts []time.Duration, bad float64) {
	sent, lost := 0, 0
	for _, s := range p.meter.samples {
		sent += s.sent
		lost += s.lost
		if s.rtt > lateAfter {
			lost++
		}
		if s.rtt != noReply {
			rtts = append(rtts, s.rtt)
		}
	}
	slices.Sort(rtts)
	if sent == 0 {
		return rtts, 1
	}
	return rtts, min(1, float64(lost)/float64(sent))
}

// score is lower-is-better in ms: 80th percentile round trip plus 1000 x the
// share lost or late. An unmeasured path scores very badly.
func (p *Path) score() float64 {
	if len(p.meter.samples) == 0 {
		return 1e4
	}
	rtts, bad := p.quality()
	base := lateAfter
	if len(rtts) > 0 {
		base = rtts[len(rtts)*8/10]
	}
	return float64(base.Milliseconds()) + 1000*bad
}
