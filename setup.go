package main

// The commands that set a machine up: server, client and remove.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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
)

const clientFileName = "aline.json"

func cmdServer(args []string) error {
	f := flag.NewFlagSet("aline server", flag.ExitOnError)
	port := f.Int("port", 47975, "UDP port to listen on; open it in the firewall (first run only)")
	noService := f.Bool("no-service", false, "only write the files")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}

	c, _, _, err := loadConfig(configPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if c, err = newServer(*port); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("%s: %w", configPath, err)
	case !c.isServer():
		return errors.New("this machine is already set up as a client; run `aline remove` first")
	default:
		fmt.Println("Already set up; the key is the same as before.")
	}
	if !*noService {
		if err := install(); err != nil {
			return err
		}
	}
	if err := writeClientFile(c); err != nil {
		return err
	}
	fmt.Printf(`
Wrote %[1]s. It holds the key, so treat it like a password.
Copy it to the other machine and run:

  sudo aline client %[1]s

Allow UDP port %[2]d in this machine's firewall.
`, clientFileName, c.Listen)
	return nil
}

// newServer makes a key and saves the server's config.
func newServer(port int) (Config, error) {
	ip, err := publicIP()
	if err != nil {
		return Config{}, fmt.Errorf("could not detect this machine's public address: %w", err)
	}
	key, err := newKey()
	if err != nil {
		return Config{}, err
	}
	c := Config{Listen: port, Public: net.JoinHostPort(ip, strconv.Itoa(port)), Key: key}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return Config{}, err
	}
	c.Interface = "aline0"
	return c, saveConfig(append(data, '\n'))
}

// writeClientFile puts the other end's config in the current directory.
func writeClientFile(c Config) error {
	data, err := json.MarshalIndent(clientFile{c.Public, c.Key, []any{}}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(clientFileName, append(data, '\n'), 0o600); err != nil {
		return err
	}
	// under sudo, give it to the person who has to copy it
	uid, err1 := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, err2 := strconv.Atoi(os.Getenv("SUDO_GID"))
	if err1 == nil && err2 == nil {
		return os.Chown(clientFileName, uid, gid)
	}
	return nil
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
	// the tunnel needs an IPv4 address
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

func cmdClient(args []string) error {
	// the file may come before the flags, where the flag package would stop
	var file string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		file, args = args[0], args[1:]
	}
	f := flag.NewFlagSet("aline client", flag.ExitOnError)
	noService := f.Bool("no-service", false, "only write the files")
	f.Parse(args)
	if file == "" {
		file = f.Arg(0)
	}
	if file == "" {
		return fmt.Errorf("which file? use: aline client %s (`aline server` writes it)", clientFileName)
	}
	if err := needRoot(); err != nil {
		return err
	}
	c, nodes, data, err := loadConfig(file)
	if err == nil && c.isServer() {
		err = errors.New("this is a server's config, not the file for the client")
	}
	if err == nil {
		err = checkNodes(context.Background(), nodes)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if old, _, _, err := loadConfig(configPath); err == nil && old.isServer() {
		return errors.New("this machine is already set up as a server; run `aline remove` first")
	}
	if err := saveConfig(data); err != nil {
		return err
	}
	fmt.Printf("Saved to %s (%d proxy nodes). Edit that file to change them; it applies by itself.\n", configPath, len(nodes))
	if *noService {
		return nil
	}
	if err := install(); err != nil {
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

func cmdRemove([]string) error {
	if err := needRoot(); err != nil {
		return err
	}
	c, _, _, loadErr := loadConfig(configPath)
	uninstall()
	if loadErr == nil {
		removeInterface(c)
	}
	if err := os.Remove(configPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(filepath.Dir(configPath)) // only if empty
	fmt.Println("Removed.")
	return nil
}
