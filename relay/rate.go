package relay

import "time"

// Finding the bandwidth needs no speed test. We watch how long our packets queue
// on the way: if a queue builds while we are sending, we are too fast; if we are
// pressing against the limit and there is no queue, there is room to go faster.

const (
	rateStep       = 500 * time.Millisecond
	cutEvery       = 2 * time.Second // receipts take a second or so to report back
	congestedQueue = 30 * time.Millisecond
	calmQueue      = 15 * time.Millisecond
	rateFloor      = 500e3 // bits/s
	busyLoad       = 200e3 // below this a queue cannot be our doing
)

// autoRate finds the send limit for one direction, in bits/s on the wire.
type autoRate struct {
	limit         float64 // 0: no limit found yet
	bytes         int     // sent since the last step
	last, lastCut time.Time
	applied       float64 // what the tunnel interface is limited to
}

func (r *autoRate) sent(n int) { r.bytes += n }

// step adjusts the limit from the current queueing delay (known=false if there is
// no recent measurement). It reports whether a step was due.
func (r *autoRate) step(now time.Time, queue time.Duration, known bool) bool {
	if r.last.IsZero() {
		r.last, r.bytes = now, 0
		return false
	}
	dt := now.Sub(r.last)
	if dt < rateStep {
		return false
	}
	load := float64(r.bytes*8) / dt.Seconds()
	r.last, r.bytes = now, 0
	switch {
	case !known:
	case queue > congestedQueue && load > busyLoad && load > r.limit/2:
		if now.Sub(r.lastCut) >= cutEvery { // give the last cut time to show
			base := load
			if r.limit > 0 {
				base = min(base, r.limit)
			}
			r.limit, r.lastCut = max(rateFloor, base*0.85), now
		}
	case r.limit > 0 && queue < calmQueue && load > 0.7*r.limit && now.Sub(r.lastCut) > 3*time.Second:
		r.limit *= 1 + 0.08*dt.Seconds()
	}
	return true
}

// apply calls set when the limit for the tunnel interface has moved. It is set a
// little under the wire rate, which also carries our headers and second copies.
func (r *autoRate) apply(set func(float64)) {
	want := r.limit * 0.95
	if want > r.applied*1.02 || want < r.applied*0.98 {
		r.applied = want
		set(want)
	}
}

// delayTrack measures queueing delay one way. The raw numbers include the
// difference between the two machines' clocks, so only changes mean anything:
// the queue is how far above the recent minimum we are.
type delayTrack struct {
	low, prevLow time.Duration // minimum in this minute and the one before
	since, at    time.Time
	recent       [3]time.Duration
	n            int
}

func (t *delayTrack) add(raw time.Duration, now time.Time) {
	switch {
	case t.n == 0:
		t.low, t.prevLow, t.since = raw, raw, now
	case now.Sub(t.since) > time.Minute:
		t.prevLow, t.low, t.since = t.low, raw, now
	default:
		t.low = min(t.low, raw)
	}
	t.recent[t.n%len(t.recent)] = raw - min(t.low, t.prevLow)
	t.n, t.at = t.n+1, now
}

// queue is the smallest of the last few samples, so one late packet means nothing.
func (t *delayTrack) queue(now time.Time) (time.Duration, bool) {
	if t.n < len(t.recent) || now.Sub(t.at) > 2*receiptEvery+500*time.Millisecond {
		return 0, false
	}
	return min(t.recent[0], t.recent[1], t.recent[2]), true
}
