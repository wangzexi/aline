package relay

import "net/netip"

// Server follows the client's choice of paths. It is not safe for concurrent use.
type Server struct {
	SendPeer func([]byte, netip.AddrPort)
	Deliver  func([]byte) // data from the client, to the local WireGuard

	codec  codec
	addrs  map[byte]netip.AddrPort // where each of the client's paths comes from
	active []byte                  // primary, secondary
	epoch  uint32
	mirror bool
}

func NewServer(key []byte) *Server {
	return &Server{
		SendPeer: func([]byte, netip.AddrPort) {}, Deliver: func([]byte) {},
		codec: codec{key}, addrs: map[byte]netip.AddrPort{}, mirror: true,
	}
}

// FromPeer handles one datagram from the network.
func (s *Server) FromPeer(d []byte, from netip.AddrPort) {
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
		s.SendPeer(s.codec.pack(header{kindEcho, h.path, h.a, h.b, h.epoch, h.seq}, nil), from)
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
	}
}
