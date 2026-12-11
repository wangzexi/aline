package relay

import "time"

// Path is one way to reach the server: through a proxy node, or directly.
type Path struct {
	Name  string
	Send  func([]byte) // only called while the path is open
	Open  func()       // nil = nothing to do; connect
	Close func()       // nil = nothing to do; disconnect
	Ready func() bool  // nil = always; nothing is probed until it has connected
	Drop  func()       // nil = nothing to do; the path is gone for good

	id        byte
	connected bool
	since     time.Time // when it was connected, or disconnected
	retired   bool      // taken away; goes as soon as it is not needed
	meter     meter
	noted     time.Time // when we last sent it a note
	nextProbe time.Time
}

// answered reports whether it has replied since it was connected.
func (p *Path) answered() bool { return !p.meter.heard.IsZero() }

// answering reports whether it has replied and not gone silent since.
func (p *Path) answering() bool { return p.answered() && p.meter.silences == 0 }

// ranked reports whether it has been measured enough for its score to count.
func (p *Path) ranked() bool { return p.meter.n >= settled }

// score is lower-is-better, in ms.
func (p *Path) score() float64 { return p.meter.score }
