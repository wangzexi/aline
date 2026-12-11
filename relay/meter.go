package relay

import "time"

// meter is one end's view of one path, the same on the client and the server: what
// became of the packets it sent, and what it owes the other end a receipt for.
//
// The score of a path is what a packet costs on it, in ms: the round trip if it
// arrives, lostCost if it does not. About once a second the receipts since the
// last time make one measurement, and the score is a moving average of those, so
// a busy path and a quiet one can be compared. Going silent counts as a
// measurement of nothing but loss.

const (
	receiptEvery = time.Second            // while data is arriving
	receiptBusy  = 500 * time.Millisecond // while a lot is, so pacing stays quick
	busyPackets  = 32
	rideWait     = 100 * time.Millisecond // how long a due receipt waits for data to ride on

	quietAfter = 2 * time.Second         // sent something, heard nothing: ask directly
	stallAfter = 2500 * time.Millisecond // large datagrams go elsewhere
	deadAfter  = 3500 * time.Millisecond // give up on the path

	lostCost   = 1000                   // what a lost packet scores, in ms
	scoreEvery = 900 * time.Millisecond // between measurements
	weight     = 0.05                   // of each new one in the average,
	settled    = 20                     // after the first this many, which count alike

	logSize = 8192 // packets remembered; at 12 Mbit/s that is 7 seconds
)

type stamp struct {
	seq uint16
	at  int64 // unix ns
}

type meter struct {
	// sending
	next     uint16
	log      []stamp   // when recent packets left, by number
	waiting  time.Time // when the oldest unanswered packet left; zero if none
	heard    time.Time // when the last receipt arrived
	silences int       // times in a row we gave up waiting
	acked    receipt   // the last receipt
	ackedAt  int64     // when the packet it named left
	delay    delayTrack

	// receipts since the last measurement
	sent, lost, replies int
	trips               time.Duration
	measured            time.Time

	// the averages
	n     int     // measurements so far
	score float64 // lower is better
	rtt   float64 // ms
	loss  float64 // share of packets, both ways
	down  float64 // share lost coming back, as the other end tells it

	// receiving
	count      uint16
	newest     uint16
	newestAt   time.Time
	unreported int
	reported   time.Time
}

// send numbers a packet that is about to leave.
func (m *meter) send(now time.Time) uint16 {
	if m.log == nil {
		m.log = make([]stamp, logSize)
	}
	seq := m.next
	m.next++
	m.log[int(seq)%logSize] = stamp{seq, now.UnixNano()}
	if m.waiting.IsZero() {
		m.waiting = now
	}
	return seq
}

// take does the bookkeeping for a packet that arrived: it counts it, unless it is
// a note by itself, and reads any receipt it carries.
func (m *meter) take(h header, n *note, now time.Time) {
	if h.typ != typeNote || n.probe() {
		m.receive(h.seq, now)
	}
	if n != nil && n.flags&flagReceipt != 0 {
		m.acknowledge(n.receipt, now)
	}
}

// receive counts a packet that arrived.
func (m *meter) receive(seq uint16, now time.Time) {
	m.count++
	if m.unreported == 0 || int16(seq-m.newest) > 0 {
		m.newest, m.newestAt = seq, now
	}
	m.unreported++
}

// due reports whether the other end should get a receipt.
func (m *meter) due(now time.Time) bool {
	every := receiptEvery
	if m.unreported >= busyPackets {
		every = receiptBusy
	}
	return m.unreported > 0 && now.Sub(m.reported) >= every
}

// report puts a receipt into n, if there is anything to report.
func (m *meter) report(n *note, now time.Time) {
	if m.unreported == 0 {
		return
	}
	n.flags |= flagReceipt
	n.receipt = receipt{
		ack: m.newest, count: m.count,
		hold: uint16(min(now.Sub(m.newestAt).Milliseconds(), 0xffff)),
		at:   uint32(m.newestAt.UnixMilli()),
	}
	m.unreported, m.reported = 0, now
}

// acknowledge takes in a receipt for packets we sent.
func (m *meter) acknowledge(r receipt, now time.Time) {
	if m.log == nil {
		return
	}
	s := m.log[int(r.ack)%logSize]
	if s.seq != r.ack || s.at <= m.ackedAt {
		return // too old, or seen already
	}
	rtt := max(0, now.Sub(time.Unix(0, s.at))-time.Duration(r.hold)*time.Millisecond)
	sent, lost := 1, 0
	if m.ackedAt != 0 {
		sent = int(r.ack - m.acked.ack)
		// a restarted receiver counts from zero, which looks like a surplus
		if got := int(r.count - m.acked.count); got < sent {
			lost = sent - got
		}
	}
	m.acked, m.ackedAt, m.heard, m.silences = r, s.at, now, 0
	m.waiting = time.Time{}
	if after := r.ack + 1; after != m.next {
		m.waiting = time.Unix(0, m.log[int(after)%logSize].at)
	}
	m.sent, m.lost, m.replies, m.trips = m.sent+sent, m.lost+lost, m.replies+1, m.trips+rtt
	if now.Sub(m.measured) >= scoreEvery {
		m.measure(now)
	}
	// one-way delay, off by the difference between the two clocks
	oneWay := int32(r.at - uint32(s.at/int64(time.Millisecond)))
	m.delay.add(time.Duration(oneWay)*time.Millisecond, now)
}

// measure turns the receipts since last time into one measurement.
func (m *meter) measure(now time.Time) {
	trip := float64(m.trips.Microseconds()) / 1000 / float64(m.replies)
	loss := 1 - (1-float64(m.lost)/float64(m.sent))*(1-m.down)
	if m.rtt == 0 {
		m.rtt = trip
	}
	a := m.average((1-loss)*trip+loss*lostCost, loss)
	m.rtt += a * (trip - m.rtt)
	m.sent, m.lost, m.replies, m.trips, m.measured = 0, 0, 0, 0, now
}

// average takes one measurement into the score, and returns the weight it had.
func (m *meter) average(score, loss float64) float64 {
	m.n++
	a := max(weight, 1/float64(m.n))
	m.score += a * (score - m.score)
	m.loss += a * (loss - m.loss)
	return a
}

// silent is how long we have been waiting for an answer.
func (m *meter) silent(now time.Time) time.Duration {
	if m.waiting.IsZero() {
		return 0
	}
	return now.Sub(m.waiting)
}

func (m *meter) stalled(now time.Time) bool { return m.silent(now) > stallAfter }

// giveUp writes off an answer that is not coming.
func (m *meter) giveUp(now time.Time) {
	if m.silent(now) > deadAfter {
		m.average(lostCost, 1)
		m.waiting = time.Time{}
		m.silences++
	}
}
