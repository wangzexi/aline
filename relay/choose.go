package relay

import (
	"fmt"
	"time"
)

// How the client chooses: which of the two paths leads, and when to trade one for
// a path that is not in use.

const (
	proven = 3           // measurements before a path can be chosen on merit
	fresh  = time.Minute // and how recent the last one must be
)

func (c *Client) isActive(p *Path) bool { return p == c.active[0] || p == c.active[1] }

// changed marks a new choice, so the server takes it over older ones.
func (c *Client) changed(now time.Time) {
	c.epoch = max(c.epoch+1, uint32(now.Unix()))
	c.announce = true
}

// order puts the better of the two paths first; it carries the large datagrams.
// The other takes over only if clearly better, to avoid reordering packets.
func (c *Client) order(now time.Time) {
	first, second := c.active[0], c.active[1]
	h1, h2 := first.health(now), second.health(now)
	if h2 < h1 || (h2 == h1 && first.score()-second.score() > 30) {
		c.active = [2]*Path{second, first}
		c.changed(now)
	}
}

// swap replaces active path i.
func (c *Client) swap(i int, with *Path, why string, now time.Time) {
	old := c.active[i]
	c.active[i] = with
	with.trial = false
	c.changed(now)
	c.lastSwap, c.streak = now, 0
	c.swaps = append(c.swaps, fmt.Sprintf("%s swap %s -> %s (%s)", now.Format("01-02 15:04:05"), old.Name, with.Name, why))
	c.swaps = c.swaps[max(0, len(c.swaps)-20):]
	c.Logf("swap %s -> %s (%s)", old.Name, with.Name, why)
}

// bestSpare is the unused path that would pair best with keep, or nil if none
// qualifies.
func (c *Client) bestSpare(keep *Path, qualifies func(*Path) bool) (best *Path) {
	used := map[string]bool{keep.Entry: true}
	for _, p := range c.paths {
		if p.connected && !c.isActive(p) && !p.retired && qualifies(p) && (best == nil || better(p, best, used)) {
			best = p
		}
	}
	return best
}

// usable reports whether a path has proven itself and been heard from lately.
func (c *Client) usable(now time.Time) func(*Path) bool {
	return func(p *Path) bool {
		return !p.retired && len(p.meter.samples) >= proven && !p.meter.failed && now.Sub(p.meter.heard) < fresh
	}
}

// replaceDead swaps out an active path that stopped answering.
func (c *Client) replaceDead(now time.Time) {
	if now.Sub(c.start) < startup+2*time.Second {
		return // still getting to know the paths
	}
	for i := range c.active {
		dead := c.active[i]
		if dead.meter.silent(now) <= deadAfter {
			continue
		}
		// only a path that has answered since then will do: if none has, the
		// problem is our own uplink
		answered := func(p *Path) bool { return p.meter.heard.After(dead.meter.waiting) }
		if spare := c.bestSpare(c.active[1-i], answered); spare != nil {
			c.swap(i, spare, fmt.Sprintf("no reply for %s", deadAfter), now)
		}
	}
}

// rebalance replaces the weaker path only when another stays clearly better.
func (c *Client) rebalance(now time.Time) {
	usable := c.usable(now)
	if c.lastSwap.IsZero() && now.Sub(c.start) < 2*startup {
		c.pickInitial(usable, now)
		return
	}
	worst := 0
	if c.active[1].score() > c.active[0].score() {
		worst = 1
	}
	spare := c.bestSpare(c.active[1-worst], usable)
	if spare == nil {
		c.streak = 0
		return
	}
	have, want := c.active[worst].score(), spare.score()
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
func (c *Client) pickInitial(usable func(*Path) bool, now time.Time) {
	var best [2]*Path
	var cost float64
	apart := false
	for i, x := range c.paths {
		for _, y := range c.paths[i+1:] {
			if !usable(x) || !usable(y) {
				continue
			}
			a, pc := x.Entry != y.Entry, x.score()+y.score()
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
