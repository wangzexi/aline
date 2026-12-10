package relay

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"
	"time"
)

const mirrorHold = 60 * time.Second // primary must stay clean this long before mirroring stops

// Client chooses the paths. It is not safe for concurrent use.
type Client struct {
	Deliver func([]byte)  // data from the server, to the local WireGuard
	OnLimit func(float64) // new send limit for the tunnel interface, in bits/s
	Logf    func(string, ...any)

	codec   codec
	paths   []*Path
	active  [2]*Path
	primary *Path
	mirror  bool
	epoch   uint32
	seq     uint32
	limit   limiter

	start, nextMode, nextEval, lastSwap, lastTrouble time.Time

	streak      int
	swaps       []string
	upPackets   uint64
	upCopies    uint64
	downPackets uint64
}

// NewClient needs at least one path and keeps at most 127.
func NewClient(key []byte, paths []*Path, now time.Time) (*Client, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("no paths")
	}
	paths = paths[:min(len(paths), maxPaths)]
	for i, p := range paths {
		p.id = byte(i)
	}
	c := &Client{
		Deliver: func([]byte) {}, OnLimit: func(float64) {}, Logf: func(string, ...any) {},
		codec: codec{key}, paths: paths, mirror: true,
		epoch: uint32(now.Unix()), start: now, nextEval: now.Add(12 * time.Second), lastTrouble: now,
	}
	c.active = [2]*Path{paths[0], paths[min(1, len(paths)-1)]}
	c.primary = c.active[0]
	return c, nil
}

// Mirroring reports whether large packets are currently sent twice.
func (c *Client) Mirroring() bool { return c.mirror }

func (c *Client) secondary() *Path {
	if c.active[0] != c.primary {
		return c.active[0]
	}
	return c.active[1]
}

func (c *Client) ids() (byte, byte) {
	a := c.primary.id
	if c.mirror {
		a |= mirrorFlag
	}
	return a, c.secondary().id
}

func (c *Client) bump(now time.Time) { c.epoch = max(c.epoch+1, uint32(now.Unix())) }

func (c *Client) isActive(p *Path) bool { return p == c.active[0] || p == c.active[1] }

// FromLocal sends one datagram from the local WireGuard to the server.
func (c *Client) FromLocal(d []byte, now time.Time) {
	both := []*Path{c.primary}
	if s := c.secondary(); s != c.primary {
		both = append(both, s)
	}
	var targets []*Path
	for _, p := range both {
		if !p.stalled(now) {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		targets = both
	}
	if !c.mirror && len(d) > SmallMax {
		targets = targets[:1]
	}
	a, b := c.ids()
	for _, p := range targets {
		p.Send(c.codec.pack(header{kindData, p.id, a, b, c.epoch, 0}, d))
		c.limit.sent(wireSize(len(d)))
	}
	c.upPackets++
	c.upCopies += uint64(len(targets))
}

// FromPath handles one datagram received on path p.
func (c *Client) FromPath(p *Path, d []byte, now time.Time) {
	h, body, ok := c.codec.unpack(d)
	if !ok {
		return
	}
	switch h.kind {
	case kindEcho:
		var server time.Time
		if len(body) >= 8 {
			server = time.Unix(0, int64(binary.BigEndian.Uint64(body)))
		}
		p.echo(h.seq, server, now)
	case kindData:
		c.downPackets++
		c.Deliver(body)
	}
}

// Tick drives probing and path choice; call it every 20 ms or so.
func (c *Client) Tick(now time.Time) {
	for _, p := range c.paths {
		p.expire(now)
	}
	if !now.Before(c.nextMode) || !c.isActive(c.primary) {
		c.nextMode = now.Add(100 * time.Millisecond)
		c.chooseMode(now)
	}
	if q, ok := c.queue(now, func(p *Path) *delayTrack { return &p.up }); c.limit.step(now, q, ok) {
		c.limit.apply(c.mirror, c.OnLimit)
	}
	c.probe(now)
	c.replaceDead(now)
	if !now.Before(c.nextEval) {
		c.nextEval = now.Add(5 * time.Second)
		c.rebalance(now)
	}
}

// queue is the queueing delay in one direction. Our own uplink delays every path
// alike, so the smaller of the two active paths filters out a single bad path.
func (c *Client) queue(now time.Time, dir func(*Path) *delayTrack) (time.Duration, bool) {
	var best time.Duration
	found := false
	for _, p := range c.active {
		if q, ok := dir(p).queue(now); ok && (!found || q < best) {
			best, found = q, true
		}
	}
	return best, found
}

func (c *Client) probe(now time.Time) {
	a, b := c.ids()
	down := probeBody(c.queue(now, func(p *Path) *delayTrack { return &p.down }))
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
		p.Send(c.codec.pack(header{kindProbe, p.id, a, b, c.epoch, c.seq}, down))
	}
}

