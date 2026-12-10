package main

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/sagernet/sing/common/json"
	"github.com/wangzexi/aline/proxy"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// configPath is where an installed machine keeps its config. The environment
// variable lets the tests run both ends on one machine.
var configPath = cmp.Or(os.Getenv("ALINE_CONFIG"), "/etc/aline/config.json")

// Config is everything one end needs. A client's also lists its proxy nodes
// under "outbounds", in sing-box's format.
type Config struct {
	// client: where the server is, ip:port
	Server string `json:"server,omitempty"`

	// server: the UDP port, and the address clients are told to use
	Listen int    `json:"listen,omitempty"`
	Public string `json:"public,omitempty"`

	Key       string `json:"key"`                 // the secret both ends share
	Interface string `json:"interface,omitempty"` // default aline0
}

// clientFile is what the server writes for the other end.
type clientFile struct {
	Server    string `json:"server"`
	Key       string `json:"key"`
	Outbounds []any  `json:"outbounds"`
}

func (c Config) isServer() bool { return c.Server == "" }

// The two ends of the cable.
const (
	serverIP = "10.99.97.1"
	clientIP = "10.99.97.2"
)

// address is this end of the cable, peer the other.
func (c Config) address() string {
	if c.isServer() {
		return serverIP
	}
	return clientIP
}

func (c Config) peer() string {
	if c.isServer() {
		return clientIP
	}
	return serverIP
}

func (c Config) statusPath() string { return "/run/" + c.Interface + ".json" }

// parseConfig reads a config and, for a client, its nodes. Its errors never
// quote the file, which is full of secrets.
func parseConfig(data []byte) (Config, []proxy.Node, error) {
	var c Config
	if json.Unmarshal(data, &c) != nil {
		return c, nil, errors.New("not valid JSON")
	}
	c.Interface = cmp.Or(c.Interface, "aline0")
	if secret, err := base64.StdEncoding.DecodeString(c.Key); err != nil || len(secret) != 32 {
		return c, nil, errors.New(`"key" is missing or damaged`)
	}
	if c.isServer() {
		if c.Listen == 0 {
			return c, nil, errors.New(`needs "server" (on a client) or "listen" (on a server)`)
		}
		return c, nil, nil
	}
	if _, err := netip.ParseAddrPort(c.Server); err != nil {
		return c, nil, errors.New(`"server" should be ip:port`)
	}
	nodes, err := proxy.ParseNodes(data)
	return c, nodes, err
}

// loadConfig reads a config file, returning its content too.
func loadConfig(path string) (Config, []proxy.Node, []byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, nil, nil, err
	}
	c, nodes, err := parseConfig(data)
	return c, nodes, data, err
}

// saveConfig writes the installed config, readable by root only.
func saveConfig(data []byte) error {
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0o600)
}

func newKey() (string, error) {
	secret := make([]byte, 32)
	_, err := rand.Read(secret)
	return base64.StdEncoding.EncodeToString(secret), err
}

// keys derives everything from the shared secret: this end's WireGuard private
// key, the other end's public key, and the key that signs relay packets.
func (c Config) keys() (private, peerPublic wgtypes.Key, relayKey []byte) {
	secret, _ := base64.StdEncoding.DecodeString(c.Key) // checked by parseConfig
	derive := func(purpose string) []byte {
		h := hmac.New(sha256.New, secret)
		h.Write([]byte("aline " + purpose))
		return h.Sum(nil)
	}
	server, client := wgtypes.Key(derive("server")), wgtypes.Key(derive("client"))
	if c.isServer() {
		return server, client.PublicKey(), derive("relay")
	}
	return client, server.PublicKey(), derive("relay")
}
