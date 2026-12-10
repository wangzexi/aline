// aline is a virtual network cable between two Linux machines that stays good
// over a bad link.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wangzexi/aline/relay"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const usage = `aline — a virtual network cable between two Linux machines

  aline server                          on the far end; prints a join code
  aline join <code> [--nodes <file>]    on the near end; plugs the cable in
  aline status                          which paths are in use
  aline remove                          unplug and uninstall

Add -h after a command to see its options.
`

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "server":
		err = cmdServer(args)
	case "join":
		err = cmdJoin(args)
	case "run":
		err = cmdRun(args)
	case "status":
		err = cmdStatus(args)
	case "remove":
		err = cmdRemove(args)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "aline:", err)
		os.Exit(1)
	}
}

func flags(name string) (*flag.FlagSet, *string) {
	f := flag.NewFlagSet("aline "+name, flag.ExitOnError)
	return f, f.String("config", defaultConfig, "config file")
}

func needRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("needs root; run it with sudo")
	}
	return nil
}

func publicIP() (string, error) {
	res, err := (&http.Client{Timeout: 10 * time.Second}).Get("https://api.ipify.org")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64))
	if err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	return ip.String(), err
}

func cmdServer(args []string) error {
	f, path := flags("server")
	public := f.String("public", "", "public ip[:port] of this machine (detected if empty)")
	port := f.Int("port", 47975, "UDP port to listen on; open it in the firewall")
	share := f.Int("share-port", 0, "also accept on this already-open UDP port, e.g. 41641 used by Tailscale")
	rate := f.Float64("rate", 0, "limit what this machine sends, in Mbit/s")
	iface := f.String("interface", "aline0", "network interface name")
	noService := f.Bool("no-service", false, "only write the config")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}

	c, err := loadConfig(*path)
	switch {
	case err == nil && c.Role == "server":
		fmt.Println("Already set up; this is the same join code as before.")
	case err == nil:
		return fmt.Errorf("%s is already set up as a %s; run `aline remove` first", *path, c.Role)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	default:
		reach := *port
		if *share != 0 {
			reach = *share
		}
		addr := *public
		if addr == "" {
			if addr, err = publicIP(); err != nil {
				return fmt.Errorf("could not detect the public address, pass --public: %w", err)
			}
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(addr, strconv.Itoa(reach))
		}
		serverKey, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return err
		}
		clientKey, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return err
		}
		relayKey := randomKey()
		code := joinCode{addr, clientKey.String(), serverKey.PublicKey().String(), relayKey}.String()
		c = Config{Role: "server", Interface: *iface, Address: serverIP, Peer: clientIP,
			Key: serverKey.String(), PeerKey: clientKey.PublicKey().String(), RelayKey: relayKey,
			Rate: *rate, Listen: *port, SharePort: *share, Code: code}
		if err := c.save(*path); err != nil {
			return err
		}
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
	fmt.Printf("It will reach this machine at %s over UDP; make sure the firewall allows it.\n", j.Server)
	return nil
}

func cmdJoin(args []string) error {
	var code string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		code, args = args[0], args[1:]
	}
	f, path := flags("join")
	nodesFile := f.String("nodes", "", "file with one vless:// or anytls:// link per line, as extra paths; edits apply by themselves")
	rate := f.Float64("rate", 0, "uplink of this machine in Mbit/s; keeps latency low under load")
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
	if old, err := loadConfig(*path); err == nil && old.Role == "server" {
		return fmt.Errorf("%s is already set up as a server; run `aline remove` first", *path)
	}
	key, err := wgtypes.ParseKey(j.ClientKey)
	if err != nil {
		return fmt.Errorf("join code: %w", err)
	}
	c := Config{Role: "client", Interface: *iface, Address: clientIP, Peer: serverIP,
		Key: key.String(), PeerKey: j.ServerPub, RelayKey: j.RelayKey, Rate: *rate,
		Server: j.Server}
	if *nodesFile != "" {
		if c.Nodes, err = filepath.Abs(*nodesFile); err != nil {
			return err
		}
		nodes, _, err := loadNodes(c.Nodes)
		if err == nil {
			err = checkNodes(context.Background(), nodes)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", c.Nodes, err)
		}
		fmt.Printf("Using %d nodes from %s.\n", len(nodes), c.Nodes)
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
	fmt.Print("Connecting")
	for range 30 {
		time.Sleep(time.Second)
		fmt.Print(".")
		if _, ok := lastHandshake(c.Interface); ok {
			fmt.Printf("\nConnected. The other machine is now at %s.\n", c.Peer)
			return nil
		}
	}
	fmt.Println()
	return errors.New("installed, but no answer yet; check the server's firewall, then `aline status`")
}

func cmdRun(args []string) error {
	f, path := flags("run")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}
	c, err := loadConfig(*path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, c)
}

func cmdStatus(args []string) error {
	f, path := flags("status")
	all := f.Bool("all", false, "list every path")
	f.Parse(args)
	c, err := loadConfig(*path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("not set up on this machine")
	}
	if errors.Is(err, fs.ErrPermission) {
		return errors.New("needs root; run it with sudo")
	}
	if err != nil {
		return err
	}
	if ago, ok := lastHandshake(c.Interface); ok && ago < 3*time.Minute {
		fmt.Printf("connected    other end %s, last handshake %s ago\n", c.Peer, ago.Round(time.Second))
	} else {
		fmt.Printf("NOT connected to %s\n", c.Peer)
	}
	if c.Role == "server" {
		return nil
	}
	b, err := os.ReadFile(c.statusPath())
	if err != nil {
		return errors.New("service is not running; see `journalctl -u aline`")
	}
	var s relay.Status
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	mode := "large packets on one path"
	if s.Mirroring {
		mode = "everything on both paths"
	}
	fmt.Printf("using        %s + %s (%s)\n\n", s.Primary, s.Secondary, mode)
	slices.SortStableFunc(s.Paths, func(a, b relay.PathStatus) int {
		switch {
		case a.Active != b.Active && a.Active:
			return -1
		case a.Active != b.Active:
			return 1
		case a.Bad != b.Bad:
			return int(a.Bad*10) - int(b.Bad*10)
		}
		return a.RTT - b.RTT
	})
	if !*all {
		s.Paths = s.Paths[:min(len(s.Paths), 8)]
	}
	fmt.Println("   delay  lost/late  path")
	for _, p := range s.Paths {
		mark, delay := " ", "     -"
		if p.Active {
			mark = "*"
		}
		if p.Bad < 100 || p.RTT > 0 {
			delay = fmt.Sprintf("%4dms", p.RTT)
		}
		fmt.Printf(" %s %s    %5.1f%%  %s\n", mark, delay, p.Bad, p.Name)
	}
	if n := len(s.Swaps); n > 0 {
		fmt.Println("\nrecent changes")
		for _, line := range s.Swaps[max(0, n-3):] {
			fmt.Println("  " + line)
		}
	}
	return nil
}
