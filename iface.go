package main

// The network interface: kernel WireGuard, plus a traffic shaper.

import (
	"fmt"
	"log"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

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
// On the client, endpoint is the local relay that WireGuard talks to.
func setupInterface(c Config, endpoint *net.UDPAddr) (int, error) {
	removeInterface(c) // left over from a crash
	key, err := wgtypes.ParseKey(c.Key)
	if err != nil {
		return 0, fmt.Errorf("private key: %w", err)
	}
	peerKey, err := wgtypes.ParseKey(c.PeerKey)
	if err != nil {
		return 0, fmt.Errorf("peer key: %w", err)
	}
	peer := wgtypes.PeerConfig{
		PublicKey:  peerKey,
		AllowedIPs: []net.IPNet{{IP: net.ParseIP(c.peer()).To4(), Mask: net.CIDRMask(32, 32)}},
	}
	if endpoint != nil {
		keepalive := 15 * time.Second
		peer.Endpoint, peer.PersistentKeepaliveInterval = endpoint, &keepalive
	}
	if err := command("ip", "link", "add", c.Interface, "type", "wireguard"); err != nil {
		return 0, err
	}
	wg, err := wgctrl.New()
	if err != nil {
		return 0, err
	}
	defer wg.Close()
	if err := wg.ConfigureDevice(c.Interface, wgtypes.Config{PrivateKey: &key, Peers: []wgtypes.PeerConfig{peer}}); err != nil {
		return 0, fmt.Errorf("configuring WireGuard: %w", err)
	}
	if err := command("ip", "addr", "add", c.address()+"/30", "dev", c.Interface); err != nil {
		return 0, err
	}
	if err := command("ip", "link", "set", c.Interface, "mtu", strconv.Itoa(mtu), "up"); err != nil {
		return 0, err
	}
	shape(c.Interface, 0)
	dev, err := wg.Device(c.Interface)
	if err != nil {
		return 0, err
	}
	return dev.ListenPort, nil
}

func removeInterface(c Config) { _ = command("ip", "link", "del", c.Interface) }

// shape limits what we send so the queue builds here, where small flows can jump
// it, and not at the provider's bandwidth cap. 0 means no limit.
func shape(iface string, bits float64) {
	args := []string{"qdisc", "replace", "dev", iface, "root", "cake"}
	if bits > 0 {
		args = append(args, "bandwidth", strconv.Itoa(int(bits/1000))+"kbit")
	} else {
		args = append(args, "unlimited")
	}
	if err := command("tc", args...); err != nil {
		shapeWarning.Do(func() { log.Printf("shaping unavailable, latency may rise under load: %v", err) })
	}
}

var shapeWarning sync.Once

// lastHandshake is how long ago the other end was last heard from.
func lastHandshake(iface string) (time.Duration, bool) {
	wg, err := wgctrl.New()
	if err != nil {
		return 0, false
	}
	defer wg.Close()
	dev, err := wg.Device(iface)
	if err != nil || len(dev.Peers) == 0 || dev.Peers[0].LastHandshakeTime.IsZero() {
		return 0, false
	}
	return time.Since(dev.Peers[0].LastHandshakeTime), true
}
