// Package relay carries UDP datagrams (WireGuard) over the best of many paths.
//
// Three are connected. The first carries everything; a second copy of what is
// small, and of a few large ones, goes to the other two in turn. So losing one
// path or one packet costs the small ones nothing. WireGuard drops the duplicate,
// so there is no dedup here.
//
// The data itself measures the paths: every packet has a number, and the receiver
// now and then says how far it got and how many arrived, riding on data going the
// other way when there is any. The client picks the paths and tells the server
// which.
package relay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
)

// Every packet starts with four bytes: type, path, and the packet's number.
//
//	typeData      header, data
//	typeDataNote  header, note, data
//	typeNote      header, note
//
// Data is not signed: it is WireGuard, which rejects forgeries itself. A note
// steers the tunnel, so it is.
const (
	headerLen = 4

	typeData     = 0
	typeDataNote = 1
	typeNote     = 2

	maxPaths = 256
	smallMax = 600 // datagrams up to this size are sent twice
	sampled  = 20  // and one in this many of the larger ones
)

type header struct {
	typ, path byte
	seq       uint16
}

const (
	flagProbe   = 1 // answer at once
	flagReceipt = 2 // the receipt fields mean something

	noteFields = 18
	macLen     = 8
	noteLen    = noteFields + macLen
)

type note struct {
	flags byte

	// From the client: the lead, then the two paths that take the second copy in
	// turn (one of them twice if there is only one, the lead if there is none).
	// The epoch grows each time that changes.
	// From the server: the first byte is the share of its packets on this path
	// that get lost, out of 255.
	paths [3]byte
	epoch uint32

	receipt
}

// probe reports whether the note asks for an answer; n may be nil.
func (n *note) probe() bool { return n != nil && n.flags&flagProbe != 0 }

// receipt tells the sender what has arrived on this path.
type receipt struct {
	ack   uint16 // number of the newest packet
	count uint16 // packets received so far, wrapping
	hold  uint16 // ms the newest one waited before this receipt left
	at    uint32 // receiver's clock when it arrived, in ms, wrapping
}

type codec struct{ key []byte }

func (c codec) mac(head, fields []byte) []byte {
	h := hmac.New(sha256.New, c.key)
	h.Write(head)
	h.Write(fields)
	return h.Sum(nil)[:macLen]
}

// pack builds a packet; n and data may each be nil.
func (c codec) pack(path byte, seq uint16, n *note, data []byte) []byte {
	typ, size := byte(typeData), headerLen+len(data)
	if n != nil {
		typ, size = typeDataNote, size+noteLen
		if data == nil {
			typ = typeNote
		}
	}
	out := make([]byte, size)
	out[0], out[1] = typ, path
	binary.BigEndian.PutUint16(out[2:], seq)
	rest := out[headerLen:]
	if n != nil {
		f := rest[:noteFields]
		f[0] = n.flags
		copy(f[1:4], n.paths[:])
		binary.BigEndian.PutUint32(f[4:], n.epoch)
		binary.BigEndian.PutUint16(f[8:], n.ack)
		binary.BigEndian.PutUint16(f[10:], n.count)
		binary.BigEndian.PutUint16(f[12:], n.hold)
		binary.BigEndian.PutUint32(f[14:], n.at)
		copy(rest[noteFields:], c.mac(out[:headerLen], f))
		rest = rest[noteLen:]
	}
	copy(rest, data)
	return out
}

// unpack splits a packet. A note with a bad signature spoils the whole packet.
func (c codec) unpack(d []byte) (h header, n *note, data []byte, ok bool) {
	if len(d) < headerLen || d[0] > typeNote {
		return h, nil, nil, false
	}
	h = header{d[0], d[1], binary.BigEndian.Uint16(d[2:])}
	rest := d[headerLen:]
	if h.typ == typeData {
		return h, nil, rest, true
	}
	if len(rest) < noteLen {
		return h, nil, nil, false
	}
	f := rest[:noteFields]
	if !hmac.Equal(rest[noteFields:noteLen], c.mac(d[:headerLen], f)) {
		return h, nil, nil, false
	}
	n = &note{
		flags: f[0], paths: [3]byte(f[1:4]), epoch: binary.BigEndian.Uint32(f[4:]),
		receipt: receipt{
			ack: binary.BigEndian.Uint16(f[8:]), count: binary.BigEndian.Uint16(f[10:]),
			hold: binary.BigEndian.Uint16(f[12:]), at: binary.BigEndian.Uint32(f[14:]),
		},
	}
	return h, n, rest[noteLen:], true
}

// spread decides which paths get each datagram.
type spread struct{ small, large uint }

// pick chooses from the first path and the two others. A small datagram goes to
// the first and to one of the others, taking turns; so does one large one in
// every sampled, to measure them when there is nothing small. The rest of the
// large ones go to the first only, or past it if it is stuck.
func pick[T comparable](s *spread, paths [3]T, stuck func(T) bool, size int) []T {
	first, others := paths[0], paths[1:]
	var turn uint
	if size <= smallMax {
		s.small++
		turn = s.small
	} else {
		if stuck(first) {
			for _, p := range others {
				if p != first && !stuck(p) {
					return []T{p}
				}
			}
		}
		if s.large++; s.large%sampled != 0 {
			return []T{first}
		}
		turn = s.large / sampled
	}
	for i := range uint(2) {
		if p := others[(turn+i)%2]; p != first {
			return []T{first, p}
		}
	}
	return []T{first}
}

// wireSize is roughly what a datagram of n bytes costs on the network.
func wireSize(n int) int { return n + headerLen + 28 }
