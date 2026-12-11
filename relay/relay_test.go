package relay

import (
	"math/rand"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// sim is a virtual network on a virtual clock: n paths with their own delay and loss.
type sim struct {
	now     time.Time
	dropped []string // paths the client has let go of for good
	open    map[string]bool
	stray   int // datagrams sent on a path that was not connected
	c       *Client
	s       *Server
	paths   []*Path
	delay   []time.Duration
	loss    []float64
	queue   []event
	rng     *rand.Rand
	atSrv   int // datagrams delivered to the server's WireGuard
	atCli   int
	copies  int // data packets the client has put on paths
	packets int // everything either end has put on paths
}

type event struct {
	at time.Time
	do func()
}

func newSim(t *testing.T, delays ...time.Duration) *sim {
	m := &sim{now: time.Unix(1_800_000_000, 0), rng: rand.New(rand.NewSource(1)), open: map[string]bool{}}
	key := []byte("test key")
	m.s = NewServer(key)
	m.delay, m.loss = nil, nil
	for _, d := range delays {
		m.paths = append(m.paths, m.newPath(d))
	}
	m.s.SendPeer = func(d []byte, to netip.AddrPort) {
		i := int(to.Addr().As4()[3]) - 1
		m.carry(i, func() { m.c.FromPath(m.paths[i], d, m.now) })
	}
	m.s.Deliver = func([]byte) { m.atSrv++ }
	c, err := NewClient(key, m.paths, m.now)
	if err != nil {
		t.Fatal(err)
	}
	c.Deliver = func([]byte) { m.atCli++ }
	m.c = c
	return m
}

// newPath adds a way through the network; the client does not know it yet.
func (m *sim) newPath(delay time.Duration) *Path {
	i := len(m.delay)
	m.delay, m.loss = append(m.delay, delay), append(m.loss, 0)
	name := string(rune('A' + i))
	addr := netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 0, 0, byte(i + 1)}), 1000)
	p := &Path{Name: name,
		Open:  func() { m.open[name] = true },
		Close: func() { delete(m.open, name) },
		Drop:  func() { m.dropped = append(m.dropped, name) },
	}
	p.Send = func(d []byte) {
		if !m.open[name] {
			m.stray++
		}
		if d[0] != typeNote {
			m.copies++
		}
		m.carry(i, func() { m.s.FromPeer(d, addr, m.now) })
	}
	return p
}

func (m *sim) carry(i int, do func()) {
	m.packets++
	if m.rng.Float64() < m.loss[i] {
		return
	}
	m.queue = append(m.queue, event{m.now.Add(m.delay[i] / 2), do})
}

func (m *sim) run(d time.Duration) {
	for end := m.now.Add(d); m.now.Before(end); {
		m.now = m.now.Add(10 * time.Millisecond)
		var due []event
		m.queue = slices.DeleteFunc(m.queue, func(e event) bool {
			if e.at.After(m.now) {
				return false
			}
			due = append(due, e)
			return true
		})
		for _, e := range due {
			e.do()
		}
		m.c.Tick(m.now)
		m.s.Tick(m.now)
	}
}

// send pushes n datagrams each way and returns how many copies left the client.
func (m *sim) send(n, size int) (copies, up, down int) {
	before := m.copies
	srv, cli := m.atSrv, m.atCli
	for range n {
		m.c.FromLocal(make([]byte, size), m.now)
		m.s.FromLocal(make([]byte, size), m.now)
		m.run(20 * time.Millisecond)
	}
	m.run(time.Second)
	return m.copies - before, m.atSrv - srv, m.atCli - cli
}

// traffic keeps small and large datagrams flowing for a while.
func (m *sim) traffic(d time.Duration) {
	for end := m.now.Add(d); m.now.Before(end); {
		m.c.FromLocal(make([]byte, 1200), m.now)
		m.c.FromLocal(make([]byte, 100), m.now)
		m.s.FromLocal(make([]byte, 1200), m.now)
		m.run(50 * time.Millisecond)
	}
}

const msec = time.Millisecond

