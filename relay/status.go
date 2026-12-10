package relay

import (
	"slices"
	"time"
)

// Status is a snapshot for `aline status`.
type Status struct {
	Primary   string       `json:"primary"`
	Secondary string       `json:"secondary"`
	Mirroring bool         `json:"mirroring"`
	SendLimit float64      `json:"send_limit_bits"` // 0: none found yet
	Paths     []PathStatus `json:"paths"`
	Swaps     []string     `json:"swaps"`
}

// PathStatus is one row of the status table.
type PathStatus struct {
	Name   string  `json:"name"`
	Active bool    `json:"active"`
	RTT    int     `json:"rtt_ms"`      // median
	Bad    float64 `json:"bad_percent"` // lost or late; 100 before any probe
}

func (c *Client) Status() Status {
	s := Status{
		Primary: c.active[0].Name, Secondary: c.active[1].Name, Mirroring: c.mirror,
		SendLimit: c.rate.limit, Swaps: slices.Clone(c.swaps),
	}
	for _, p := range c.paths {
		row := PathStatus{Name: p.Name, Active: c.isActive(p), Bad: 100}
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
			row.RTT = int(rtts[len(rtts)/2].Milliseconds())
		}
		if len(p.samples) > 0 {
			row.Bad = float64(bad) * 100 / float64(len(p.samples))
		}
		s.Paths = append(s.Paths, row)
	}
	return s
}
