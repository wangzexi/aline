// Package proxy turns node links into outbounds and dials UDP through them,
// using sing-box as a library.
package proxy

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Node is one proxy server.
type Node struct {
	Name     string
	Host     string
	outbound map[string]any
}

// Key identifies everything about a node, to notice when a list really changed.
func (n Node) Key() string { return fmt.Sprint(n.Name, n.outbound) }

// ParseNodes reads one vless:// or anytls:// link per line; blank lines and lines
// starting with # are ignored. It returns every good node, and an error naming the
// first bad line (by number only: links contain passwords).
func ParseNodes(data []byte) ([]Node, error) {
	var nodes []Node
	var bad error
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if n, ok := parseLink(line); ok {
			nodes = append(nodes, n)
		} else if bad == nil {
			bad = fmt.Errorf("line %d is not a vless:// or anytls:// link", i+1)
		}
	}
	return nodes, bad
}

func parseLink(line string) (Node, bool) {
	u, err := url.Parse(line)
	if err != nil || u.User == nil || u.Hostname() == "" {
		return Node{}, false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return Node{}, false
	}
	q := u.Query()
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := q.Get(k); v != "" {
				return v
			}
		}
		return ""
	}
	sni := first("sni", "peer")
	if sni == "" {
		sni = u.Hostname()
	}
	tls := map[string]any{"enabled": true, "server_name": sni}
	if first("insecure", "allowInsecure") == "1" {
		tls["insecure"] = true
	}
	if fp := q.Get("fp"); fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	o := map[string]any{"server": u.Hostname(), "server_port": port}
	switch u.Scheme {
	case "anytls":
		o["type"], o["password"], o["tls"] = "anytls", u.User.Username(), tls
	case "vless":
		o["type"], o["uuid"], o["packet_encoding"] = "vless", u.User.Username(), "xudp"
		if f := q.Get("flow"); f != "" {
			o["flow"] = f
		}
		switch q.Get("security") {
		case "reality":
			tls["reality"] = map[string]any{"enabled": true, "public_key": q.Get("pbk"), "short_id": q.Get("sid")}
			if tls["utls"] == nil {
				tls["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
			}
			o["tls"] = tls
		case "tls":
			o["tls"] = tls
		}
		switch q.Get("type") {
		case "ws":
			t := map[string]any{"type": "ws", "path": q.Get("path")}
			if h := q.Get("host"); h != "" {
				t["headers"] = map[string]any{"Host": h}
			}
			o["transport"] = t
		case "grpc":
			o["transport"] = map[string]any{"type": "grpc", "service_name": q.Get("serviceName")}
		}
	default:
		return Node{}, false
	}
	name := u.Fragment
	if name == "" {
		name = u.Host
	}
	return Node{Name: name, Host: u.Hostname(), outbound: o}, true
}
