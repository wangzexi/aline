package main

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	binaryPath = "/usr/local/bin/aline"
	unitPath   = "/etc/systemd/system/aline.service"
)

const unit = `[Unit]
Description=aline tunnel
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
		// rename over the old one: a running binary cannot be written to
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
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "-q", "aline"}, {"restart", "aline"}} {
		if err := command("systemctl", args...); err != nil {
			return err
		}
	}
	return nil
}

func uninstall() {
	_ = command("systemctl", "disable", "--now", "aline")
	_ = os.Remove(unitPath)
	_ = os.Remove(binaryPath)
	_ = command("systemctl", "daemon-reload")
}
