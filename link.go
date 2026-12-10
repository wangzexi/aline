package main

import (
	"context"
	"net"
	"sync/atomic"
	"time"
)

type dialFunc func(context.Context) (net.Conn, error)

// link keeps the connection behind one path open.
type link struct {
	dial      dialFunc
	out       chan []byte
	connected atomic.Bool // has been, at least once
}

func newLink(dial dialFunc) *link { return &link{dial: dial, out: make(chan []byte, 256)} }

// send never blocks: a stuck path must not hold up the others.
func (l *link) send(d []byte) {
	select {
	case l.out <- d:
	default:
	}
}

// run dials, and redials whenever the connection breaks, until ctx ends.
func (l *link) run(ctx context.Context, receive func([]byte)) {
	for ctx.Err() == nil {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, err := l.dial(dctx)
		cancel()
		wait := time.Second
		if err != nil {
			wait = 5 * time.Second
		} else {
			l.pump(ctx, conn, receive)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// pump moves packets over conn until it breaks, or stops answering.
func (l *link) pump(ctx context.Context, conn net.Conn, receive func([]byte)) {
	defer conn.Close()
	for len(l.out) > 0 { // anything queued while dialing is stale
		<-l.out
	}
	heard := make(chan struct{}, 1)
	broken := make(chan struct{})
	go func() {
		defer close(broken)
		buf := make([]byte, 65535)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			select {
			case heard <- struct{}{}:
			default:
			}
			receive(buf[:n])
		}
	}()
	l.connected.Store(true)
	// an unused connection may be quiet for minutes; one that was sent something
	// and says nothing back for this long is broken
	const patience = 20 * time.Second
	var silence <-chan time.Time // runs while an answer is owed
	for {
		select {
		case <-ctx.Done():
			return
		case <-broken:
			return
		case <-silence:
			return
		case <-heard:
			silence = nil
		case d := <-l.out:
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := conn.Write(d); err != nil {
				return
			}
			if silence == nil {
				silence = time.After(patience)
			}
		}
	}
}
