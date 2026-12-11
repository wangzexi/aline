package relay

import (
	"fmt"
	"slices"
	"time"
)

// Of all the paths only three are connected, and each has one score. The best
// carries everything; the second copy of the data goes to the other two in turn,
// so that real traffic measures them. As soon as all three have been measured
// enough to compare, the worst makes way for one drawn at random, so there is
// always a place for trying something better. There are no other roles.

const (
	poolSize     = 3
	margin       = 30               // a score must be this much better to take the lead,
	switchEvery  = 30 * time.Second // and the lead changes no more often than this
	trialTime    = 8 * time.Second  // to connect and answer
	deadSilences = 2                // unanswered this often in a row: gone
	retryAfter   = 30 * time.Second // before the same path is drawn again
	idleProbe    = 30 * time.Second
	startup      = 10 * time.Second // the first lead is probed often
	fresh        = time.Minute      // a score older than this does not win the lead
)

// open connects a path, forgetting what was measured the last time.
func (c *Client) open(p *Path, now time.Time) {
	p.connected, p.since = true, now
	p.meter, p.noted, p.nextProbe = meter{}, time.Time{}, time.Time{}
	if p.Open != nil {
		p.Open()
	}
}

func (c *Client) shut(p *Path, now time.Time) {
	p.connected, p.since = false, now
	p.meter = meter{}
	if p.Close != nil {
		p.Close()
	}
}

// pool is the connected paths that are here to stay.
func (c *Client) pool() (pool []*Path) {
	for _, p := range c.paths {
		if p.connected && !p.retired {
			pool = append(pool, p)
		}
	}
	return pool
}

// choose hands the lead to another path if that is due.
func (c *Client) choose(now time.Time) {
	lead := c.lead
	if lead.retired || lead.meter.stalled(now) {
		// at once, to whichever has answered since: if none has, the problem is
		// our own uplink
		if p := c.best(func(p *Path) bool {
			if lead.retired {
				return now.Sub(p.meter.heard) < fresh
			}
			return p.meter.heard.After(lead.meter.waiting)
		}); p != nil {
			why := "node removed"
			if !lead.retired {
				why = "no reply"
			}
			c.take(p, why, now)
		}
		return
	}
	if now.Sub(c.switched) < switchEvery || lead.meter.n == 0 {
		return
	}
	p := c.best(func(p *Path) bool { return p.ranked() && now.Sub(p.meter.heard) < fresh })
	if p != nil && lead.score()-p.score() > margin {
		c.take(p, fmt.Sprintf("score %.0f -> %.0f", lead.score(), p.score()), now)
	}
}

// best is the path to take over, of those that qualify: any with enough
// measurements before any without, then the lowest score.
func (c *Client) best(qualifies func(*Path) bool) (best *Path) {
	for _, p := range c.pool() {
		if p == c.lead || !p.answering() || !qualifies(p) {
			continue
		}
		if best == nil || (p.ranked() && !best.ranked()) || (p.ranked() == best.ranked() && p.score() < best.score()) {
			best = p
		}
	}
	return best
}

// take makes p the lead.
func (c *Client) take(p *Path, why string, now time.Time) {
	old := c.lead
	c.lead, c.switched = p, now
	c.swaps = append(c.swaps, fmt.Sprintf("%s %s -> %s (%s)", now.Format("01-02 15:04:05"), old.Name, p.Name, why))
	c.swaps = c.swaps[max(0, len(c.swaps)-20):]
	c.Logf("switch %s -> %s (%s)", old.Name, p.Name, why)
}

// manage lets go of paths that stopped answering, makes way for new ones, and
// keeps the pool full.
func (c *Client) manage(now time.Time) {
	for _, p := range c.pool() {
		never := !p.answered() && now.Sub(p.since) > trialTime
		if p != c.lead && (never || p.meter.silences >= deadSilences) {
			c.shut(p, now)
		}
	}
	c.evict(now)
	for len(c.pool()) < poolSize && c.draw(now) {
	}
}

// evict drops the worst of a full pool, once all of it has been measured enough
// to compare, if there is another to try instead. Measuring the newcomer takes a
// while, longer with little traffic, and that is what paces this.
func (c *Client) evict(now time.Time) {
	pool := c.pool()
	if len(pool) < poolSize {
		return
	}
	var worst *Path
	for _, p := range pool {
		if !p.ranked() {
			return
		}
		if p != c.lead && (worst == nil || p.score() > worst.score()) {
			worst = p
		}
	}
	if slices.ContainsFunc(c.paths, func(p *Path) bool { return c.free(p, now) }) {
		c.shut(worst, now)
	}
}

// share is where data goes: the lead, then the two that take the second copy in
// turn. One of them may be there twice, and the lead stands for none.
func (c *Client) share() [3]*Path {
	use := [3]*Path{c.lead, c.lead, c.lead}
	n := 1
	for _, p := range c.pool() {
		if p != c.lead && p.answering() && n < len(use) {
			use[n] = p
			n++
		}
	}
	if n == 2 {
		use[2] = use[1]
	}
	return use
}

func (c *Client) free(p *Path, now time.Time) bool {
	return !p.connected && !p.retired && (p.since.IsZero() || now.Sub(p.since) >= retryAfter)
}

// draw connects one more path, picked at random: each gets one turn before any
// gets a second. It reports whether there was one to draw.
func (c *Client) draw(now time.Time) bool {
	// while the lead is silent, anything is worth another try
	urgent := c.lead.meter.silent(now) > quietAfter
	free := func(p *Path) bool { return c.free(p, now) || (urgent && !p.connected && !p.retired) }
	for refilled := false; ; {
		for i, p := range c.bag {
			if free(p) && slices.Contains(c.paths, p) {
				c.bag = slices.Delete(c.bag, i, i+1)
				c.open(p, now)
				return true
			}
		}
		if refilled {
			return false
		}
		refilled = true
		c.bag = slices.Clone(c.paths)
		c.rng.Shuffle(len(c.bag), func(i, j int) { c.bag[i], c.bag[j] = c.bag[j], c.bag[i] })
	}
}

// probe sends what data does not: little, and only where something is unknown.
func (c *Client) probe(now time.Time) {
	send := func(p *Path) {
		if !now.Before(p.nextProbe) && (p.Ready == nil || p.Ready()) {
			p.nextProbe = now.Add(500 * time.Millisecond)
			c.sendNote(p, true, now)
		}
	}
	pool := c.pool()
	for _, p := range pool {
		// not heard from yet, gone quiet, or just starting up
		if !p.answered() || p.meter.silences > 0 || p.meter.silent(now) > quietAfter ||
			(p == c.lead && now.Sub(p.since) < startup) {
			send(p)
		}
	}
	// those with no data to measure them now and then, and the others at once
	// if the lead has gone quiet
	if !now.Before(c.nextRound) {
		c.nextRound = now.Add(idleProbe)
		for _, p := range pool {
			if now.Sub(p.meter.heard) >= idleProbe/2 {
				send(p)
			}
		}
	}
	if c.lead.meter.silent(now) > quietAfter && !now.Before(c.nextSearch) {
		c.nextSearch = now.Add(2 * time.Second)
		for _, p := range pool {
			if p != c.lead {
				send(p)
			}
		}
	}
}
