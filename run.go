package main

// The running tunnel: moves packets between WireGuard, the relay and the network.
// The relay is not safe for concurrent use, so each side guards it with one lock.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/wangzexi/aline/proxy"
	"github.com/wangzexi/aline/relay"
)

func cmdRun([]string) error {
	if err := needRoot(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		c, nodes, data, err := loadConfig(configPath)
		if err != nil {
			return fmt.Errorf("%s: %w", configPath, err)
		}
		if c.isServer() {
			return serve(ctx, c)
		}
		// connect returns without error when stopped, or when the config changed
		if err := connect(ctx, c, nodes, data); err != nil || ctx.Err() != nil {
			return err
		}
		log.Printf("%s changed, reconnecting", configPath)
	}
}

// read calls fn with each datagram until the socket is closed. The slice is
// reused, so fn must be done with it when it returns.
func read(conn *net.UDPConn, fn func([]byte, netip.AddrPort)) {
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		switch {
		case errors.Is(err, net.ErrClosed):
			return
		case err != nil:
			time.Sleep(10 * time.Millisecond)
		default:
			fn(buf[:n], from)
		}
	}
}

// every calls fn at each interval until ctx ends.
func every(ctx context.Context, interval time.Duration, fn func(time.Time)) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			fn(now)
		}
	}
}

func locked(mu *sync.Mutex, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	fn()
}

func serve(ctx context.Context, c Config) error {
	wgPort, err := setupInterface(c, nil)
	if err != nil {
		return err
	}
	defer removeInterface(c)
	public, err := net.ListenUDP("udp4", &net.UDPAddr{Port: c.Listen})
	if err != nil {
		return err
	}
	defer public.Close()
	_ = public.SetReadBuffer(4 << 20)
	wg, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: wgPort})
	if err != nil {
		return err
	}
	defer wg.Close()

	var mu sync.Mutex
	_, _, relayKey := c.keys()
	s := relay.NewServer(relayKey)
	s.SendPeer = func(d []byte, to netip.AddrPort) { _, _ = public.WriteToUDPAddrPort(d, to) }
	s.Deliver = func(d []byte) { _, _ = wg.Write(d) }
	s.OnLimit = func(bits float64) { shape(c.Interface, bits) }
	go read(public, func(d []byte, from netip.AddrPort) {
		locked(&mu, func() { s.FromPeer(d, from, time.Now()) })
	})
	go read(wg, func(d []byte, _ netip.AddrPort) {
		locked(&mu, func() { s.FromLocal(d, time.Now()) })
	})
	log.Printf("server ready on udp port %d, tunnel address %s", c.Listen, c.address())
	every(ctx, 100*time.Millisecond, func(now time.Time) {
		locked(&mu, func() { s.Tick(now) })
	})
	return nil
}

func connect(ctx context.Context, c Config, nodes []proxy.Node, data []byte) error {
	ctx, reconnect := context.WithCancel(ctx)
	defer reconnect()
	local, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer local.Close()
	if _, err := setupInterface(c, local.LocalAddr().(*net.UDPAddr)); err != nil {
		return err
	}
	defer removeInterface(c)
	var dialer *proxy.Dialer
	if len(nodes) > 0 {
		if dialer, err = proxy.NewDialer(ctx, nodes); err != nil {
			return err
		}
		defer dialer.Close()
	}

	// one path straight to the server, and one through each node
	var links []*link
	var paths []*relay.Path
	add := func(name, entry string, dial dialFunc) {
		l := newLink(dial)
		links = append(links, l)
		paths = append(paths, &relay.Path{Name: name, Entry: entry, Send: l.send, Ready: l.connected.Load})
	}
	add("direct", "direct", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", c.Server)
	})
	for i, n := range nodes {
		add(n.Name, entryAddress(n.Host), func(ctx context.Context) (net.Conn, error) {
			return dialer.DialUDP(ctx, i, c.Server)
		})
	}

	_, _, relayKey := c.keys()
	client, err := relay.NewClient(relayKey, paths, time.Now())
	if err != nil {
		return err
	}
	var mu sync.Mutex
	var wgAddr netip.AddrPort // learned from WireGuard's first packet
	client.Deliver = func(d []byte) {
		if wgAddr.IsValid() {
			_, _ = local.WriteToUDPAddrPort(d, wgAddr)
		}
	}
	client.OnLimit = func(bits float64) { shape(c.Interface, bits) }
	client.Logf = log.Printf
	for i, l := range links {
		go l.run(ctx, func(d []byte) {
			locked(&mu, func() { client.FromPath(paths[i], d, time.Now()) })
		})
	}
	go read(local, func(d []byte, from netip.AddrPort) {
		locked(&mu, func() {
			wgAddr = from
			client.FromLocal(d, time.Now())
		})
	})
	go func() {
		if watchConfig(ctx, data, c, nodes) {
			reconnect()
		}
	}()

	log.Printf("client ready, %d paths (%d nodes + direct), tunnel address %s", len(paths), len(nodes), c.address())
	defer os.Remove(c.statusPath())
	var nextStatus time.Time
	every(ctx, 20*time.Millisecond, func(now time.Time) {
		locked(&mu, func() {
			client.Tick(now)
			if now.After(nextStatus) {
				nextStatus = now.Add(2 * time.Second)
				writeStatus(c.statusPath(), client.Status())
			}
		})
	})
	return nil
}

// entryAddress is what paths through the same front door have in common.
func entryAddress(host string) string {
	if ips, err := net.LookupHost(host); err == nil {
		slices.Sort(ips)
		return ips[0]
	}
	return host
}
