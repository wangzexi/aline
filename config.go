package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const defaultConfig = "/etc/aline/config.json"

// Config is everything `aline run` needs. It holds private keys.
type Config struct {
	Role      string `json:"role"` // "server" or "client"
	Interface string `json:"interface"`
	Key       string `json:"key"` // WireGuard private key
	PeerKey   string `json:"peer_key"`
	RelayKey  string `json:"relay_key"`

	// server
	Listen int    `json:"listen,omitempty"`
	Code   string `json:"code,omitempty"` // for the client to join with

	// client
	Server string `json:"server,omitempty"` // public ip:port
	Nodes  string `json:"nodes,omitempty"`  // sing-box config listing proxy nodes
}

// The two ends of the cable.
const (
	serverIP = "10.99.97.1"
	clientIP = "10.99.97.2"
)

func (c Config) isServer() bool { return c.Role == "server" }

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

func loadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func (c Config) save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// joinCode is what the server hands to the client.
type joinCode struct {
	Server    string `json:"s"`
	ClientKey string `json:"c"`
	ServerPub string `json:"p"`
	RelayKey  string `json:"r"`
}

const codePrefix = "aline1."

func (j joinCode) String() string {
	b, _ := json.Marshal(j)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func parseCode(s string) (joinCode, error) {
	var j joinCode
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), codePrefix)
	if !ok {
		return j, errors.New("not an aline join code")
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err == nil {
		err = json.Unmarshal(b, &j)
	}
	if err != nil {
		return j, errors.New("join code is damaged; copy it again")
	}
	if _, err := netip.ParseAddrPort(j.Server); err != nil {
		return j, fmt.Errorf("join code has a bad server address: %w", err)
	}
	return j, nil
}