// using is the names of the lead and the paths that share the second copy.
func (m *sim) using() []string {
	var got []string
	for _, p := range m.c.use {
		got = append(got, p.Name)
	}
	return got
}

// other is a connected path that is not the lead.
func (m *sim) other() *Path { return m.c.use[1] }

func TestSettlesOnAFastPath(t *testing.T) {
	m := newSim(t, 180*msec, 150*msec, 60*msec, 70*msec)
	m.traffic(8 * time.Minute)
	if got := m.c.lead.Name; got != "C" && got != "D" {
		t.Fatalf("lead is %s, want C or D", got)
	}
}

func TestSmallSentTwiceFewLargeToo(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(time.Minute)
	if copies, up, _ := m.send(100, 1200); copies != 105 || up != 105 {
		t.Fatalf("large: copies=%d delivered=%d, want 105 and 105", copies, up)
	}
	if copies, up, down := m.send(100, smallMax); copies != 200 || up != 200 || down != 200 {
		t.Fatalf("small: copies=%d up=%d down=%d, want 200 each", copies, up, down)
	}
}

func TestIdleLinkIsNearlySilent(t *testing.T) {
	var paths []time.Duration
	for range 20 {
		paths = append(paths, 60*msec)
	}
	m := newSim(t, paths...)
	m.run(time.Minute)
	before := m.packets
	m.run(5 * time.Minute)
	// the newcomer every 30 s, and now and then another drawn
	if n := m.packets - before; n > 150 {
		t.Fatalf("%d packets in 5 idle minutes with 20 paths", n)
	}
}

func TestScoreCountsDelayAndLoss(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(time.Minute)
	m.loss[0], m.loss[1] = 0.1, 0.1
	m.traffic(3 * time.Minute)
	for _, p := range m.paths {
		// a tenth lost each way is 19% in all, so about 0.81*65 + 0.19*1000
		if q := p.meter; q.loss < 0.12 || q.loss > 0.27 || q.score < 160 || q.score > 340 {
			t.Fatalf("%s: score %.0f, %.1f%% lost, want about 240 and 19%%", p.Name, q.score, q.loss*100)
		}
		if p.meter.rtt < 55 || p.meter.rtt > 95 {
			t.Fatalf("%s: round trip %.0f ms", p.Name, p.meter.rtt)
		}
	}
}

// loss on the way back, which only the server can see, counts too
func TestLossComingBackCounts(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(time.Minute)
	send := m.s.SendPeer
	m.s.SendPeer = func(d []byte, to netip.AddrPort) {
		if to.Addr().As4()[3] == 1 && d[0] == typeData && m.rng.Float64() < 0.3 {
			return
		}
		send(d, to)
	}
	m.traffic(2 * time.Minute)
	if m.c.lead != m.paths[1] {
		t.Fatalf("lead is %s, which loses much of what comes back (score %.0f)", m.c.lead.Name, m.c.lead.score())
	}
}

func TestLossyPathLosesTheLead(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(time.Minute)
	lossy := m.c.lead
	m.loss[lossy.id] = 0.3
	m.traffic(time.Minute)
	if m.c.lead == lossy {
		t.Fatalf("%s still leads with 30%% loss, score %.0f", lossy.Name, lossy.score())
	}
}

// two paths about as good as each other do not keep trading places
func TestLeadDoesNotFlap(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 75*msec)
	m.loss[0], m.loss[1], m.loss[2] = 0.005, 0.005, 0.005
	m.traffic(10 * time.Minute)
	if len(m.c.swaps) > 1 {
		t.Fatalf("changed lead %d times: %v", len(m.c.swaps), m.c.swaps)
	}
}

func TestDeadLeadIsLeftQuickly(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	m.traffic(5 * time.Second)
	dead := m.c.lead
	m.loss[dead.id] = 1
	m.traffic(4 * time.Second)
	if m.c.lead == dead {
		t.Fatalf("dead path %s still leads after 4 s", dead.Name)
	}
	if _, up, down := m.send(50, 100); up < 50 || down < 50 {
		t.Fatalf("data lost after switching: up=%d down=%d", up, down)
	}
}

