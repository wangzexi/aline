package relay

import (
	"slices"
	"time"
)

// Changing the set of paths while running. A path that is taken away but in use
// stays until another has proven itself, so nothing is interrupted.

// SetPaths makes next the set of paths. Paths already known keep what has been
// measured. Those left out are dropped once they are no longer used.
func (c *Client) SetPaths(next []*Path, now time.Time) {
	c.nextDraw, c.bag = now, nil // the new ones need not wait for their turn
	for _, p := range c.paths {
		p.retired = !slices.Contains(next, p)
	}
	for _, p := range next {
		if !slices.Contains(c.paths, p) {
			c.add(p)
		}
	}
}

// add gives a new path a number. Numbers are handed out in turn, so that one
// just freed is not reused at once.
func (c *Client) add(p *Path) {
	for range maxPaths {
		id := c.nextID
		c.nextID++
		if !slices.ContainsFunc(c.paths, func(q *Path) bool { return q.id == id }) {
			p.id = id
			c.paths = append(c.paths, p)
			return
		}
	}
	c.Logf("more than %d paths, leaving out %s", maxPaths, p.Name)
	p.drop()
}

func (p *Path) drop() {
	if p.Drop != nil {
		p.Drop()
	}
}

// retire moves off paths that were taken away, then drops them.
func (c *Client) retire(now time.Time) {
	for i := range c.active {
		// also fill the second place if there was only ever one path
		if c.active[i].retired || (i == 1 && c.active[1] == c.active[0]) {
			if spare := c.bestSpare(c.active[1-i], c.usable(now)); spare != nil {
				why := "node removed"
				if !c.active[i].retired {
					why = "second path"
				}
				c.swap(i, spare, why, now)
			}
		}
	}
	c.paths = slices.DeleteFunc(c.paths, func(p *Path) bool {
		if !p.retired || c.isActive(p) {
			return false
		}
		if p.connected {
			c.shut(p, now)
		}
		p.drop()
		return true
	})
}
