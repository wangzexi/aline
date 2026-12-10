package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wangzexi/aline/proxy"
	"github.com/wangzexi/aline/relay"
	"golang.zx2c4.com/wireguard/wgctrl"
)

const (
	keepaliveInterval = 15 * time.Second
	nodeCheckEvery    = 5 * time.Second
)

var errNodesChanged = errors.New("node file changed")

type packet struct {
	path *relay.Path // nil: from the local WireGuard
	data []byte
}

func run(ctx context.Context, c Config) error {
	defer removeInterface(c)
	if c.Role == "server" {
		return runServer(ctx, c)
	}
	for {
		err := runClient(ctx, c)
		if !errors.Is(err, errNodesChanged) {
			return err
		}
		log.Printf("%s changed, reconnecting with the new nodes", c.Nodes)
	}
}

// read pumps datagrams from a socket into fn until the socket is closed.
func read(conn *net.UDPConn, fn func([]byte, netip.AddrPort)) {
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		fn(slices.Clone(buf[:n]), from)
	}
}

func runServer(ctx context.Context, c Config) error {
	wgPort, err := setupInterface(c, nil)
	if err != nil {
		return err
	}
	shape(c.Interface, c.Rate)
	pub, err := net.ListenUDP("udp4", &net.UDPAddr{Port: c.Listen})
	if err != nil {
		return err
	}
	defer pub.Close()
	_ = pub.SetReadBuffer(4 << 20)
	wg, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: wgPort})
	if err != nil {
		return err
	}
	defer wg.Close()
	if err := sharePort(c, true); err != nil {
		return err
	}

	s := relay.NewServer([]byte(c.RelayKey))
	s.SendPeer = func(d []byte, to netip.AddrPort) { _, _ = pub.WriteToUDPAddrPort(d, to) }
	s.Deliver = func(d []byte) { _, _ = wg.Write(d) }

	type in struct {
		data  []byte
		from  netip.AddrPort
		local bool
	}
	events := make(chan in, 1024)
	go read(pub, func(d []byte, from netip.AddrPort) { events <- in{data: d, from: from} })
	go read(wg, func(d []byte, _ netip.AddrPort) { events <- in{data: d, local: true} })
	log.Printf("server ready on udp port %d, tunnel address %s", c.Listen, c.Address)
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-events:
			if e.local {
				s.FromLocal(e.data)
			} else {
				s.FromPeer(e.data, e.from)
			}
		}
	}
}

// loadNodes reads the node file. It returns the good nodes even if some line is bad.
func loadNodes(file string) ([]proxy.Node, []byte, error) {
	if file == "" {
		return nil, nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := proxy.ParseNodes(data)
	return nodes, data, err
}

// checkNodes makes sure sing-box accepts the nodes.
func checkNodes(ctx context.Context, nodes []proxy.Node) error {
	if len(nodes) == 0 {
		return nil
	}
	d, err := proxy.NewDialer(ctx, nodes)
	if err != nil {
		return err
	}
	return d.Close()
}

func nodeKeys(nodes []proxy.Node) string {
	var s []string
	for _, n := range nodes {
		s = append(s, n.Key())
	}
	slices.Sort(s)
	return strings.Join(s, "\n")
}

// watchNodes returns once the file holds a different, usable list of nodes.
// A file that is missing or has a mistake in it is left alone: the old list stays.
func watchNodes(ctx context.Context, file string, seen []byte, current []proxy.Node) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(nodeCheckEvery):
		}
		nodes, data, err := loadNodes(file)
		if data == nil || bytes.Equal(data, seen) {
			continue
		}
		seen = data
		if err == nil {
			err = checkNodes(ctx, nodes)
		}
		if err != nil {
			log.Printf("%s changed but has a problem, keeping the old nodes: %v", file, err)
			continue
		}
		if nodeKeys(nodes) != nodeKeys(current) {
			return true
		}
	}
}

