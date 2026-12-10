package relay

import (
	"errors"
	"time"
)

// Client chooses the paths. It is not safe for concurrent use.
type Client struct {
	Deliver func([]byte)  // data from the server, to the local WireGuard
	OnLimit func(float64) // new send limit for the tunnel interface, in bits/s
	Logf    func(string, ...any)

	codec  codec
	paths  []*Path
	active [2]*Path // primary and secondary; the same twice if there is only one path
	mirror bool     // send large packets over both
	epoch  uint32
	seq    uint32
	rate   autoRate

	start, nextMode, nextRebalance time.Time
	lastSwap, lastTrouble          time.Time
	streak                         int // rebalance rounds in a row that found something better
	swaps                          []string
}

// NewClient needs at least one path and keeps at most 127.
func NewClient(key []byte, paths []*Path, now time.Time) (*Client, error) {
	if len(paths) == 0 {
		return nil, errors.New("no paths")
	}
	paths = paths[:min(len(paths), maxPaths)]
	for i, p := range paths {
		p.id = byte(i)
	}
	return &Client{
		Deliver: func([]byte) {}, OnLimit: func(float64) {}, Logf: func(string, ...any) {},
		codec: codec{key}, paths: paths, mirror: true,
		active: [2]*Path{paths[0], paths[min(1, len(paths)-1)]},
		epoch:  uint32(now.Unix()),
		start:  now, lastTrouble: now, nextRebalance: now.Add(12 * time.Second),
	}, nil
}

func (c *Client) header(kind byte, via *Path, seq uint32) header {
	primary := c.active[0].id
	if c.mirror {
		primary |= mirrorFlag
	}
	return header{kind, via.id, primary, c.active[1].id, c.epoch, seq}
}

// FromLocal sends one datagram from the local WireGuard to the server.
func (c *Client) FromLocal(d []byte, now time.Time) {
	flowing := func(p *Path) bool { return !p.stalled(now) }
	for _, p := range fanout(c.active, flowing, c.mirror, len(d)) {
		p.Send(c.codec.pack(c.header(kindData, p, 0), d))
		c.rate.sent(wireSize(len(d)))
	}
}

// FromPath handles one datagram received on path p.
func (c *Client) FromPath(p *Path, d []byte, now time.Time) {
	h, body, ok := c.codec.unpack(d)
	if !ok {
		return
	}
	switch h.kind {
	case kindEcho:
		p.echo(h.seq, parseEcho(body), now)
	case kindData:
		c.Deliver(body)
	}
}

// Tick drives probing, path choice and pacing; call it every 20 ms or so.
func (c *Client) Tick(now time.Time) {
	for _, p := range c.paths {
		p.expire(now)
	}
	if !now.Before(c.nextMode) {
		c.nextMode = now.Add(100 * time.Millisecond)
		c.chooseMode(now)
	}
	if q, ok := c.queue(upward, now); c.rate.step(now, q, ok) {
		c.rate.apply(c.mirror, c.OnLimit)
	}
	c.probe(now)
	c.replaceDead(now)
	if !now.Before(c.nextRebalance) {
		c.nextRebalance = now.Add(5 * time.Second)
		c.rebalance(now)
	}
}

// queue is the queueing delay in one direction. A full link delays every path
// alike, so taking the smaller of the two filters out a single bad path.
func (c *Client) queue(direction int, now time.Time) (best time.Duration, found bool) {
	for _, p := range c.active {
		if q, ok := p.delay[direction].queue(now); ok && (!found || q < best) {
			best, found = q, true
		}
	}
	return best, found
}

// probe sends a probe on every path that is due: often on the two in use (and on
// all of them at the start), now and then on the rest.
func (c *Client) probe(now time.Time) {
	body := probeBody(c.queue(downward, now))
	for _, p := range c.paths {
		if now.Before(p.nextProbe) || (p.Ready != nil && !p.Ready()) {
			continue
		}
		every := 2 * time.Second
		if c.isActive(p) || now.Sub(c.start) < 10*time.Second {
			every = 200 * time.Millisecond
		}
		p.nextProbe = now.Add(every)
		c.seq++
		p.pending = append(p.pending, probe{c.seq, now})
		p.Send(c.codec.pack(c.header(kindProbe, p, c.seq), body))
	}
}
