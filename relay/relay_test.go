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
	now    time.Time
	c      *Client
	s      *Server
	paths  []*Path
	delay  []time.Duration
	loss   []float64
	queue  []event
	rng    *rand.Rand
	atSrv  int // datagrams delivered to the server's WireGuard
	atCli  int
	copies map[int]int // data copies sent per path
}

type event struct {
	at time.Time
	do func()
}

func newSim(t *testing.T, delays ...time.Duration) *sim {
	m := &sim{now: time.Unix(1_800_000_000, 0), delay: delays, loss: make([]float64, len(delays)),
		rng: rand.New(rand.NewSource(1)), copies: map[int]int{}}
	key := []byte("test key")
	m.s = NewServer(key)
	for i := range delays {
		p := &Path{Name: string(rune('A' + i)), Entry: string(rune('A' + i))}
		addr := netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 0, 0, byte(i + 1)}), 1000)
		p.Send = func(d []byte) {
			if len(d) > headerLen {
				m.copies[i]++
			}
			m.carry(i, func() { m.s.FromPeer(d, addr, m.now) })
		}
		m.paths = append(m.paths, p)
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

func (m *sim) carry(i int, do func()) {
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
func (m *sim) send(n, size int) (copies int, up, down int) {
	before := m.c.upCopies
	srv, cli := m.atSrv, m.atCli
	for range n {
		m.c.FromLocal(make([]byte, size), m.now)
		m.s.FromLocal(make([]byte, size))
		m.run(20 * time.Millisecond)
	}
	m.run(time.Second)
	return int(m.c.upCopies - before), m.atSrv - srv, m.atCli - cli
}

const msec = time.Millisecond

func TestPicksTwoFastestPaths(t *testing.T) {
	m := newSim(t, 180*msec, 150*msec, 60*msec, 70*msec)
	m.run(40 * time.Second)
	st := m.c.Status()
	got := []string{st.Primary, st.Secondary}
	slices.Sort(got)
	if !slices.Equal(got, []string{"C", "D"}) {
		t.Fatalf("active = %v, want C and D", got)
	}
}

func TestCleanLinkSendsLargeOnceAndSmallTwice(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(2 * time.Minute)
	if m.c.Mirroring() {
		t.Fatal("still mirroring on a clean link")
	}
	if copies, up, _ := m.send(100, 1200); copies != 100 || up != 100 {
		t.Fatalf("large: copies=%d delivered=%d, want 100 and 100", copies, up)
	}
	if copies, up, down := m.send(100, 100); copies != 200 || up != 200 || down != 200 {
		t.Fatalf("small: copies=%d up=%d down=%d, want 200 each", copies, up, down)
	}
}

func TestLossOnPrimaryStartsMirroringThenRecovers(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec)
	m.run(2 * time.Minute)
	m.loss[0] = 0.3
	m.run(15 * time.Second)
	if !m.c.Mirroring() {
		t.Fatal("not mirroring with 30% loss on the primary")
	}
	_, up, down := m.send(200, 1200)
	if up < 200 || down < 200 {
		t.Fatalf("lost data despite a clean second path: up=%d down=%d", up, down)
	}
	m.loss[0] = 0
	m.run(5 * time.Minute)
	if m.c.Mirroring() {
		t.Fatal("mirroring did not stop after the link healed")
	}
}

func TestDeadPathIsReplacedQuickly(t *testing.T) {
	m := newSim(t, 60*msec, 70*msec, 90*msec)
	m.run(40 * time.Second)
	dead := m.c.primary
	m.loss[dead.id] = 1
	m.run(5 * time.Second)
	if m.c.isActive(dead) {
		t.Fatalf("dead path %s still active", dead.Name)
	}
	if _, up, down := m.send(50, 100); up < 50 || down < 50 {
		t.Fatalf("data lost after swap: up=%d down=%d", up, down)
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

func TestRejectsWrongKey(t *testing.T) {
	a, b := codec{[]byte("a")}, codec{[]byte("b")}
	pkt := a.pack(header{kind: kindData}, []byte("hi"))
	if _, _, ok := b.unpack(pkt); ok {
		t.Fatal("accepted a packet signed with another key")
	}
	if _, body, ok := a.unpack(pkt); !ok || string(body) != "hi" {
		t.Fatal("round trip failed")
	}
}
