package proxy

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

const uuid = "11111111-2222-3333-4444-555555555555"

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// every kind of line must parse, and sing-box must accept the result
func TestEveryKindOfNode(t *testing.T) {
	cases := []struct{ line, name, kind string }{
		{"anytls://secret@a.example.com:443?sni=x.example.com&insecure=1#HK%2001", "HK 01", "anytls"},
		{"vless://" + uuid + "@b.example.com:443?security=reality&sni=www.apple.com&pbk=jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0&sid=0123abcd&flow=xtls-rprx-vision#SG", "SG", "vless"},
		{"vless://" + uuid + "@b.example.com:444?security=tls&type=ws&path=%2Fws&host=h.example.com", "b.example.com:444", "vless"},
		{"trojan://pw@c.example.com:443?sni=c.example.com#T", "T", "trojan"},
		{"ss://" + b64("aes-128-gcm:pw") + "@d.example.com:8388#S1", "S1", "shadowsocks"},
		{"ss://" + b64("aes-128-gcm:pw@d.example.com:8389") + "#S2", "S2", "shadowsocks"},
		{"vmess://" + b64(`{"add":"e.example.com","port":"443","id":"`+uuid+`","aid":0,"net":"ws","path":"/v","tls":"tls","ps":"V"}`), "V", "vmess"},
		{"hysteria2://pw@f.example.com:443?sni=f.example.com&obfs=salamander&obfs-password=x#H", "H", "hysteria2"},
		{"tuic://" + uuid + ":pw@g.example.com:443?alpn=h3&congestion_control=bbr#U", "U", "tuic"},
		{"socks5://user:pw@h.example.com:1080#K", "K", "socks"},
		{`{"type":"shadowsocks","tag":"J","server":"i.example.com","server_port":8388,"method":"aes-128-gcm","password":"pw"}`, "J", "shadowsocks"},
	}
	var lines []string
	for _, c := range cases {
		lines = append(lines, c.line)
	}
	nodes, err := ParseNodes([]byte("# my nodes\n\n" + strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != len(cases) {
		t.Fatalf("parsed %d of %d", len(nodes), len(cases))
	}
	for i, c := range cases {
		if nodes[i].Name != c.name || nodes[i].outbound["type"] != c.kind {
			t.Errorf("case %d: got %q %v, want %q %s", i, nodes[i].Name, nodes[i].outbound["type"], c.name, c.kind)
		}
	}
	d, err := NewDialer(context.Background(), nodes)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

func TestLinkWithoutUser(t *testing.T) {
	nodes, err := ParseNodes([]byte("socks5://a.example.com:1080\ntrojan://b.example.com:443\n"))
	if len(nodes) != 1 || nodes[0].outbound["type"] != "socks" || err == nil {
		t.Fatalf("nodes=%v err=%v", nodes, err)
	}
}

func TestSingBoxConfigFile(t *testing.T) {
	config := `{
	  "log": {"level": "info"},
	  "outbounds": [
	    {"type": "selector", "tag": "pick", "outbounds": ["one"]},
	    {"type": "trojan", "tag": "one", "server": "a.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}},
	    {"type": "direct", "tag": "direct"}
	  ]
	}`
	nodes, err := ParseNodes([]byte(config))
	if err != nil || len(nodes) != 1 || nodes[0].Name != "one" {
		t.Fatalf("nodes=%v err=%v", nodes, err)
	}
}

func TestBadLineIsReportedWithoutItsContent(t *testing.T) {
	nodes, err := ParseNodes([]byte("anytls://pw@a.example.com:443\nwhat://hunter2@c.example.com:1\n"))
	if len(nodes) != 1 || err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("nodes=%d err=%v", len(nodes), err)
	}
}
