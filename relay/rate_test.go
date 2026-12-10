package relay

import (
	"testing"
	"time"
)

// bottleneck is a link of some capacity with a queue in front, and a sender that
// always wants more, held back only by the limit autoRate finds.
type bottleneck struct {
	now    time.Time
	r      autoRate
	queued float64 // bits
}

// run returns the average limit and queueing delay over the period.
func (b *bottleneck) run(d time.Duration, capacity, demand float64) (limit float64, delay time.Duration) {
	const tick = 100 * time.Millisecond
	var n int
	for end := b.now.Add(d); b.now.Before(end); n++ {
		b.now = b.now.Add(tick)
		send := demand
		if b.r.limit > 0 {
			send = min(send, b.r.limit)
		}
		b.r.sent(int(send * tick.Seconds() / 8))
		b.queued = max(0, min(b.queued+(send-capacity)*tick.Seconds(), capacity/2))
		q := time.Duration(b.queued / capacity * float64(time.Second))
		b.r.step(b.now, q, true)
		limit += b.r.limit
		delay += q
	}
	return limit / float64(n), delay / time.Duration(n)
}

func TestFindsCapacityAndKeepsQueueShort(t *testing.T) {
	b := &bottleneck{now: time.Unix(1_800_000_000, 0)}
	b.run(30*time.Second, 4e6, 20e6)
	limit, delay := b.run(time.Minute, 4e6, 20e6)
	if limit < 3e6 || limit > 4.5e6 || delay > 40*time.Millisecond {
		t.Fatalf("4 Mbit link: limit %.2f Mbit, queue %s", limit/1e6, delay)
	}
	// the link gets faster: the limit follows
	b.run(30*time.Second, 10e6, 20e6)
	limit, delay = b.run(30*time.Second, 10e6, 20e6)
	if limit < 7.5e6 || delay > 40*time.Millisecond {
		t.Fatalf("after speed-up to 10 Mbit: limit %.2f Mbit, queue %s", limit/1e6, delay)
	}
	// and slower
	b.run(30*time.Second, 2e6, 20e6)
	limit, delay = b.run(30*time.Second, 2e6, 20e6)
	if limit > 2.4e6 || delay > 60*time.Millisecond {
		t.Fatalf("after slow-down to 2 Mbit: limit %.2f Mbit, queue %s", limit/1e6, delay)
	}
}

func TestLightTrafficSetsNoLimit(t *testing.T) {
	b := &bottleneck{now: time.Unix(1_800_000_000, 0)}
	if limit, _ := b.run(time.Minute, 10e6, 1e6); limit != 0 {
		t.Fatalf("limit %.2f Mbit on a link we barely use", limit/1e6)
	}
	// a queue that is not our doing must not throttle us
	b.r.last, b.r.bytes = b.now, 0
	for range 100 {
		b.now = b.now.Add(rateStep)
		b.r.sent(1000)
		b.r.step(b.now, 300*time.Millisecond, true)
	}
	if b.r.limit != 0 {
		t.Fatalf("throttled to %.2f Mbit because of someone else's queue", b.r.limit/1e6)
	}
}

func TestDelayTrackIgnoresClockOffsetAndSpikes(t *testing.T) {
	var d delayTrack
	now := time.Unix(1_800_000_000, 0)
	add := func(ms int) {
		now = now.Add(200 * time.Millisecond)
		d.add(-time.Hour+time.Duration(ms)*time.Millisecond, now)
	}
	for range 10 {
		add(30)
	}
	add(500)
	if q, ok := d.queue(now); !ok || q != 0 {
		t.Fatalf("one spike: queue %s %v", q, ok)
	}
	add(130)
	add(140)
	add(150)
	if q, _ := d.queue(now); q != 100*time.Millisecond {
		t.Fatalf("queue %s, want 100ms", q)
	}
}
