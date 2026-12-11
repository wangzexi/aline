package relay

import (
	"net/netip"
	"slices"
	"time"
)

// Server follows the client's choice of paths. It is not safe for concurrent use.
type Server struct {
	SendPeer func([]byte, netip.AddrPort)
	Deliver  func([]byte)  // data from the client, to the local WireGuard
	OnLimit  func(float64) // new send limit for the tunnel interface, in bits/s

	codec codec
	paths [maxPaths]*serverPath // by the client's path number; nil until heard from
	rate  autoRate

	// the client's latest choice
	heard  bool
	epoch  uint32
	use    [3]byte
	since  [maxPaths]time.Time // since when each has been one of those
	spread spread
}

type serverPath struct {
	addr  netip.AddrPort
	meter meter
}

func NewServer(key []byte) *Server {
	return &Server{
		SendPeer: func([]byte, netip.AddrPort) {}, Deliver: func([]byte) {}, OnLimit: func(float64) {},
		codec: codec{key},
	}
}

// FromPeer handles one datagram from the network.
func (s *Server) FromPeer(d []byte, from netip.AddrPort, now time.Time) {
	h, n, data, ok := s.codec.unpack(d)
	if !ok {
		return
	}
	p := s.paths[h.path]
	// only a signed note says where a path is
	if n != nil {
		if p == nil {
			p = &serverPath{}
			s.paths[h.path] = p
		}
		p.addr = from
		// a restarted client may count from lower than before: accept big jumps back
		if !s.heard || n.epoch > s.epoch || s.epoch-n.epoch > 3600 {
			for _, id := range n.paths {
				if !s.heard || !slices.Contains(s.use[:], id) {
					s.since[id] = now
				}
			}
			s.heard, s.epoch, s.use = true, n.epoch, n.paths
		}
	}
	if p != nil {
		p.meter.take(h, n, now)
		if n.probe() {
			s.sendNote(h.path, now)
		}
	}
	if h.typ != typeNote {
		s.Deliver(data)
	}
}

// note starts a note to the client, which carries how much of what we send on
// this path gets lost: only we can tell.
func (p *serverPath) note() *note {
	return &note{paths: [3]byte{byte(p.meter.loss*255 + 0.5)}}
}

// sendNote sends a receipt by itself.
func (s *Server) sendNote(id byte, now time.Time) {
	p := s.paths[id]
	n := p.note()
	p.meter.report(n, now)
	s.SendPeer(s.codec.pack(id, 0, n, nil), p.addr)
}

// FromLocal sends one datagram from the local WireGuard back to the client.
func (s *Server) FromLocal(d []byte, now time.Time) {
	if !s.heard {
		return
	}
	stuck := func(id byte) bool { return s.paths[id] == nil || s.paths[id].meter.stalled(now) }
	for _, id := range pick(&s.spread, s.use, stuck, len(d)) {
		p := s.paths[id]
		if p == nil {
			continue
		}
		var n *note
		if p.meter.due(now) {
			n = p.note()
			p.meter.report(n, now)
		}
		s.SendPeer(s.codec.pack(id, p.meter.send(now), n, d), p.addr)
		s.rate.sent(wireSize(len(d)))
	}
}

// Tick sends receipts and adjusts the send limit; call it every 100 ms or so.
func (s *Server) Tick(now time.Time) {
	for id, p := range s.paths {
		if p != nil && p.meter.due(now.Add(-rideWait)) {
			s.sendNote(byte(id), now)
		}
	}
	var queue time.Duration
	known := false
	if s.heard {
		// one just connected has yet to see the link empty and would call a
		// full one short
		for i, id := range s.use {
			if p := s.paths[id]; p != nil && (i == 0 || now.Sub(s.since[id]) >= time.Minute) {
				if q, ok := p.meter.delay.queue(now); ok && (!known || q < queue) {
					queue, known = q, true
				}
			}
		}
	}
	if s.rate.step(now, queue, known) {
		s.rate.apply(s.OnLimit)
	}
}
