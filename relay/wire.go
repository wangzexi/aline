// Package relay carries UDP datagrams (WireGuard) over the best two of many paths.
//
// The client probes every path all the time, picks two, and names them in the
// header of everything it sends, so the server follows. The first of the two is
// the primary. Small packets always go over both; large ones only over the
// primary while it is clean, and over both as soon as it loses packets.
// WireGuard drops the duplicate, so there is no dedup here.
package relay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"time"
)

const (
	magic      = "ALINE\x01"
	fieldsLen  = 12
	macLen     = 8
	headerLen  = len(magic) + fieldsLen + macLen
	smallMax   = 300  // packets up to this size are always sent twice
	mirrorFlag = 0x80 // on the primary's path id: send large packets twice too
	maxPaths   = 0x7f

	kindProbe = 'P' // client to server, answered with an echo
	kindEcho  = 'E'
	kindData  = 'D'
)

type header struct {
	kind, path, primary, secondary byte
	epoch                          uint32 // grows when the client changes its choice
	seq                            uint32 // matches an echo to its probe
}

type codec struct{ key []byte }

func (c codec) mac(fields, body []byte) []byte {
	h := hmac.New(sha256.New, c.key)
	h.Write(fields)
	h.Write(body[:min(len(body), 32)]) // WireGuard authenticates its own payload
	return h.Sum(nil)[:macLen]
}

func (c codec) pack(h header, body []byte) []byte {
	out := make([]byte, headerLen+len(body))
	copy(out, magic)
	f := out[len(magic) : len(magic)+fieldsLen]
	f[0], f[1], f[2], f[3] = h.kind, h.path, h.primary, h.secondary
	binary.BigEndian.PutUint32(f[4:], h.epoch)
	binary.BigEndian.PutUint32(f[8:], h.seq)
	copy(out[len(magic)+fieldsLen:], c.mac(f, body))
	copy(out[headerLen:], body)
	return out
}

func (c codec) unpack(d []byte) (header, []byte, bool) {
	if len(d) < headerLen || string(d[:len(magic)]) != magic {
		return header{}, nil, false
	}
	f, body := d[len(magic):len(magic)+fieldsLen], d[headerLen:]
	if !hmac.Equal(d[len(magic)+fieldsLen:headerLen], c.mac(f, body)) {
		return header{}, nil, false
	}
	return header{f[0], f[1], f[2], f[3], binary.BigEndian.Uint32(f[4:]), binary.BigEndian.Uint32(f[8:])}, body, true
}

// A probe carries the queueing delay the client sees on the way down, so the
// server can pace itself.
const unknownQueue = 0xffff

func probeBody(queue time.Duration, known bool) []byte {
	ms := uint16(unknownQueue)
	if known {
		ms = uint16(max(0, min(queue.Milliseconds(), unknownQueue-1)))
	}
	return binary.BigEndian.AppendUint16(nil, ms)
}

func parseProbe(body []byte) (queue time.Duration, known bool) {
	if len(body) < 2 || binary.BigEndian.Uint16(body) == unknownQueue {
		return 0, false
	}
	return time.Duration(binary.BigEndian.Uint16(body)) * time.Millisecond, true
}

// An echo carries the server's clock, so the client can tell the two directions
// of a round trip apart.
func echoBody(now time.Time) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(now.UnixNano()))
}

func parseEcho(body []byte) (server time.Time) {
	if len(body) >= 8 {
		server = time.Unix(0, int64(binary.BigEndian.Uint64(body)))
	}
	return server
}

// fanout picks which of the two chosen paths (primary first) get a packet.
func fanout[T comparable](pair [2]T, usable func(T) bool, mirror bool, size int) []T {
	both := pair[:]
	if pair[0] == pair[1] {
		both = pair[:1]
	}
	var to []T
	for _, p := range both {
		if usable(p) {
			to = append(to, p)
		}
	}
	if len(to) == 0 {
		to = both
	}
	if !mirror && size > smallMax {
		to = to[:1]
	}
	return to
}

// wireSize is roughly what a tunnel packet of n bytes costs on the network.
func wireSize(n int) int { return n + headerLen + 28 }
