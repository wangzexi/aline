package main

// The paths: one straight to the server, and one through each proxy node.

import (
	"context"
	"net"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/wangzexi/aline/proxy"
	"github.com/wangzexi/aline/relay"
)

// pathSet makes paths for a list of nodes and keeps those whose node stays, so
// that the list can change while the tunnel runs.
type pathSet struct {
	ctx     context.Context
	server  string
	receive func(*relay.Path, []byte)

	direct *relay.Path
	nodes  map[string]*relay.Path // by the node's key
}

func newPathSet(ctx context.Context, server string, receive func(*relay.Path, []byte)) *pathSet {
	s := &pathSet{ctx: ctx, server: server, receive: receive, nodes: map[string]*relay.Path{}}
	s.direct = s.start("direct", "direct", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", server)
	}, func() {})
	return s
}

// start opens a path and keeps it open until its Close is called.
func (s *pathSet) start(name, entry string, dial dialFunc, closed func()) *relay.Path {
	ctx, cancel := context.WithCancel(s.ctx)
	l := newLink(dial)
	p := &relay.Path{Name: name, Entry: entry, Send: l.send, Ready: l.connected.Load, Close: func() {
		cancel()
		closed()
	}}
	go l.run(ctx, func(d []byte) { s.receive(p, d) })
	return p
}

// update returns the paths for nodes. Nodes seen before keep their path; the new
// ones share a sing-box of their own, which stops when the last of them is gone.
func (s *pathSet) update(nodes []proxy.Node) ([]*relay.Path, error) {
	var added []proxy.Node
	wanted := map[string]bool{}
	for _, n := range nodes {
		if !wanted[n.Key()] && s.nodes[n.Key()] == nil {
			added = append(added, n)
		}
		wanted[n.Key()] = true
	}
	if len(added) > 0 {
		dialer, err := proxy.NewDialer(s.ctx, added)
		if err != nil {
			return nil, err
		}
		stop := sync.OnceFunc(func() { dialer.Close() })
		context.AfterFunc(s.ctx, stop) // the tunnel as a whole is stopping
		users := new(atomic.Int32)
		users.Store(int32(len(added)))
		release := func() {
			if users.Add(-1) == 0 {
				go stop()
			}
		}
		entries := map[string]string{}
		for i, n := range added {
			if entries[n.Host] == "" {
				entries[n.Host] = entryAddress(n.Host)
			}
			s.nodes[n.Key()] = s.start(n.Name, entries[n.Host], func(ctx context.Context) (net.Conn, error) {
				return dialer.DialUDP(ctx, i, s.server)
			}, release)
		}
	}
	paths := []*relay.Path{s.direct}
	for _, n := range nodes {
		if p := s.nodes[n.Key()]; p != nil && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	// forget the others; the relay closes them once it has moved off them
	for key := range s.nodes {
		if !wanted[key] {
			delete(s.nodes, key)
		}
	}
	return paths, nil
}

// entryAddress is what paths through the same front door have in common.
func entryAddress(host string) string {
	if ips, err := net.LookupHost(host); err == nil {
		slices.Sort(ips)
		return ips[0]
	}
	return host
}