// carry keeps one path's connection open, redialing when it breaks or goes silent.
func carry(ctx context.Context, dial func(context.Context) (net.Conn, error), connected *atomic.Bool, out <-chan []byte, in func([]byte)) {
	for ctx.Err() == nil {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, err := dial(dctx)
		cancel()
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			continue
		}
		for len(out) > 0 { // anything queued while dialing is stale
			<-out
		}
		heard := make(chan struct{}, 1)
		broken := make(chan struct{})
		go func() {
			defer close(broken)
			buf := make([]byte, 65535)
			for {
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				select {
				case heard <- struct{}{}:
				default:
				}
				in(slices.Clone(buf[:n]))
			}
		}()
		connected.Store(true)
		silence := time.NewTimer(20 * time.Second) // probes are answered every few seconds
	open:
		for {
			select {
			case <-ctx.Done():
				break open
			case <-broken:
				break open
			case <-silence.C:
				break open
			case <-heard:
				silence.Reset(20 * time.Second)
			case d := <-out:
				_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
				if _, err := conn.Write(d); err != nil {
					break open
				}
			}
		}
		silence.Stop()
		conn.Close()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func runClient(ctx context.Context, c Config) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	nodes, seen, err := loadNodes(c.Nodes)
	if err != nil {
		log.Printf("node file: %v", err)
	}
	local, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer local.Close()
	if _, err := setupInterface(c, local.LocalAddr().(*net.UDPAddr)); err != nil {
		return err
	}

	var dialer *proxy.Dialer
	if len(nodes) > 0 {
		if dialer, err = proxy.NewDialer(ctx, nodes); err != nil {
			return err
		}
		defer dialer.Close()
	}

	events := make(chan packet, 1024)
	var paths []*relay.Path
	add := func(name, entry string, dial func(context.Context) (net.Conn, error)) {
		out := make(chan []byte, 256)
		connected := new(atomic.Bool)
		p := &relay.Path{Name: name, Entry: entry, Ready: connected.Load, Send: func(d []byte) {
			select {
			case out <- d:
			default: // a stuck path must not block the others
			}
		}}
		paths = append(paths, p)
		go carry(ctx, dial, connected, out, func(d []byte) {
			select {
			case events <- packet{p, d}:
			case <-ctx.Done():
			}
		})
	}
	add("direct", "direct", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", c.Server)
	})
	for i, n := range nodes {
		// nodes behind one entry address fail together
		entry := n.Host
		if ips, err := net.LookupHost(n.Host); err == nil {
			slices.Sort(ips)
			entry = ips[0]
		}
		add(n.Name, entry, func(ctx context.Context) (net.Conn, error) { return dialer.DialUDP(ctx, i, c.Server) })
	}

	client, err := relay.NewClient([]byte(c.RelayKey), paths, time.Now())
	if err != nil {
		return err
	}
	var wgAddr netip.AddrPort
	client.Deliver = func(d []byte) {
		if wgAddr.IsValid() {
			_, _ = local.WriteToUDPAddrPort(d, wgAddr)
		}
	}
	client.Logf = log.Printf
	// two copies share the uplink, so mirroring leaves room for a third of it
	rate := map[bool]float64{true: c.Rate * 0.33, false: c.Rate * 0.58}
	client.OnMirror = func(on bool) { shape(c.Interface, rate[on]) }
	shape(c.Interface, rate[client.Mirroring()])

	type localPacket struct {
		data []byte
		from netip.AddrPort
	}
	fromWG := make(chan localPacket, 1024)
	go read(local, func(d []byte, from netip.AddrPort) {
		select {
		case fromWG <- localPacket{d, from}:
		case <-ctx.Done():
		}
	})

	changed := make(chan struct{})
	if c.Nodes != "" {
		go func() {
			if watchNodes(ctx, c.Nodes, seen, nodes) {
				close(changed)
			}
		}()
	}

	log.Printf("client ready, %d paths (%d nodes + direct), tunnel address %s", len(paths), len(nodes), c.Address)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var nextStatus time.Time
	defer os.Remove(c.statusPath())
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
			return errNodesChanged
		case e := <-events:
			client.FromPath(e.path, e.data, time.Now())
		case e := <-fromWG:
			wgAddr = e.from
			client.FromLocal(e.data, time.Now())
		case now := <-tick.C:
			client.Tick(now)
			if now.After(nextStatus) {
				nextStatus = now.Add(2 * time.Second)
				writeStatus(c.statusPath(), client.Status())
			}
		}
	}
}

func writeStatus(path string, s relay.Status) {
	b, err := json.Marshal(s)
	if err == nil && os.WriteFile(path+".tmp", b, 0o644) == nil {
		_ = os.Rename(path+".tmp", path)
	}
}

// lastHandshake is how long ago the other end was last heard from.
func lastHandshake(iface string) (time.Duration, bool) {
	wg, err := wgctrl.New()
	if err != nil {
		return 0, false
	}
	defer wg.Close()
	dev, err := wg.Device(iface)
	if err != nil || len(dev.Peers) == 0 || dev.Peers[0].LastHandshakeTime.IsZero() {
		return 0, false
	}
	return time.Since(dev.Peers[0].LastHandshakeTime), true
}