// one that is not leading is let go, and another drawn
func TestDeadOtherIsReplaced(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec, 90*msec)
	m.run(8 * time.Second)
	dead := m.other()
	m.loss[dead.id] = 1
	m.traffic(20 * time.Second)
	if dead.connected {
		t.Fatalf("%s still connected after 20 s of silence", dead.Name)
	}
	if n := len(m.open); n != 3 {
		t.Fatalf("%d connected, want 3", n)
	}
}

// with nothing but WireGuard's keepalive, a dead path is still found
func TestDeadPathIsFoundWhenQuiet(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	dead := m.c.lead
	m.loss[dead.id] = 1
	for range 2 {
		m.c.FromLocal(make([]byte, 32), m.now)
		m.run(15 * time.Second)
	}
	if m.c.lead == dead {
		t.Fatalf("dead path %s still leads", dead.Name)
	}
}

// one lost keepalive must not make a good path look dead
func TestOneLostPacketIsNotDeath(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	before := len(m.c.swaps)
	for _, p := range m.c.use {
		m.loss[p.id] = 1
	}
	m.c.FromLocal(make([]byte, 32), m.now)
	m.run(500 * msec)
	m.loss = make([]float64, 3)
	m.run(20 * time.Second)
	if len(m.c.swaps) != before {
		t.Fatalf("swapped after a single loss: %v", m.c.swaps[before:])
	}
}

func TestUnconnectedPathIsNotCountedAsLossy(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	up := false
	m.paths[1].Ready = func() bool { return up }
	m.run(5 * time.Second)
	up = true
	m.run(10 * time.Second)
	if loss := m.c.Status().Paths[1].Loss; loss != 0 {
		t.Fatalf("path that connected late shows %.0f%% lost", loss)
	}
}

func TestSinglePathWorks(t *testing.T) {
	m := newSim(t, 60*msec)
	m.run(30 * time.Second)
	if _, up, down := m.send(20, 100); up != 20 || down != 20 {
		t.Fatalf("up=%d down=%d, want 20", up, down)
	}
}

func TestRestartedClientIsFollowed(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.traffic(30 * time.Second)
	for _, p := range m.paths {
		p.connected, p.since = false, time.Time{}
		p.meter, p.noted, p.nextProbe = meter{}, time.Time{}, time.Time{}
	}
	c, _ := NewClient([]byte("test key"), m.paths, m.now)
	c.Deliver = func([]byte) { m.atCli++ }
	m.c = c
	m.traffic(10 * time.Second)
	if _, up, down := m.send(20, 100); up < 20 || down < 20 {
		t.Fatalf("up=%d down=%d after restart", up, down)
	}
	for _, p := range c.use {
		if p.meter.loss > 0.01 {
			t.Fatalf("%s shows %.0f%% lost after a restart", p.Name, p.meter.loss*100)
		}
	}
}

// every datagram must arrive while the set of paths is being changed
func (m *sim) changePaths(t *testing.T, next []*Path) {
	t.Helper()
	m.c.SetPaths(next, m.now)
	srv, cli, n := m.atSrv, m.atCli, 0
	for range 300 {
		m.c.FromLocal(make([]byte, 100), m.now)
		m.s.FromLocal(make([]byte, 100), m.now)
		m.run(50 * msec)
		n++
	}
	m.run(time.Second)
	// two copies of each go out, and WireGuard would drop the second
	if up, down := m.atSrv-srv, m.atCli-cli; up < n || down < n {
		t.Fatalf("lost datagrams while changing paths: up=%d down=%d of %d", up, down, n)
	}
}

func TestRemovingAPathInUseLosesNothing(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec, 100*msec)
	m.run(40 * time.Second)
	gone := m.c.lead
	var next []*Path
	for _, p := range m.paths {
		if p != gone {
			next = append(next, p)
		}
	}
	m.changePaths(t, next)
	if m.c.lead == gone || !slices.Equal(m.dropped, []string{gone.Name}) {
		t.Fatalf("removed path %s: still leads=%v, dropped=%v", gone.Name, m.c.lead == gone, m.dropped)
	}
}

