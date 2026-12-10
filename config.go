package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultConfig = "/etc/aqiao/config.json"
	// the two ends of the cable
	serverIP = "10.99.97.1"
	clientIP = "10.99.97.2"
)

// Config is everything `aqiao run` needs. It holds private keys.
type Config struct {
	Role      string  `json:"role"` // "server" or "client"
	Interface string  `json:"interface"`
	Address   string  `json:"address"` // this end
	Peer      string  `json:"peer"`    // the other end
	Key       string  `json:"key"`     // WireGuard private key
	PeerKey   string  `json:"peer_key"`
	RelayKey  string  `json:"relay_key"`
	Rate      float64 `json:"rate_mbit,omitempty"` // uplink of this machine, 0 = no shaping

	// server
	Listen    int    `json:"listen,omitempty"`
	SharePort int    `json:"share_port,omitempty"` // also accept on a port the firewall already allows
	Code      string `json:"code,omitempty"`

	// client
	Server       string `json:"server,omitempty"` // public ip:port
	Subscription string `json:"subscription,omitempty"`
	Filter       string `json:"filter,omitempty"`
}

// joinCode is what the server hands to the client.
type joinCode struct {
	Server    string `json:"s"`
	ClientKey string `json:"c"`
	ServerPub string `json:"p"`
	RelayKey  string `json:"r"`
}

const codePrefix = "aqiao1."

func (j joinCode) String() string {
	b, _ := json.Marshal(j)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func parseCode(s string) (joinCode, error) {
	var j joinCode
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), codePrefix)
	if !ok {
		return j, errors.New("not an aqiao join code")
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

func randomKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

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

func (c Config) statusPath() string { return "/run/" + c.Interface + ".json" }
