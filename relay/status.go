package relay

import "slices"

// Status is a snapshot for `aline status`.
type Status struct {
	Primary   string       `json:"primary"`
	Secondary string       `json:"secondary"`
	SendLimit float64      `json:"send_limit_bits"` // 0: none found yet
	Paths     []PathStatus `json:"paths"`
	Swaps     []string     `json:"swaps"`
}

// PathStatus is one row of the status table.
type PathStatus struct {
	Name   string  `json:"name"`
	Active bool    `json:"active"`
	Open   bool    `json:"open"`        // connected; the rest are not measured
	RTT    int     `json:"rtt_ms"`      // median
	Bad    float64 `json:"bad_percent"` // lost or late; 100 before any measurement
}

func (c *Client) Status() Status {
	s := Status{
		Primary: c.active[0].Name, Secondary: c.active[1].Name,
		SendLimit: c.rate.limit, Swaps: slices.Clone(c.swaps),
	}
	for _, p := range c.paths {
		rtts, bad := p.quality()
		row := PathStatus{Name: p.Name, Active: c.isActive(p), Open: p.connected, Bad: 100 * bad}
		if len(rtts) > 0 {
			row.RTT = int(rtts[len(rtts)/2].Milliseconds())
		}
		s.Paths = append(s.Paths, row)
	}
	return s
}