func TestReplacingEveryPathLosesNothing(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(40 * time.Second)
	next := []*Path{m.newPath(80 * msec), m.newPath(90 * msec), m.newPath(50 * msec)}
	m.paths = append(m.paths, next...)
	m.changePaths(t, next)
	if got := m.using(); slices.Contains(got, "A") || slices.Contains(got, "B") {
		t.Fatalf("still on old paths: %v", got)
	}
	slices.Sort(m.dropped)
	if !slices.Equal(m.dropped, []string{"A", "B"}) {
		t.Fatalf("dropped = %v", m.dropped)
	}
}

// a better node that appears later gets measured and taken up
func TestAddedPathIsTakenUp(t *testing.T) {
	m := newSim(t, 150*msec, 160*msec)
	m.run(40 * time.Second)
	fast := m.newPath(40 * msec)
	m.paths = append(m.paths, fast)
	m.c.SetPaths(m.paths, m.now)
	m.traffic(3 * time.Minute)
	if m.c.lead != fast {
		t.Fatalf("not using the new, much faster path: %v", m.using())
	}
}

func TestOnePathGainsASecond(t *testing.T) {
	m := newSim(t, 60*msec)
	m.run(30 * time.Second)
	m.paths = append(m.paths, m.newPath(70*msec))
	m.c.SetPaths(m.paths, m.now)
	m.run(5 * time.Second)
	if got := m.using(); !slices.Equal(got, []string{"A", "B", "B"}) {
		t.Fatalf("using %v", got)
	}
}

// however long the list, only a few paths are connected
func TestOnlyAFewAreConnected(t *testing.T) {
	var delays []time.Duration
	for range 50 {
		delays = append(delays, 60*msec)
	}
	m := newSim(t, delays...)
	seen := map[string]bool{}
	for range 3600 {
		m.traffic(time.Second)
		if n := len(m.open); n > 3 {
			t.Fatalf("%d paths connected", n)
		}
		for name := range m.open {
			seen[name] = true
		}
	}
	if n := len(m.open); n != 3 {
		t.Fatalf("only %d paths connected", n)
	}
	// drawn at random, but everyone gets a turn
	if len(seen) != len(delays) {
		t.Fatalf("only %d of %d paths were ever tried in an hour", len(seen), len(delays))
	}
	if m.stray != 0 {
		t.Fatalf("%d datagrams sent on paths that were not connected", m.stray)
	}
}

// a much better node far down the list gets its turn and is taken up
func TestGoodPathIsFoundByTakingTurns(t *testing.T) {
	var delays []time.Duration
	for range 20 {
		delays = append(delays, 150*msec)
	}
	delays[15] = 40 * msec
	m := newSim(t, delays...)
	m.traffic(25 * time.Minute)
	if m.c.lead != m.paths[15] {
		t.Fatalf("not using the fast path: %v", m.using())
	}
}

// nodes that do not answer are passed over at once, not one a minute
func TestDeadNodesArePassedOver(t *testing.T) {
	var delays []time.Duration
	for range 30 {
		delays = append(delays, 60*msec)
	}
	m := newSim(t, delays...)
	for i := range 25 {
		m.loss[i] = 1
	}
	m.run(2 * time.Minute)
	if m.loss[m.c.lead.id] == 1 {
		t.Fatalf("still on a dead path after two minutes: %v", m.using())
	}
}

// it uses the first two straight away and soon has a newcomer
func TestStartsWithTheFirstTwo(t *testing.T) {
	var delays []time.Duration
	for range 20 {
		delays = append(delays, 60*msec)
	}
	m := newSim(t, delays...)
	m.run(time.Second)
	if _, up, down := m.send(10, 100); up < 10 || down < 10 {
		t.Fatalf("not usable at once: up=%d down=%d", up, down)
	}
	m.run(30 * time.Second)
	if n := len(m.open); n != 3 {
		t.Fatalf("%d connected after half a minute, want 3", n)
	}
}

