package relay

import (
	"encoding/binary"
	"net/netip"
	"time"
)

// Server follows the client's choice of paths. It is not safe for concurrent use.
type Server struct {
	SendPeer func([]byte, netip.AddrPort)
	Deliver  func([]byte)  // data from the client, to the local WireGuard
	OnLimit  func(float64) // new send limit for the tunnel interface, in bits/s

	codec  codec
	addrs  map[byte]netip.AddrPort // where each of the client's paths comes from
	active []byte                  // primary, secondary
	epoch  uint32
	mirror bool
	limit  limiter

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
	// a restarted client may have a lower epoch than the one remembered: accept big jumps back
	if h.epoch > s.epoch || s.active == nil || s.epoch-h.epoch > 3600 {
		s.epoch, s.mirror = h.epoch, h.a&mirrorFlag != 0
		s.active = []byte{h.a &^ mirrorFlag, h.b}
	}
	switch h.kind {
	case kindProbe:
		if len(body) >= 2 {
			if ms := binary.BigEndian.Uint16(body); ms != unknownQueue {
				s.queue, s.queueAt = time.Duration(ms)*time.Millisecond, now
			}
		}
		s.SendPeer(s.codec.pack(header{kindEcho, h.path, h.a, h.b, h.epoch, h.seq}, echoBody(now)), from)
	case kindData:
		s.Deliver(body)
	}
}

// FromLocal sends one datagram from the local WireGuard back to the client.
func (s *Server) FromLocal(d []byte) {
	var targets []byte
	for i, id := range s.active {
		if _, ok := s.addrs[id]; ok && !(i == 1 && id == s.active[0]) {
			targets = append(targets, id)
		}
	}
	if !s.mirror && len(d) > SmallMax && len(targets) > 1 {
		targets = targets[:1]
	}
	for _, id := range targets {
		s.SendPeer(s.codec.pack(header{kindData, id, 0, 0, s.epoch, 0}, d), s.addrs[id])
		s.limit.sent(wireSize(len(d)))
	}
}

// Tick adjusts the send limit; call it every 100 ms or so.
func (s *Server) Tick(now time.Time) {
	if s.limit.step(now, s.queue, now.Sub(s.queueAt) < time.Second) {
		s.limit.apply(s.mirror, s.OnLimit)
	}
}