// better orders paths: not stalled first, then clean, then by score.
func better(x, y *Path, now time.Time) int {
	flag := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	return cmp.Or(
		cmp.Compare(flag(x.stalled(now)), flag(y.stalled(now))),
		cmp.Compare(flag(x.trouble(now) != ""), flag(y.trouble(now) != "")),
		cmp.Compare(x.scoreOr(1e4), y.scoreOr(1e4)),
	)
}

func (c *Client) chooseMode(now time.Time) {
	// look at the path that has been carrying the data before moving away from it
	carrier, why := c.primary, c.primary.trouble(now)

	best := c.active[0]
	if better(c.active[1], best, now) < 0 {
		best = c.active[1]
	}
	// keep the current primary unless the other is clearly better, to avoid reordering
	p := c.primary
	clearly := !c.isActive(p) ||
		(best.stalled(now) != p.stalled(now) && p.stalled(now)) ||
		(!best.stalled(now) && best.trouble(now) == "" && p.trouble(now) != "") ||
		p.scoreOr(1e4)-best.scoreOr(1e4) > 15
	if clearly && best != p {
		c.primary = best
		c.bump(now)
	}

	if why == "" {
		carrier, why = c.primary, c.primary.trouble(now)
	}
	if why != "" {
		c.lastTrouble = now
	}
	want := why != "" || (c.mirror && now.Sub(c.lastTrouble) < mirrorHold)
	if want == c.mirror {
		return
	}
	c.mirror = want
	c.bump(now)
	c.limit.apply(want, c.OnLimit)
	if want {
		c.Logf("mirror on (%s: %s)", carrier.Name, why)
	} else {
		c.Logf("mirror off (%s: clean for %s)", carrier.Name, mirrorHold)
	}
}

func (c *Client) swap(old, new *Path, why string, now time.Time) {
	i := 0
	if c.active[1] == old {
		i = 1
	}
	c.active[i] = new
	if c.primary == old {
		c.primary = new
	}
	c.bump(now)
	c.lastSwap, c.streak = now, 0
	line := fmt.Sprintf("%s swap %s -> %s (%s)", now.Format("01-02 15:04:05"), old.Name, new.Name, why)
	c.swaps = append(c.swaps, line)
	c.swaps = c.swaps[max(0, len(c.swaps)-20):]
	c.Logf("swap %s -> %s (%s)", old.Name, new.Name, why)
}

