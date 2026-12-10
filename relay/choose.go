package relay

import (
	"fmt"
	"time"
)

// How the client chooses: which of the two paths leads, whether to mirror, and
// when to trade one for a path that is not in use.

const (
	mirrorHold = time.Minute // the primary must stay clean this long before mirroring stops
	deadAfter  = 3 * time.Second
)

func (c *Client) isActive(p *Path) bool { return p == c.active[0] || p == c.active[1] }

// bump marks a new choice, so the server takes it over older ones.
func (c *Client) bump(now time.Time) { c.epoch = max(c.epoch+1, uint32(now.Unix())) }

// chooseMode puts the better of the two paths first and turns mirroring on or off.
func (c *Client) chooseMode(now time.Time) {
	// look at the path that has been carrying the data before moving away from it
	carrier, why := c.active[0], c.active[0].trouble(now)

	// the secondary takes over only if clearly better, to avoid reordering packets
	first, second := c.active[0], c.active[1]
	h1, h2 := first.health(now), second.health(now)
	if h2 < h1 || (h2 == h1 && first.scoreOr(1e4)-second.scoreOr(1e4) > 15) {
		c.active = [2]*Path{second, first}
		c.bump(now)
	}

	if why == "" {
		carrier, why = c.active[0], c.active[0].trouble(now)
	}
	if why != "" {
		c.lastTrouble = now
	}
	mirror := why != "" || (c.mirror && now.Sub(c.lastTrouble) < mirrorHold)
	if mirror == c.mirror {
		return
	}
	c.mirror = mirror
	c.bump(now)
	c.rate.apply(mirror, c.OnLimit)
	if mirror {
		c.Logf("mirror on (%s: %s)", carrier.Name, why)
	} else {
		c.Logf("mirror off (%s: clean for %s)", carrier.Name, mirrorHold)
	}
}

// swap replaces active path i.
func (c *Client) swap(i int, with *Path, why string, now time.Time) {
	old := c.active[i]
	c.active[i] = with
	c.bump(now)
	c.lastSwap, c.streak = now, 0
	c.swaps = append(c.swaps, fmt.Sprintf("%s swap %s -> %s (%s)", now.Format("01-02 15:04:05"), old.Name, with.Name, why))
	c.swaps = c.swaps[max(0, len(c.swaps)-20):]
	c.Logf("swap %s -> %s (%s)", old.Name, with.Name, why)
}

// bestSpare is the unused path that would pair best with keep: behind a different
// entry if possible, then cheapest. It returns nil if none qualifies.
func (c *Client) bestSpare(keep *Path, qualifies func(*Path) bool, unknownScore float64) (best *Path, cost float64) {
	for _, p := range c.paths {
		if c.isActive(p) || !qualifies(p) {
			continue
		}
		pc := p.scoreOr(unknownScore) + together(p, keep)
		apart, bestApart := p.Entry != keep.Entry, best != nil && best.Entry != keep.Entry
		if best == nil || (apart && !bestApart) || (apart == bestApart && pc < cost) {
			best, cost = p, pc
		}
	}
	return best, cost
}

// replaceDead swaps out an active path that stopped answering.
func (c *Client) replaceDead(now time.Time) {
	if now.Sub(c.start) <= 12*time.Second {
		return // still getting to know the paths
	}
	// if nothing at all has answered lately the problem is our own uplink
	alive := false
	for _, p := range c.paths {
		alive = alive || !p.dead(now, 800*time.Millisecond)
	}
	if !alive {
		return
	}
	limit := deadAfter
	if c.active[0].stalled(now) && c.active[1].stalled(now) {
		limit = 1200 * time.Millisecond // nothing to fall back on
	}
	usable := func(p *Path) bool { return !p.dead(now, deadAfter) && !p.stalled(now) }
	for i := range c.active {
		if !c.active[i].dead(now, limit) {
			continue
		}
		if spare, _ := c.bestSpare(c.active[1-i], usable, 500); spare != nil {
			c.swap(i, spare, fmt.Sprintf("no reply for %s", limit), now)
		}
	}
}

// rebalance replaces the weaker path only when another stays clearly better.
func (c *Client) rebalance(now time.Time) {
	proven := func(p *Path) bool {
		_, ok := p.score()
		return ok && !p.dead(now, deadAfter)
	}
	if c.lastSwap.IsZero() && now.Sub(c.start) < 20*time.Second {
		c.pickInitial(proven, now)
		return
	}
	worst := 0
	if c.active[1].scoreOr(1e4) > c.active[0].scoreOr(1e4) {
		worst = 1
	}
	keep := c.active[1-worst]
	spare, want := c.bestSpare(keep, proven, 1e4)
	if spare == nil {
		return
	}
	have := c.active[worst].scoreOr(1e4) + together(c.active[worst], keep)
	if want < 0.7*have && have-want > 30 {
		c.streak++
	} else {
		c.streak = 0
	}
	if c.streak >= 3 && now.Sub(c.lastSwap) > time.Minute {
		c.swap(worst, spare, fmt.Sprintf("score %.0f -> %.0f", have, want), now)
	}
}

// pickInitial jumps straight to the best pair once the first probes are in.
func (c *Client) pickInitial(proven func(*Path) bool, now time.Time) {
	var best [2]*Path
	var cost float64
	apart := false
	for i, x := range c.paths {
		for _, y := range c.paths[i+1:] {
			if !proven(x) || !proven(y) {
				continue
			}
			a, pc := x.Entry != y.Entry, x.scoreOr(1e4)+y.scoreOr(1e4)+together(x, y)
			if best[0] == nil || (a && !apart) || (a == apart && pc < cost) {
				best, cost, apart = [2]*Path{x, y}, pc, a
			}
		}
	}
	if best[0] == nil {
		return
	}
	for _, p := range best {
		if c.isActive(p) {
			continue
		}
		for i, old := range c.active {
			if old != best[0] && old != best[1] {
				c.swap(i, p, "initial pick", now)
				break
			}
		}
	}
	c.lastSwap = now
}
