package proxy

import (
	"context"
	"encoding/base64"
	"regexp"
	"testing"
)

const links = `anytls://secret@a.example.com:443?sni=x.example.com&insecure=1#HK%2001
vless://11111111-2222-3333-4444-555555555555@b.example.com:443?security=reality&sni=www.apple.com&pbk=jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0&sid=0123abcd&flow=xtls-rprx-vision#SG%2002
vless://11111111-2222-3333-4444-555555555555@b.example.com:444?security=tls&type=ws&path=%2Fws&host=h.example.com#SG%2003
ss://unsupported@c.example.com:1#US
anytls://secret@d.example.com:443#US%2001
`

func TestParseSelectAndStart(t *testing.T) {
	for name, data := range map[string][]byte{
		"plain":  []byte(links),
		"base64": []byte(base64.StdEncoding.EncodeToString([]byte(links))),
	} {
		nodes := Parse(data)
		if len(nodes) != 4 {
			t.Fatalf("%s: parsed %d nodes, want 4", name, len(nodes))
		}
	}
	nodes := Parse([]byte(links))
	got := Select(nodes, regexp.MustCompile(DefaultFilter), "", 10)
	var names []string
	for _, n := range got {
		names = append(names, n.Name)
	}
	// the US node is filtered out, and the two hosts alternate
	if len(names) != 3 || names[0] != "HK 01" || names[1] != "SG 02" || names[2] != "SG 03" {
		t.Fatalf("selected %q", names)
	}
	if n := Select(nodes, regexp.MustCompile(DefaultFilter), "b.example.com", 10); len(n) != 1 {
		t.Fatalf("exclude: got %d nodes, want 1", len(n))
	}
	// sing-box must accept every outbound we generate
	d, err := NewDialer(context.Background(), nodes)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}
