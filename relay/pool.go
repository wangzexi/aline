package relay

import (
	"cmp"
	"slices"
	"time"
)

// Of all the paths only a few are connected: two in use and two spares. Every
// minute two more are drawn at random, and the best two of those four stay on as
// spares. A spare that keeps beating a path in use takes its place. So the choice
// gets better over time, and everything else costs nothing, however long the
// list is.

const (
	spareCount = 2
	drawCount  = 2
	drawEvery  = time.Minute
	trialTime  = 8 * time.Second  // to connect and answer
	retryAfter = 30 * time.Second // before the same path is drawn again
	spareProbe = 30 * time.Second
	startup    = 10 * time.Second // a path just connected is probed often
	margin     = 10               // a newcomer must be this many ms better to stay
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
	p.connected, p.trial, p.since = false, false, now
	p.meter = meter{}
	if p.Close != nil {
		p.Close()
	}
}

// quiet reports whether a path in use has stopped answering.
func (c *Client) quiet(now time.Time) bool {
	return c.active[0].meter.silent(now) > quietAfter || c.active[1].meter.silent(now) > quietAfter
}

// manage decides which paths are connected.
func (c *Client) manage(now time.Time) {
	spares, trials, waiting, duds := 0, 0, 0, 0
	for _, p := range c.paths {
		if !p.connected || c.isActive(p) || p.retired {
			continue
		}
		answered := p.proven()
		switch {
		case p.meter.failed || (p.trial && !answered && now.Sub(p.since) > trialTime):
			if p.trial {
				duds++
			}
			c.shut(p, now)
			continue
		case !p.trial:
			spares++
		default:
			trials++
			if !answered {
				waiting++
			}
		}
	}
	// one drawn that does not answer is made up for at once
	for ; duds > 0 && c.draw(now); duds-- {
		trials++
		waiting++
	}
	if trials > 0 && waiting == 0 {
		c.keepBest(now)
		return
	}
	// a place for a spare is never left empty
	for ; spares+trials < spareCount && c.draw(now); trials++ {
	}
	if trials == 0 && !now.Before(c.nextDraw) {
		c.nextDraw = now.Add(drawEvery)
		for range drawCount {
			c.draw(now)
		}
	}
}

func (p *Path) proven() bool {
	rtts, _ := p.quality()
	return len(rtts) >= proven && !p.meter.failed
}

// keepBest ends a round: of the spares and the newcomers, the best stay.
func (c *Client) keepBest(now time.Time) {
	var all []*Path
	for _, p := range c.paths {
		if p.connected && !c.isActive(p) && !p.retired {
			all = append(all, p)
		}
	}
	rank := func(p *Path) float64 {
		if p.trial {
			return p.score() + margin
		}
		return p.score()
	}
	slices.SortStableFunc(all, func(a, b *Path) int { return cmp.Compare(rank(a), rank(b)) })
	for i, p := range all {
		if i < spareCount {
			p.trial = false
		} else {
			c.shut(p, now)
		}
	}
}

// draw connects one more path on trial, picked at random: each gets one turn
// before any gets a second. It reports whether there was one to draw.
func (c *Client) draw(now time.Time) bool {
	// while a path in use is silent, anything is worth another try
	urgent := c.quiet(now)
	free := func(p *Path) bool {
		return !p.connected && !p.retired && (urgent || p.since.IsZero() || now.Sub(p.since) >= retryAfter)
	}
	for refilled := false; ; {
		for i, p := range c.bag {
			if free(p) && slices.Contains(c.paths, p) {
				c.bag = slices.Delete(c.bag, i, i+1)
				p.trial = true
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

// probe measures the connected paths that data is not measuring.
func (c *Client) probe(now time.Time) {
	send := func(p *Path) {
		if p.connected && !now.Before(p.nextProbe) && (p.Ready == nil || p.Ready()) {
			p.nextProbe = now.Add(500 * time.Millisecond)
			c.sendNote(p, true, now)
		}
	}
	for _, p := range c.paths {
		// new, or gone quiet: ask it directly
		if p.trial || now.Sub(p.since) < startup || p.meter.silent(now) > quietAfter {
			send(p)
		}
	}
	// the spares now and then, or at once if a path in use has gone quiet
	switch {
	case !now.Before(c.nextRound):
		c.nextRound = now.Add(spareProbe)
	case c.quiet(now) && !now.Before(c.nextSearch):
		c.nextSearch = now.Add(2 * time.Second)
	default:
		return
	}
	for _, p := range c.paths {
		if !c.isActive(p) {
			send(p)
		}
	}
}

// better prefers an entry not used yet, then a lower score.
func better(p *Path, than *Path, used map[string]bool) bool {
	if used[p.Entry] != used[than.Entry] {
		return !used[p.Entry]
	}
	return p.score() < than.score()
}
