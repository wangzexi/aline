// Package proxy turns a subscription into proxy nodes and dials UDP through them,
// using sing-box as a library.
package proxy

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultFilter prefers nodes in places close to a server in Asia.
const DefaultFilter = `(?i)\b(HK|SG|JP|TW)\b|香港|新加坡|日本|台湾`

// Node is one proxy server from the subscription.
type Node struct {
	Name     string
	Host     string
	outbound map[string]any
}

// Fetch reads a subscription from an http(s) URL or a local file.
func Fetch(src string) ([]byte, error) {
	if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
		return os.ReadFile(src)
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Get(src)
	if err != nil {
		// the error text would repeat the URL, which usually carries a token
		return nil, &fetchError{"request failed"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &fetchError{res.Status}
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

type fetchError struct{ reason string }

func (e *fetchError) Error() string { return "fetching subscription: " + e.reason }

// Parse understands vless:// and anytls:// links, plain or base64 encoded.
// Other lines are skipped.
func Parse(data []byte) []Node {
	data = bytes.TrimSpace(data)
	if !bytes.Contains(data, []byte("://")) {
		s := strings.TrimRight(string(data), "=")
		for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if d, err := enc.DecodeString(s); err == nil {
				data = d
				break
			}
		}
	}
	var nodes []Node
	for _, line := range strings.Split(string(data), "\n") {
		if n, ok := parseLink(strings.TrimSpace(line)); ok {
			nodes = append(nodes, n)
		}
	}
	return nodes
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

// Select picks up to max nodes whose name matches filter (all nodes if none does),
// spreading them over as many different hosts as possible. Nodes on exclude are
// skipped: a proxy running on the server itself is not another path to it.
func Select(nodes []Node, filter *regexp.Regexp, exclude string, max int) []Node {
	var pool, matched []Node
	for _, n := range nodes {
		if n.Host == exclude {
			continue
		}
		pool = append(pool, n)
		if filter.MatchString(n.Name) {
			matched = append(matched, n)
		}
	}
	if len(matched) > 0 {
		pool = matched
	}
	var hosts []string
	byHost := map[string][]Node{}
	for _, n := range pool {
		if byHost[n.Host] == nil {
			hosts = append(hosts, n.Host)
		}
		byHost[n.Host] = append(byHost[n.Host], n)
	}
	var out []Node
	for round := 0; len(out) < max; round++ {
		added := false
		for _, h := range hosts {
			if round < len(byHost[h]) && len(out) < max {
				out = append(out, byHost[h][round])
				added = true
			}
		}
		if !added {
			break
		}
	}
	return out
}
