package main

import (
	"fmt"
	"log"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// mtu leaves room for a full Tailscale packet (1340 bytes) inside the tunnel.
const mtu = 1360

func command(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// setupInterface creates the WireGuard interface and returns its listen port.
// For the client, endpoint is the local relay that WireGuard talks to.
func setupInterface(c Config, endpoint *net.UDPAddr) (int, error) {
	_ = exec.Command("ip", "link", "del", c.Interface).Run() // left over from a crash
	if err := command("ip", "link", "add", c.Interface, "type", "wireguard"); err != nil {
		return 0, err
	}
	key, err := wgtypes.ParseKey(c.Key)
	if err != nil {
		return 0, fmt.Errorf("private key: %w", err)
	}
	peerKey, err := wgtypes.ParseKey(c.PeerKey)
	if err != nil {
		return 0, fmt.Errorf("peer key: %w", err)
	}
	_, allowed, err := net.ParseCIDR(c.Peer + "/32")
	if err != nil {
		return 0, err
	}
	peer := wgtypes.PeerConfig{PublicKey: peerKey, AllowedIPs: []net.IPNet{*allowed}}
	if endpoint != nil {
		keepalive := keepaliveInterval
		peer.Endpoint, peer.PersistentKeepaliveInterval = endpoint, &keepalive
	}
	wg, err := wgctrl.New()
	if err != nil {
		return 0, err
	}
	defer wg.Close()
	if err := wg.ConfigureDevice(c.Interface, wgtypes.Config{PrivateKey: &key, Peers: []wgtypes.PeerConfig{peer}}); err != nil {
		return 0, fmt.Errorf("configuring WireGuard: %w", err)
	}
	for _, args := range [][]string{
		{"addr", "add", c.Address + "/30", "dev", c.Interface},
		{"link", "set", c.Interface, "mtu", strconv.Itoa(mtu), "up"},
	} {
		if err := command("ip", args...); err != nil {
			return 0, err
		}
	}
	dev, err := wg.Device(c.Interface)
	if err != nil {
		return 0, err
	}
	return dev.ListenPort, nil
}

// shape limits what we send so the queue builds here, where small flows can jump
// it, and not at the provider's bandwidth cap.
func shape(iface string, mbit float64) {
	if mbit <= 0 {
		return
	}
	rate := strconv.Itoa(int(mbit*1000)) + "kbit"
	if err := command("tc", "qdisc", "replace", "dev", iface, "root", "cake", "bandwidth", rate); err != nil {
		log.Printf("shaping unavailable: %v", err)
	}
}

// sharePort redirects relay packets arriving on an already-open UDP port to ours.
func sharePort(c Config, add bool) error {
	if c.SharePort == 0 {
		return nil
	}
	rule := []string{"PREROUTING", "-p", "udp", "--dport", strconv.Itoa(c.SharePort),
		"-m", "string", "--algo", "bm", "--string", "AQIAO",
		"-m", "comment", "--comment", c.Interface,
		"-j", "REDIRECT", "--to-ports", strconv.Itoa(c.Listen)}
	run := func(op string) error {
		return command("iptables", append([]string{"-t", "nat", op}, rule...)...)
	}
	for run("-D") == nil { // drop copies left over from a crash
	}
	if add {
		return run("-I")
	}
	return nil
}

func removeInterface(c Config) {
	_ = sharePort(c, false)
	_ = exec.Command("ip", "link", "del", c.Interface).Run()
}
