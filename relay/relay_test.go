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
	p := &Path{Name: name, Entry: name,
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

func (m *sim) using() []string {
	st := m.c.Status()
	got := []string{st.Primary, st.Secondary}
	slices.Sort(got)
	return got
}

func TestPicksTwoFastestPaths(t *testing.T) {
	m := newSim(t, 180*msec, 150*msec, 60*msec, 70*msec)
	m.run(5 * time.Minute) // it starts with any two and trades up one at a time
	if got := m.using(); !slices.Equal(got, []string{"C", "D"}) {
		t.Fatalf("active = %v, want C and D", got)
	}
}

func TestSmallSentTwiceLargeOnce(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(time.Minute)
	if copies, up, _ := m.send(100, 1200); copies != 100 || up != 100 {
		t.Fatalf("large: copies=%d delivered=%d, want 100 and 100", copies, up)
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
	// the 2 spares every 30 s, and 2 others tried every minute
	if n := m.packets - before; n > 150 {
		t.Fatalf("%d packets in 5 idle minutes with 20 paths", n)
	}
}

func TestReceiptsMeasureDelayAndLoss(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(time.Minute)
	m.loss[m.c.active[0].id], m.loss[m.c.active[1].id] = 0.1, 0.1
	for _, p := range m.paths {
		p.meter.samples = nil
	}
	m.traffic(30 * time.Second)
	for _, p := range m.c.active {
		rtts, bad := p.quality()
		if len(rtts) < 20 || bad < 0.06 || bad > 0.15 {
			t.Fatalf("%s: %d receipts, %.1f%% bad, want about 10%%", p.Name, len(rtts), bad*100)
		}
		if mid := rtts[len(rtts)/2]; mid < 55*msec || mid > 90*msec {
			t.Fatalf("%s: round trip %s", p.Name, mid)
		}
	}
}

func TestLossyPathLosesTheLead(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(time.Minute)
	lossy := m.c.active[0]
	m.loss[lossy.id] = 0.3
	m.traffic(20 * time.Second)
	if m.c.active[0] == lossy {
		t.Fatalf("%s still carries the large datagrams with 30%% loss", lossy.Name)
	}
	// and eventually it is dropped altogether
	m.traffic(3 * time.Minute)
	if m.c.isActive(lossy) {
		t.Fatalf("%s still in use after minutes of 30%% loss", lossy.Name)
	}
}

func TestDeadPathIsReplacedQuickly(t *testing.T) {
	for i := range 2 {
		m := newSim(t, 60*msec, 70*msec, 90*msec)
		m.run(40 * time.Second)
		m.traffic(5 * time.Second)
		dead := m.c.active[i]
		m.loss[dead.id] = 1
		m.traffic(6 * time.Second)
		if m.c.isActive(dead) {
			t.Fatalf("dead path %s (slot %d) still active", dead.Name, i)
		}
		if _, up, down := m.send(50, 100); up < 50 || down < 50 {
			t.Fatalf("data lost after swap: up=%d down=%d", up, down)
		}
	}
}

// with nothing but WireGuard's keepalive, a dead path is still found
func TestDeadPathIsFoundWhenQuiet(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	dead := m.c.active[0]
	m.loss[dead.id] = 1
	for range 2 {
		m.c.FromLocal(make([]byte, 32), m.now)
		m.run(15 * time.Second)
	}
	if m.c.isActive(dead) {
		t.Fatalf("dead path %s still active", dead.Name)
	}
}

// one lost keepalive must not make a good path look dead
func TestOneLostPacketIsNotDeath(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	before := len(m.c.swaps)
	for _, p := range m.c.active {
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
	if bad := m.c.Status().Paths[1].Bad; bad != 0 {
		t.Fatalf("path that connected late shows %.0f%% bad", bad)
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
		p.connected, p.trial, p.since = false, false, time.Time{}
		p.meter, p.noted, p.nextProbe = meter{}, time.Time{}, time.Time{}
	}
	c, _ := NewClient([]byte("test key"), m.paths, m.now)
	c.Deliver = func([]byte) { m.atCli++ }
	m.c = c
	m.traffic(10 * time.Second)
	if _, up, down := m.send(20, 100); up < 20 || down < 20 {
		t.Fatalf("up=%d down=%d after restart", up, down)
	}
	for _, p := range c.active {
		if _, bad := p.quality(); bad > 0.01 {
			t.Fatalf("%s shows %.0f%% bad after a restart", p.Name, bad*100)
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
	gone := m.c.active[0]
	var next []*Path
	for _, p := range m.paths {
		if p != gone {
			next = append(next, p)
		}
	}
	m.changePaths(t, next)
	if m.c.isActive(gone) || !slices.Equal(m.dropped, []string{gone.Name}) {
		t.Fatalf("removed path %s: still active=%v, dropped=%v", gone.Name, m.c.isActive(gone), m.dropped)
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
	if !m.c.isActive(fast) {
		t.Fatalf("not using the new, much faster path: %v", m.using())
	}
}

func TestOnePathGainsASecond(t *testing.T) {
	m := newSim(t, 60*msec)
	m.run(30 * time.Second)
	m.paths = append(m.paths, m.newPath(70*msec))
	m.c.SetPaths(m.paths, m.now)
	m.run(5 * time.Second)
	if got := m.using(); !slices.Equal(got, []string{"A", "B"}) {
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
	for range 1800 {
		m.run(time.Second)
		if n := len(m.open); n > 2+spareCount+drawCount {
			t.Fatalf("%d paths connected at %s", n, m.now.Sub(m.c.start))
		}
		for name := range m.open {
			seen[name] = true
		}
	}
	if n := len(m.open); n < 2+spareCount {
		t.Fatalf("only %d paths connected", n)
	}
	// drawn at random, but everyone gets a turn
	if len(seen) != len(delays) {
		t.Fatalf("only %d of %d paths were ever tried in half an hour", len(seen), len(delays))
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
	m.run(20 * time.Minute)
	if !m.c.isActive(m.paths[15]) {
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
	for _, p := range m.c.active {
		if m.loss[p.id] == 1 {
			t.Fatalf("still on a dead path after two minutes: %v", m.using())
		}
	}
}

// it uses the first two straight away and soon has its spares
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
	if n := len(m.open); n != 2+spareCount {
		t.Fatalf("%d connected after half a minute, want %d", n, 2+spareCount)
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

func TestPacketFormat(t *testing.T) {
	a, b := codec{[]byte("a")}, codec{[]byte("b")}
	if got := a.pack(3, 7, nil, []byte("hi")); len(got) != 4+2 {
		t.Fatalf("a data packet adds %d bytes, want 4", len(got)-2)
	}
	n := &note{flags: flagReceipt, primary: 1, secondary: 2, epoch: 3, receipt: receipt{4, 5, 6, 7}}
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
	id := m.c.active[0].id
	was := m.s.paths[id].addr
	m.s.FromPeer(m.s.codec.pack(id, 1, nil, []byte("x")), netip.MustParseAddrPort("192.0.2.66:6666"), m.now)
	if m.s.paths[id].addr != was {
		t.Fatalf("address moved to %s", m.s.paths[id].addr)
	}
}
