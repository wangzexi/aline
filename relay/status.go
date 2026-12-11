package relay

import "slices"

// Status is a snapshot for `aline status`.
type Status struct {
	Using     string       `json:"using"`           // the lead
	SendLimit float64      `json:"send_limit_bits"` // 0: none found yet
	Paths     []PathStatus `json:"paths"`
	Swaps     []string     `json:"swaps"`
}

// PathStatus is one row of the status table.
type PathStatus struct {
	Name  string  `json:"name"`
	Lead  bool    `json:"lead"`
	Open  bool    `json:"open"`  // connected; the rest are not measured
	Score int     `json:"score"` // lower is better; 0 before any measurement
	RTT   int     `json:"rtt_ms"`
	Loss  float64 `json:"loss_percent"`
}

func (c *Client) Status() Status {
	s := Status{Using: c.lead.Name, SendLimit: c.rate.limit, Swaps: slices.Clone(c.swaps)}
	for _, p := range c.paths {
		m := &p.meter
		s.Paths = append(s.Paths, PathStatus{
			Name: p.Name, Lead: p == c.lead, Open: p.connected,
			Score: int(m.score + 0.5), RTT: int(m.rtt + 0.5), Loss: 100 * m.loss,
		})
	}
	return s
}