// if the first two are dead there is no waiting around
func TestDeadStartIsLeftQuickly(t *testing.T) {
	m := newSim(t, 60*msec, 60*msec, 70*msec, 80*msec)
	m.loss[0], m.loss[1] = 1, 1
	m.traffic(8 * time.Second)
	if _, up, down := m.send(20, 100); up < 20 || down < 20 {
		t.Fatalf("up=%d down=%d, using %v", up, down, m.using())
	}
}

// the second copy goes to the other two in turn, both ways
func TestTheOthersTakeTurns(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(8 * time.Second)
	lead, a, b := m.c.use[0], m.c.use[1], m.c.use[2]
	if a == lead || b == lead || a == b {
		t.Fatalf("using %v", m.using())
	}
	if want := [3]byte{lead.id, a.id, b.id}; m.s.use != want {
		t.Fatalf("server sends on %v, want %v", m.s.use, want)
	}
	got := map[byte]int{}
	send := m.s.SendPeer
	m.s.SendPeer = func(d []byte, to netip.AddrPort) {
		if d[0] != typeNote {
			got[d[1]]++
		}
		send(d, to)
	}
	if _, up, down := m.send(40, 100); up != 80 || down != 80 {
		t.Fatalf("up=%d down=%d, want two copies of each", up, down)
	}
	if got[lead.id] != 40 || got[a.id] != 20 || got[b.id] != 20 {
		t.Fatalf("server's copies by path: %v", got)
	}
}

// with nothing but large datagrams, the few that go twice are enough to judge a
// newcomer
func TestUploadAloneStillJudges(t *testing.T) {
	m := newSim(t, 150*msec, 160*msec, 40*msec)
	for range 3 * 60 * 20 {
		m.c.FromLocal(make([]byte, 1200), m.now)
		m.run(50 * msec)
	}
	if m.c.lead != m.paths[2] {
		t.Fatalf("not using the fast path: %v", m.using())
	}
}

// with nothing to send, the newcomer is left where it is rather than probed hard
func TestIdleDoesNotHurryThroughNodes(t *testing.T) {
	var delays []time.Duration
	for range 50 {
		delays = append(delays, 60*msec)
	}
	m := newSim(t, delays...)
	seen := map[string]bool{}
	for range 600 {
		m.run(time.Second)
		for name := range m.open {
			seen[name] = true
		}
	}
	if len(seen) > 8 {
		t.Fatalf("%d nodes connected in 10 idle minutes", len(seen))
	}
}

func TestPacketFormat(t *testing.T) {
	a, b := codec{[]byte("a")}, codec{[]byte("b")}
	if got := a.pack(3, 7, nil, []byte("hi")); len(got) != 4+2 {
		t.Fatalf("a data packet adds %d bytes, want 4", len(got)-2)
	}
	n := &note{flags: flagReceipt, paths: [3]byte{1, 2, 8}, epoch: 3, receipt: receipt{4, 5, 6, 7}}
	pkt := a.pack(3, 7, n, []byte("hi"))
	h, got, data, ok := a.unpack(pkt)
	if !ok || h != (header{typeDataNote, 3, 7}) || *got != *n || string(data) != "hi" {
		t.Fatalf("round trip: %v %v %q %v", h, got, data, ok)
	}
	if _, _, _, ok := b.unpack(pkt); ok {
		t.Fatal("accepted a note signed with another key")
	}
	pkt[1] = 4 // moving a note to another path must break its signature
	if _, _, _, ok := a.unpack(pkt); ok {
		t.Fatal("accepted an altered header")
	}
}

// unsigned data must not be able to redirect what the server sends
func TestDataCannotMoveAPath(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(30 * time.Second)
	id := m.c.lead.id
	was := m.s.paths[id].addr
	m.s.FromPeer(m.s.codec.pack(id, 1, nil, []byte("x")), netip.MustParseAddrPort("192.0.2.66:6666"), m.now)
	if m.s.paths[id].addr != was {
		t.Fatalf("address moved to %s", m.s.paths[id].addr)
	}
}
