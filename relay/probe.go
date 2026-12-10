package relay

import (
	"slices"
	"time"
)

// Probing: how the client keeps an eye on the paths that carry no data.

const (
	startup    = 10 * time.Second // probe everything often, to get to know the paths
	round      = 30 * time.Second // afterwards: the spares, and one other in turn
	spareCount = 3
)

// probe measures the paths that no data is measuring.
func (c *Client) probe(now time.Time) {
	send := func(p *Path) {
		if !now.Before(p.nextProbe) && (p.Ready == nil || p.Ready()) {
			p.nextProbe = now.Add(500 * time.Millisecond)
			c.sendNote(p, true, now)
		}
	}
	if now.Sub(c.start) < startup {
		for _, p := range c.paths {
			send(p)
		}
		return
	}
	// a path in use has gone quiet: ask it directly, and see who else is there
	quiet := false
	for _, p := range c.active {
		if p.meter.silent(now) > quietAfter {
			quiet = true
			send(p)
		}
	}
	if quiet && !now.Before(c.nextSearch) {
		c.nextSearch = now.Add(2 * time.Second)
		for _, p := range c.paths {
			if !c.isActive(p) {
				send(p)
			}
		}
	}
	if now.Before(c.nextRound) {
		return
	}
	c.nextRound = now.Add(round)
	spares := c.spares()
	for _, p := range spares {
		send(p)
	}
	for range c.paths {
		c.turn = (c.turn + 1) % len(c.paths)
		if p := c.paths[c.turn]; !c.isActive(p) && !slices.Contains(spares, p) {
			send(p)
			break
		}
	}
}

// spares are the best paths not in use, behind different entries if possible.
func (c *Client) spares() []*Path {
	var spares []*Path
	entries := map[string]bool{c.active[0].Entry: true, c.active[1].Entry: true}
	for len(spares) < spareCount {
		var best *Path
		for _, p := range c.paths {
			if c.isActive(p) || slices.Contains(spares, p) || p.meter.failed {
				continue
			}
			if best == nil || better(p, p.score(), best, best.score(), entries) {
				best = p
			}
		}
		if best == nil {
			break
		}
		spares = append(spares, best)
		entries[best.Entry] = true
	}
	return spares
}

// better prefers an entry not used yet, then a lower score.
func better(p *Path, score float64, than *Path, thanScore float64, used map[string]bool) bool {
	if used[p.Entry] != used[than.Entry] {
		return !used[p.Entry]
	}
	return score < thanScore
}
