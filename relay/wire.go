// Package relay carries UDP datagrams (WireGuard) over the best two of many paths.
//
// WireGuard's replay window drops the duplicate copy, so there is no dedup here.
// Every path is probed all the time; the client picks the pair and tells the server
// in each header.
//
// Packets up to SmallMax bytes always go over both paths. Larger ones use only the
// primary path while it is clean, and both as soon as it shows loss or lateness.
package relay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"time"
)

// Magic starts every relay packet.
const Magic = "ALINE\x01"

const (
	SmallMax   = 300  // packets up to this size are always duplicated
	mirrorFlag = 0x80 // on the primary path id: duplicate large packets too
	maxPaths   = 0x7f

	kindProbe = 'P'
	kindEcho  = 'E'
	kindData  = 'D'

	fieldsLen = 12
	macLen    = 8
	headerLen = len(Magic) + fieldsLen + macLen
)

// A probe carries the queueing delay the client sees on the way down, so the server
// can pace itself; an echo carries the server's clock, so the client can tell the
// two directions apart.
const unknownQueue = 0xffff

func probeBody(queue time.Duration, known bool) []byte {
	ms := uint16(unknownQueue)
	if known {
		ms = uint16(max(0, min(queue.Milliseconds(), unknownQueue-1)))
	}
	return binary.BigEndian.AppendUint16(nil, ms)
}

func echoBody(now time.Time) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(now.UnixNano()))
}

// wireSize is roughly what a tunnel packet of n bytes costs on the network.
func wireSize(n int) int { return n + headerLen + 28 }

type header struct {
	kind, path, a, b byte
	epoch, seq       uint32
}

type codec struct{ key []byte }

func (c codec) mac(fields, body []byte) []byte {
	h := hmac.New(sha256.New, c.key)
	h.Write(fields)
	h.Write(body[:min(len(body), 32)])
	return h.Sum(nil)[:macLen]
}

func (c codec) pack(hd header, body []byte) []byte {
	out := make([]byte, headerLen+len(body))
	copy(out, Magic)
	f := out[len(Magic) : len(Magic)+fieldsLen]
	f[0], f[1], f[2], f[3] = hd.kind, hd.path, hd.a, hd.b
	binary.BigEndian.PutUint32(f[4:], hd.epoch)
	binary.BigEndian.PutUint32(f[8:], hd.seq)
	copy(out[len(Magic)+fieldsLen:], c.mac(f, body))
	copy(out[headerLen:], body)
	return out
}

func (c codec) unpack(d []byte) (header, []byte, bool) {
	if len(d) < headerLen || string(d[:len(Magic)]) != Magic {
		return header{}, nil, false
	}
	f := d[len(Magic) : len(Magic)+fieldsLen]
	body := d[headerLen:]
	if !hmac.Equal(d[len(Magic)+fieldsLen:headerLen], c.mac(f, body)) {
		return header{}, nil, false
	}
	return header{f[0], f[1], f[2], f[3], binary.BigEndian.Uint32(f[4:]), binary.BigEndian.Uint32(f[8:])}, body, true
}
