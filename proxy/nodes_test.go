package proxy

import (
	"context"
	"strings"
	"testing"
)

const config = `{
  // a whole sing-box config works; only the proxy servers are used
  "log": {"level": "info"},
  "outbounds": [
    {"type": "selector", "tag": "pick", "outbounds": ["a"]},
    {"type": "anytls", "tag": "a", "server": "a.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}},
    {"type": "vless", "tag": "b", "server": "b.example.com", "server_port": 443, "uuid": "11111111-2222-3333-4444-555555555555",
     "tls": {"enabled": true, "server_name": "www.apple.com", "utls": {"enabled": true, "fingerprint": "chrome"},
             "reality": {"enabled": true, "public_key": "jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0", "short_id": "0123abcd"}}},
    {"type": "vmess", "tag": "c", "server": "c.example.com", "server_port": 443, "uuid": "11111111-2222-3333-4444-555555555555"},
    {"type": "trojan", "tag": "d", "server": "d.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}},
    {"type": "shadowsocks", "tag": "e", "server": "e.example.com", "server_port": 8388, "method": "aes-128-gcm", "password": "pw"},
    {"type": "hysteria2", "tag": "f", "server": "f.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}},
    {"type": "tuic", "server": "g.example.com", "server_port": 443, "uuid": "11111111-2222-3333-4444-555555555555", "tls": {"enabled": true}},
    {"type": "direct", "tag": "direct"}
  ]
}`

func TestParseAndStart(t *testing.T) {
	nodes, err := ParseNodes([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	if got := strings.Join(names, ","); got != "a,b,c,d,e,f,tuic g.example.com" {
		t.Fatalf("names = %q", got)
	}
	// sing-box must accept every one of them
	d, err := NewDialer(context.Background(), nodes)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

func TestMistakesAreReportedWithoutContent(t *testing.T) {
	for _, bad := range []string{
		`anytls://hunter2@a.example.com:443`,
		`{"outbounds": [{"type": "trojan", "password": "hunter2"}]}`,
		`{"outbounds": [{"type": "trojan", "password": "hunter2",]`,
		`{"outbounds": [{"type": "direct"}]}`,
	} {
		_, err := ParseNodes([]byte(bad))
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}
