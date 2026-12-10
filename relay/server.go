package relay

import (
	"net/netip"
	"time"
)

// Server follows the client's choice of paths. It is not safe for concurrent use.
type Server struct {
	SendPeer func([]byte, netip.AddrPort)
	Deliver  func([]byte)  // data from the client, to the local WireGuard
	OnLimit  func(float64) // new send limit for the tunnel interface, in bits/s

	codec codec
	addrs map[byte]netip.AddrPort // where each of the client's paths comes from
	rate  autoRate

	// the client's latest choice
	heard  bool
	epoch  uint32
	active [2]byte
	mirror bool

	queue   time.Duration // on the way to the client, as the client reports it
	queueAt time.Time
}

func NewServer(key []byte) *Server {
	return &Server{
		SendPeer: func([]byte, netip.AddrPort) {}, Deliver: func([]byte) {}, OnLimit: func(float64) {},
		codec: codec{key}, addrs: map[byte]netip.AddrPort{}, mirror: true,
	}
}

// FromPeer handles one datagram from the network.
func (s *Server) FromPeer(d []byte, from netip.AddrPort, now time.Time) {
	h, body, ok := s.codec.unpack(d)
	if !ok {
		return
	}
	s.addrs[h.path] = from
	// a restarted client may count from lower than before: accept big jumps back
	if !s.heard || h.epoch > s.epoch || s.epoch-h.epoch > 3600 {
		s.heard, s.epoch = true, h.epoch
		s.active = [2]byte{h.primary &^ mirrorFlag, h.secondary}
		s.mirror = h.primary&mirrorFlag != 0
	}
	switch h.kind {
	case kindProbe:
		if q, ok := parseProbe(body); ok {
			s.queue, s.queueAt = q, now
		}
		h.kind = kindEcho
		s.SendPeer(s.codec.pack(h, echoBody(now)), from)
	case kindData:
		s.Deliver(body)
	}
}

// FromLocal sends one datagram from the local WireGuard back to the client.
func (s *Server) FromLocal(d []byte) {
	if !s.heard {
		return
	}
	known := func(id byte) bool { _, ok := s.addrs[id]; return ok }
	for _, id := range fanout(s.active, known, s.mirror, len(d)) {
		if known(id) {
			s.SendPeer(s.codec.pack(header{kind: kindData, path: id, epoch: s.epoch}, d), s.addrs[id])
			s.rate.sent(wireSize(len(d)))
		}
	}
}

// Tick adjusts the send limit; call it every 100 ms or so.
func (s *Server) Tick(now time.Time) {
	if s.rate.step(now, s.queue, now.Sub(s.queueAt) < time.Second) {
		s.rate.apply(s.mirror, s.OnLimit)
	}
}
