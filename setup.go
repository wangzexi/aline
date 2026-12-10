package main

// The commands that set a machine up: server, join and remove.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func cmdServer(args []string) error {
	f, path := flags("server")
	port := f.Int("port", 47975, "UDP port to listen on; open it in the firewall")
	iface := f.String("interface", "aline0", "network interface name")
	noService := f.Bool("no-service", false, "only write the config")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}

	c, err := loadConfig(*path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if c, err = newServer(*port, *iface); err != nil {
			return err
		}
		if err := c.save(*path); err != nil {
			return err
		}
	case err != nil:
		return err
	case !c.isServer():
		return fmt.Errorf("%s is already set up as a client; run `aline remove` first", *path)
	default:
		fmt.Println("Already set up; this is the same join code as before.")
	}
	if !*noService {
		if err := install(*path); err != nil {
			return err
		}
	}
	j, err := parseCode(c.Code)
	if err != nil {
		return err
	}
	fmt.Printf("\nOn the other machine, run (the code is a secret):\n\n  sudo aline join %s\n\n", c.Code)
	fmt.Printf("It will reach this machine at %s. Allow UDP port %d in this machine's firewall.\n", j.Server, c.Listen)
	return nil
}

// newServer makes the keys for both ends and the code that carries the client's.
func newServer(port int, iface string) (Config, error) {
	ip, err := publicIP()
	if err != nil {
		return Config{}, fmt.Errorf("could not detect this machine's public address: %w", err)
	}
	address := net.JoinHostPort(ip, strconv.Itoa(port))
	serverKey, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return Config{}, err
	}
	clientKey, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return Config{}, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Config{}, err
	}
	relayKey := base64.StdEncoding.EncodeToString(secret)
	return Config{
		Role: "server", Interface: iface, Listen: port,
		Key: serverKey.String(), PeerKey: clientKey.PublicKey().String(), RelayKey: relayKey,
		Code: joinCode{address, clientKey.String(), serverKey.PublicKey().String(), relayKey}.String(),
	}, nil
}

// publicIP asks the outside world what our address is. Several sites, because
// not all of them can be reached from everywhere.
func publicIP() (ip string, err error) {
	for _, site := range []string{"https://checkip.amazonaws.com", "https://icanhazip.com", "https://api.ipify.org"} {
		if ip, err = askIP(site); err == nil {
			return ip, nil
		}
	}
	return "", err
}

func askIP(site string) (string, error) {
	// the join code needs an IPv4 address
	dial := func(ctx context.Context, _, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	}
	res, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: dial}}).Get(site)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64))
	if err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil {
		return "", fmt.Errorf("%s did not answer with an address", site)
	}
	return ip.String(), nil
}

func cmdJoin(args []string) error {
	// the code may come before the flags, where the flag package would stop
	var code string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		code, args = args[0], args[1:]
	}
	f, path := flags("join")
	nodes := f.String("nodes", "", "sing-box config whose proxy outbounds are used as extra paths; edits apply by themselves")
	iface := f.String("interface", "aline0", "network interface name")
	noService := f.Bool("no-service", false, "only write the config")
	f.Parse(args)
	if code == "" {
		code = f.Arg(0)
	}
	j, err := parseCode(code)
	if err != nil {
		return err
	}
	if err := needRoot(); err != nil {
		return err
	}
	if old, err := loadConfig(*path); err == nil && old.isServer() {
		return fmt.Errorf("%s is already set up as a server; run `aline remove` first", *path)
	}
	c := Config{Role: "client", Interface: *iface, Server: j.Server,
		Key: j.ClientKey, PeerKey: j.ServerPub, RelayKey: j.RelayKey}
	if *nodes != "" {
		if c.Nodes, err = filepath.Abs(*nodes); err != nil {
			return err
		}
		list, _, err := loadNodes(c.Nodes)
		if err == nil {
			err = checkNodes(context.Background(), list)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", c.Nodes, err)
		}
		fmt.Printf("Using %d nodes from %s.\n", len(list), c.Nodes)
	}
	if err := c.save(*path); err != nil {
		return err
	}
	if *noService {
		return nil
	}
	if err := install(*path); err != nil {
		return err
	}
	return waitForPeer(c)
}

func waitForPeer(c Config) error {
	fmt.Print("Connecting")
	for range 30 {
		time.Sleep(time.Second)
		fmt.Print(".")
		if _, ok := lastHandshake(c.Interface); ok {
			fmt.Printf("\nConnected. The other machine is now at %s.\n", c.peer())
			return nil
		}
	}
	fmt.Println()
	return errors.New("installed, but no answer yet; check the server's firewall, then `aline status`")
}

func cmdRemove(args []string) error {
	f, path := flags("remove")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}
	c, loadErr := loadConfig(*path)
	uninstall()
	if loadErr == nil {
		removeInterface(c)
	}
	if err := os.Remove(*path); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(filepath.Dir(*path)) // only if empty
	fmt.Println("Removed.")
	return nil
}
