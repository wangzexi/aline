// Package relay carries UDP datagrams (WireGuard) over the best two of many paths.
//
// Small packets go over both paths, so losing one path or one packet costs them
// nothing. Large ones go over the better path only; if it turns bad, another takes
// its place. WireGuard drops the duplicate, so there is no dedup here.
//
// Paths in use are measured by the data itself: every packet has a number, and
// the receiver now and then says how far it got and how many arrived, riding on
// data going the other way when there is any. Only paths not in use are probed.
// The client picks the paths and tells the server which.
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

	maxPaths = 128
	smallMax = 600 // datagrams up to this size are sent twice
)

type header struct {
	typ, path byte
	seq       uint16
}

const (
	flagProbe   = 1 // answer at once
	flagReceipt = 2 // the receipt fields mean something

	noteFields = 17
	macLen     = 8
	noteLen    = noteFields + macLen
)

type note struct {
	flags byte

	// from the client: the two paths to use, primary first. The epoch grows each
	// time the choice changes.
	primary, secondary byte
	epoch              uint32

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
		f[0], f[1], f[2] = n.flags, n.primary, n.secondary
		binary.BigEndian.PutUint32(f[3:], n.epoch)
		binary.BigEndian.PutUint16(f[7:], n.ack)
		binary.BigEndian.PutUint16(f[9:], n.count)
		binary.BigEndian.PutUint16(f[11:], n.hold)
		binary.BigEndian.PutUint32(f[13:], n.at)
		copy(rest[noteFields:], c.mac(out[:headerLen], f))
		rest = rest[noteLen:]
	}
	copy(rest, data)
	return out
}

// unpack splits a packet. A note with a bad signature spoils the whole packet.
func (c codec) unpack(d []byte) (h header, n *note, data []byte, ok bool) {
	if len(d) < headerLen || d[0] > typeNote || d[1] >= maxPaths {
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
		flags: f[0], primary: f[1], secondary: f[2], epoch: binary.BigEndian.Uint32(f[3:]),
		receipt: receipt{
			ack: binary.BigEndian.Uint16(f[7:]), count: binary.BigEndian.Uint16(f[9:]),
			hold: binary.BigEndian.Uint16(f[11:]), at: binary.BigEndian.Uint32(f[13:]),
		},
	}
	return h, n, rest[noteLen:], true
}

// fanout picks which of the two chosen paths (primary first) get a datagram:
// both if it is small, else the first that is not stuck.
func fanout[T comparable](pair [2]T, stuck func(T) bool, size int) []T {
	switch {
	case pair[0] == pair[1]:
		return pair[:1]
	case size <= smallMax:
		return pair[:]
	case stuck(pair[0]) && !stuck(pair[1]):
		return pair[1:]
	}
	return pair[:1]
}

// wireSize is roughly what a datagram of n bytes costs on the network.
func wireSize(n int) int { return n + headerLen + 28 }
