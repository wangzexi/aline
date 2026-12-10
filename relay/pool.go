package relay

import "time"

// Of all the paths only a few are connected: the two in use and three spares.
// It starts with any two, adds the spares one by one, and from then on connects
// one of the others every minute on trial, which stays if it beats the worst
// spare. So the choice gets better over time, and everything else costs nothing,
// however long the list is.

const (
	poolSize   = 5                // two in use and three spares
	fillEvery  = 10 * time.Second // while there are empty places
	trialEvery = time.Minute      // once they are all taken
	trialTime  = 8 * time.Second  // to connect and answer
	retryAfter = 30 * time.Second // before the same path is tried again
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
	for _, p := range c.paths {
		switch {
		case !p.connected || c.isActive(p):
		case p.trial:
			if rtts, _ := p.quality(); len(rtts) >= proven && !p.meter.failed {
				c.admit(p, now)
			} else if now.Sub(p.since) > trialTime {
				c.shut(p, now)
				c.nextTrial = now // that one is no good: try another at once
			}
		case p.meter.failed:
			c.shut(p, now)
		}
	}
	members, trials := 0, 0
	for _, p := range c.paths {
		if p.connected && !p.retired {
			members++
			if p.trial {
				trials++
			}
		}
	}
	// something in use is failing or going away: fill every place at once
	if c.quiet(now) || c.active[0].retired || c.active[1].retired {
		for ; members < poolSize && c.try(now); members++ {
		}
		return
	}
	// otherwise there is no hurry: one at a time
	if trials == 0 && !now.Before(c.nextTrial) && c.try(now) && members+1 < poolSize {
		c.nextTrial = now.Add(fillEvery)
	}
}

// admit ends a successful trial: the newcomer stays if there is room, or in place
// of the worst spare if it is better.
func (c *Client) admit(p *Path, now time.Time) {
	p.trial = false
	members := 0
	var worst *Path
	for _, q := range c.paths {
		if !q.connected || q.trial || q.retired {
			continue
		}
		members++
		if q != p && !c.isActive(q) && (worst == nil || q.score() > worst.score()) {
			worst = q
		}
	}
	switch {
	case members <= poolSize:
	case worst != nil && p.score() < worst.score()-margin:
		c.shut(worst, now)
	default:
		c.shut(p, now)
	}
}

// try connects the next path in turn on trial, preferring an entry not already
// represented. It reports whether there was one to try.
func (c *Client) try(now time.Time) bool {
	entries := map[string]bool{}
	for _, p := range c.paths {
		if p.connected {
			entries[p.Entry] = true
		}
	}
	// while a path in use is silent, anything is worth another try
	urgent := c.quiet(now)
	var next *Path
	at := 0
	for i := range c.paths {
		j := (c.turn + 1 + i) % len(c.paths)
		p := c.paths[j]
		if p.connected || p.retired || (!urgent && !p.since.IsZero() && now.Sub(p.since) < retryAfter) {
			continue
		}
		if next == nil || (entries[next.Entry] && !entries[p.Entry]) {
			next, at = p, j
		}
		if !entries[p.Entry] {
			break
		}
	}
	if next == nil {
		return false
	}
	c.turn, c.nextTrial = at, now.Add(trialEvery)
	next.trial = true
	c.open(next, now)
	return true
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
