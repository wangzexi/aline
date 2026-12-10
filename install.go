package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	binaryPath = "/usr/local/bin/aqiao"
	unitPath   = "/etc/systemd/system/aqiao.service"
)

const unit = `[Unit]
Description=aqiao tunnel
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s run --config %s
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
`

// install copies this binary into place and runs it as a service that survives reboots.
func install(configPath string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if self != binaryPath {
		data, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := os.WriteFile(binaryPath+".new", data, 0o755); err != nil {
			return err
		}
		if err := os.Rename(binaryPath+".new", binaryPath); err != nil {
			return err
		}
	}
	if err := os.WriteFile(unitPath, fmt.Appendf(nil, unit, binaryPath, configPath), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "-q", "aqiao"}, {"restart", "aqiao"}} {
		if err := command("systemctl", args...); err != nil {
			return err
		}
	}
	return nil
}

func cmdRemove(args []string) error {
	f, path := flags("remove")
	f.Parse(args)
	if err := needRoot(); err != nil {
		return err
	}
	c, loadErr := loadConfig(*path)
	_ = exec.Command("systemctl", "disable", "--now", "aqiao").Run()
	if loadErr == nil {
		removeInterface(c)
	}
	for _, p := range []string{unitPath, *path, filepath.Join(filepath.Dir(*path), "subscription"), binaryPath} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_ = os.Remove(filepath.Dir(*path)) // only if empty
	_ = exec.Command("systemctl", "daemon-reload").Run()
	fmt.Println("Removed.")
	return nil
}
