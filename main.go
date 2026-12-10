// aline is a virtual network cable between two Linux machines that stays good
// over a bad link.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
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
	commands := map[string]func([]string) error{
		"server": cmdServer,
		"join":   cmdJoin,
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

// flags starts the flag set of a command; every command takes --config.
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