// apart drops candidates behind the same entry as other, while there is a choice.
func apart(cands []*Path, other *Path) []*Path {
	var out []*Path
	for _, p := range cands {
		if p.Entry != other.Entry {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return cands
	}
	return out
}

func (c *Client) otherThan(p *Path) *Path {
	if c.active[0] != p {
		return c.active[0]
	}
	return c.active[1]
}

// replaceDead swaps out an active path that stopped answering.
func (c *Client) replaceDead(now time.Time) {
	if now.Sub(c.start) <= 12*time.Second {
		return
	}
	// if nothing at all has answered lately the problem is our own uplink
	alive := slices.ContainsFunc(c.paths, func(p *Path) bool { return now.Sub(p.lastEcho) < 800*time.Millisecond })
	if !alive {
		return
	}
	limit := 3 * time.Second
	if c.active[0].stalled(now) && c.active[1].stalled(now) {
		limit = 1200 * time.Millisecond // nothing to fall back on
	}
	for _, old := range c.active {
		if !c.isActive(old) || !old.dead(now, limit) {
			continue
		}
		other := c.otherThan(old)
		var cands []*Path
		for _, p := range c.paths {
			if !c.isActive(p) && !p.dead(now, 3*time.Second) && !p.stalled(now) {
				cands = append(cands, p)
			}
		}
		if len(cands) == 0 {
			continue
		}
		cost := func(p *Path) float64 { return p.scoreOr(500) + together(p, other) }
		best := slices.MinFunc(apart(cands, other), func(x, y *Path) int { return cmp.Compare(cost(x), cost(y)) })
		c.swap(old, best, fmt.Sprintf("no reply for %s", limit), now)
	}
}

// rebalance replaces the weaker path only when a candidate stays clearly better.
func (c *Client) rebalance(now time.Time) {
	var scored []*Path
	for _, p := range c.paths {
		if _, ok := p.score(); ok && !p.dead(now, 3*time.Second) {
			scored = append(scored, p)
		}
	}
	if len(scored) < 2 {
		return
	}
	if len(c.swaps) == 0 && c.lastSwap.IsZero() && now.Sub(c.start) < 20*time.Second {
		c.pickInitial(scored, now)
		return
	}
	cur := func(p *Path) float64 { return p.scoreOr(1e4) }
	worst := c.active[0]
	if cur(c.active[1]) > cur(worst) {
		worst = c.active[1]
	}
	other := c.otherThan(worst)
	var cands []*Path
	for _, p := range scored {
		if !c.isActive(p) {
			cands = append(cands, p)
		}
	}
	if len(cands) == 0 {
		return
	}
	cost := func(p *Path) float64 { return p.scoreOr(1e4) + together(p, other) }
	best := slices.MinFunc(apart(cands, other), func(x, y *Path) int { return cmp.Compare(cost(x), cost(y)) })
	have, want := cur(worst)+together(worst, other), cost(best)
	if want < 0.7*have && have-want > 30 {
		c.streak++
	} else {
		c.streak = 0
	}
	if c.streak >= 3 && now.Sub(c.lastSwap) > time.Minute {
		c.swap(worst, best, fmt.Sprintf("score %.0f -> %.0f", have, want), now)
	}
}

func (c *Client) pickInitial(scored []*Path, now time.Time) {
	var best [2]*Path
	bestCost, bestSame := 0.0, true
	for i, x := range scored {
		for _, y := range scored[i+1:] {
			same := x.Entry == y.Entry
			cost := x.scoreOr(1e4) + y.scoreOr(1e4) + together(x, y)
			if best[0] == nil || (!same && bestSame) || (same == bestSame && cost < bestCost) {
				best, bestCost, bestSame = [2]*Path{x, y}, cost, same
			}
		}
	}
	for _, p := range best {
		if c.isActive(p) {
			continue
		}
		for _, old := range c.active {
			if old != best[0] && old != best[1] {
				c.swap(old, p, "initial pick", now)
				break
			}
		}
	}
	c.lastSwap = now
}

// PathStatus is one row of the status table.
type PathStatus struct {
	Name   string  `json:"name"`
	Active bool    `json:"active"`
	RTT    int     `json:"rtt_ms"` // median, 0 if unknown
	Bad    float64 `json:"bad_percent"`
}

// Status is a snapshot for `aline status`.
type Status struct {
	Primary     string       `json:"primary"`
	Secondary   string       `json:"secondary"`
	Mirroring   bool         `json:"mirroring"`
	UpPackets   uint64       `json:"up_packets"`
	UpCopies    uint64       `json:"up_copies"`
	DownPackets uint64       `json:"down_packets"`
	SendLimit   float64      `json:"send_limit_bits"` // 0: none found yet
	Paths       []PathStatus `json:"paths"`
	Swaps       []string     `json:"swaps"`
}

func (c *Client) Status() Status {
	s := Status{
		Primary: c.primary.Name, Secondary: c.secondary().Name, Mirroring: c.mirror,
		UpPackets: c.upPackets, UpCopies: c.upCopies, DownPackets: c.downPackets,
		SendLimit: c.limit.limit,
		Swaps:     slices.Clone(c.swaps),
	}
	for _, p := range c.paths {
		row := PathStatus{Name: p.Name, Active: c.isActive(p)}
		var rtts []time.Duration
		bad := 0
		for _, x := range p.samples {
			if x.rtt != lost {
				rtts = append(rtts, x.rtt)
			}
			if x.bad() {
				bad++
			}
		}
		if len(rtts) > 0 {
			slices.Sort(rtts)
			row.RTT = int(ms(rtts[len(rtts)/2]))
		}
		if len(p.samples) > 0 {
			row.Bad = float64(bad) * 100 / float64(len(p.samples))
		} else {
			row.Bad = 100
		}
		s.Paths = append(s.Paths, row)
	}
	return s
}
