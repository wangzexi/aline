package proxy

import (
	"context"
	"strings"
	"testing"
)

const links = `# my nodes
anytls://secret@a.example.com:443?sni=x.example.com&insecure=1#HK%2001

vless://11111111-2222-3333-4444-555555555555@b.example.com:443?security=reality&sni=www.apple.com&pbk=jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0&sid=0123abcd&flow=xtls-rprx-vision#SG%2002
vless://11111111-2222-3333-4444-555555555555@b.example.com:444?security=tls&type=ws&path=%2Fws&host=h.example.com
`

func TestParseAndStart(t *testing.T) {
	nodes, err := ParseNodes([]byte(links))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	if got := strings.Join(names, ","); got != "HK 01,SG 02,b.example.com:444" {
		t.Fatalf("names = %q", got)
	}
	// sing-box must accept every outbound we generate
	d, err := NewDialer(context.Background(), nodes)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

func TestBadLineIsReportedWithoutItsContent(t *testing.T) {
	nodes, err := ParseNodes([]byte("anytls://pw@a.example.com:443\nss://hunter2@c.example.com:1\n"))
	if len(nodes) != 1 || err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("nodes=%d err=%v", len(nodes), err)
	}
}
