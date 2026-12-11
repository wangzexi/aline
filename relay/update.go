package relay

import (
	"slices"
	"time"
)

// Changing the set of paths while running. A path that is taken away but in use
// stays until another has taken over, so nothing is interrupted.

// SetPaths makes next the set of paths. Paths already known keep what has been
// measured. Those left out are dropped once they are no longer used.
func (c *Client) SetPaths(next []*Path, now time.Time) {
	c.bag = nil // the new ones need not wait for their turn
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

// retire drops paths that were taken away, the lead once another has taken over.
func (c *Client) retire(now time.Time) {
	c.paths = slices.DeleteFunc(c.paths, func(p *Path) bool {
		if !p.retired || p == c.lead {
			return false
		}
		if p.connected {
			c.shut(p, now)
		}
		p.drop()
		return true
	})
}
