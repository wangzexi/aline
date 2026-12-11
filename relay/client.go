package relay

import (
	"errors"
	"math/rand/v2"
	"slices"
	"time"
)

// Client chooses the paths. It is not safe for concurrent use.
type Client struct {
	Deliver func([]byte)  // data from the server, to the local WireGuard
	OnLimit func(float64) // new send limit for the tunnel interface, in bits/s
	Logf    func(string, ...any)

	codec    codec
	paths    []*Path
	nextID   byte
	lead     *Path    // carries everything
	use      [3]*Path // the lead and the two that share the second copy
	spread   spread
	epoch    uint32
	announce bool // the choice changed and the server has not been told
	rate     autoRate

	nextRound, nextSearch time.Time
	switched, evicted     time.Time // when the lead last changed, and the last path made way
	rng                   *rand.Rand
	bag                   []*Path // those still to be drawn this time round
	swaps                 []string
}

// NewClient needs at least one path and keeps at most 256.
func NewClient(key []byte, paths []*Path, now time.Time) (*Client, error) {
	if len(paths) == 0 {
		return nil, errors.New("no paths")
	}
	c := &Client{
		Deliver: func([]byte) {}, OnLimit: func(float64) {}, Logf: func(string, ...any) {},
		codec: codec{key},
		epoch: uint32(now.Unix()), announce: true,
		rng: rand.New(rand.NewPCG(uint64(now.UnixNano()), 0)),
	}
	for _, p := range paths {
		c.add(p)
	}
	c.lead = c.paths[0]
	c.use = [3]*Path{c.lead, c.lead, c.lead}
	// the first two straight away; the rest of the pool is drawn
	for _, p := range c.paths[:min(2, len(c.paths))] {
		c.open(p, now)
	}
	return c, nil
}

func (c *Client) newNote() *note {
	return &note{paths: [3]byte{c.use[0].id, c.use[1].id, c.use[2].id}, epoch: c.epoch}
}

// repeatNote is how often data carries a note even with no receipt due: it
// repeats the choice and keeps the server's idea of our address current.
const repeatNote = 5 * time.Second

// FromLocal sends one datagram from the local WireGuard to the server.
func (c *Client) FromLocal(d []byte, now time.Time) {
	stuck := func(p *Path) bool { return p.meter.stalled(now) }
	for _, p := range pick(&c.spread, c.use, stuck, len(d)) {
		var n *note
		if p.meter.due(now) || now.Sub(p.noted) >= repeatNote {
			n = c.newNote()
			p.meter.report(n, now)
			p.noted = now
		}
		p.Send(c.codec.pack(p.id, p.meter.send(now), n, d))
		c.rate.sent(wireSize(len(d)))
	}
}

// sendNote sends a note by itself; a probe asks for an answer.
func (c *Client) sendNote(p *Path, probe bool, now time.Time) {
	n := c.newNote()
	p.meter.report(n, now)
	p.noted = now
	var seq uint16
	if probe {
		n.flags |= flagProbe
		seq = p.meter.send(now)
	}
	p.Send(c.codec.pack(p.id, seq, n, nil))
}

// FromPath handles one datagram received on path p.
func (c *Client) FromPath(p *Path, d []byte, now time.Time) {
	h, n, data, ok := c.codec.unpack(d)
	if !ok {
		return
	}
	if p.connected {
		if n != nil {
			p.meter.down = float64(n.paths[0]) / 255
		}
		p.meter.take(h, n, now)
	}
	if h.typ != typeNote {
		c.Deliver(data)
	}
}

// Tick drives receipts, probing, path choice and pacing; call it every 20 ms or so.
func (c *Client) Tick(now time.Time) {
	for _, p := range c.paths {
		if p != c.lead {
			p.meter.giveUp(now)
		}
	}
	c.choose(now)
	c.retire(now)
	c.manage(now)
	if use := c.share(); use != c.use {
		c.use = use
		c.changed(now)
	}
	c.probe(now)
	if c.announce {
		c.announce = false
		for i, p := range c.use {
			if !slices.Contains(c.use[:i], p) {
				c.sendNote(p, false, now)
			}
		}
	}
	// receipts that found no data to ride on
	for _, p := range c.paths {
		if p.meter.due(now.Add(-rideWait)) {
			c.sendNote(p, false, now)
		}
	}
	if q, ok := c.queue(now); c.rate.step(now, q, ok) {
		c.rate.apply(c.OnLimit)
	}
}

// changed marks a new choice, so the server takes it over older ones.
func (c *Client) changed(now time.Time) {
	c.epoch = max(c.epoch+1, uint32(now.Unix()))
	c.announce = true
}

// queue is the queueing delay on the way to the server. A full link delays every
// path alike, so taking the smallest filters out a single bad path. One just
// connected has yet to see the link empty and would call a full one short.
func (c *Client) queue(now time.Time) (best time.Duration, found bool) {
	for _, p := range c.pool() {
		if p != c.lead && now.Sub(p.since) < fresh {
			continue
		}
		if q, ok := p.meter.delay.queue(now); ok && (!found || q < best) {
			best, found = q, true
		}
	}
	return best, found
}
