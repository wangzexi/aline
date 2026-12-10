package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

// what the server writes must be a client config whose keys match the server's
func TestBothEndsAgree(t *testing.T) {
	key, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	server := Config{Listen: 47975, Public: "192.0.2.1:47975", Key: key}
	data, _ := json.Marshal(clientFile{server.Public, key, []any{}})
	client, nodes, err := parseConfig(data)
	if err != nil || client.isServer() || len(nodes) != 0 {
		t.Fatalf("client=%v nodes=%d err=%v", client.isServer(), len(nodes), err)
	}
	sPrivate, sPeer, sRelay := server.keys()
	cPrivate, cPeer, cRelay := client.keys()
	if sPeer != cPrivate.PublicKey() || cPeer != sPrivate.PublicKey() || !bytes.Equal(sRelay, cRelay) {
		t.Fatal("keys of the two ends do not match")
	}
}
