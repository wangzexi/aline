// aline is a virtual network cable between two Linux machines that stays good
// over a bad link.
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
)

const usage = `aline — a virtual network cable between two Linux machines

  aline server               on the far end; writes aline.json
  aline client aline.json    on the near end; plugs the cable in
  aline status               which paths are in use
  aline remove               unplug and uninstall
`

func main() {
	log.SetFlags(0)
	commands := map[string]func([]string) error{
		"server": cmdServer,
		"client": cmdClient,
		"status": cmdStatus,
		"remove": cmdRemove,
		"run":    cmdRun, // what the service runs
	}
	var cmd func([]string) error
	if len(os.Args) > 1 {
		cmd = commands[os.Args[1]]
	}
	if cmd == nil {
		fmt.Print(usage)
		os.Exit(2)
	}
	if err := cmd(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "aline:", err)
		os.Exit(1)
	}
}

func needRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("needs root; run it with sudo")
	}
	return nil
}
