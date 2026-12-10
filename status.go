package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/wangzexi/aline/relay"
)

// writeStatus leaves a snapshot where `aline status` can find it.
func writeStatus(path string, s relay.Status) {
	b, err := json.Marshal(s)
	if err == nil && os.WriteFile(path+".tmp", b, 0o644) == nil {
		_ = os.Rename(path+".tmp", path)
	}
}

func cmdStatus(args []string) error {
	f := flag.NewFlagSet("aline status", flag.ExitOnError)
	all := f.Bool("all", false, "list every path")
	f.Parse(args)
	c, _, _, err := loadConfig(configPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("not set up on this machine")
	case errors.Is(err, fs.ErrPermission):
		return errors.New("needs root; run it with sudo")
	case err != nil:
		return fmt.Errorf("%s has a mistake: %w\nA tunnel that is already running carries on as before; fix the file", configPath, err)
	}
	if ago, ok := lastHandshake(c.Interface); ok && ago < 3*time.Minute {
		fmt.Printf("connected    other end %s, last handshake %s ago\n", c.peer(), ago.Round(time.Second))
	} else {
		fmt.Printf("NOT connected to %s\n", c.peer())
	}
	if c.isServer() {
		return nil // the client makes the choices
	}
	b, err := os.ReadFile(c.statusPath())
	if err != nil {
		return errors.New("service is not running; see `journalctl -u aline`")
	}
	var s relay.Status
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	printStatus(s, *all)
	return nil
}

func printStatus(s relay.Status, all bool) {
	fmt.Printf("using        %s + %s\n", s.Primary, s.Secondary)
	if s.SendLimit > 0 {
		fmt.Printf("send limit   %.1f Mbit/s, found automatically\n\n", s.SendLimit/1e6)
	} else {
		fmt.Print("send limit   none yet; it appears once the link has been full\n\n")
	}

	// paths in use first, then the other connected ones, the most reliable first
	rank := func(p relay.PathStatus) int {
		switch {
		case p.Active:
			return 0
		case p.Open:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(s.Paths, func(a, b relay.PathStatus) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Bad, b.Bad), cmp.Compare(a.RTT, b.RTT))
	})
	open := 0
	for _, p := range s.Paths {
		if p.Open {
			open++
		}
	}
	total := len(s.Paths)
	if !all {
		s.Paths = s.Paths[:open]
	}
	fmt.Println("   delay  lost/late  path")
	for _, p := range s.Paths {
		mark, delay, bad := " ", "     -", "     -"
		if p.Active {
			mark = "*"
		}
		if p.Open && p.RTT > 0 || p.Open && p.Bad < 100 {
			delay, bad = fmt.Sprintf("%4dms", p.RTT), fmt.Sprintf("%5.1f%%", p.Bad)
		}
		fmt.Printf(" %s %s    %s  %s\n", mark, delay, bad, p.Name)
	}
	if !all && total > open {
		fmt.Printf("   and %d more, two of them tried every minute (--all lists them)\n", total-open)
	}
	if n := len(s.Swaps); n > 0 {
		fmt.Println("\nrecent changes")
		for _, line := range s.Swaps[max(0, n-3):] {
			fmt.Println("  " + line)
		}
	}
}
