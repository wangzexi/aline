package main

// Noticing changes to the config, which is where the proxy nodes are listed.

import (
	"bytes"
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/wangzexi/aline/proxy"
)

// checkNodes makes sure sing-box accepts the nodes.
func checkNodes(ctx context.Context, nodes []proxy.Node) error {
	if len(nodes) == 0 {
		return nil
	}
	d, err := proxy.NewDialer(ctx, nodes)
	if err != nil {
		return err
	}
	return d.Close()
}

// same reports whether two lists hold the same nodes, in any order.
func same(a, b []proxy.Node) bool {
	keys := func(nodes []proxy.Node) string {
		var s []string
		for _, n := range nodes {
			s = append(s, n.Key())
		}
		slices.Sort(s)
		return strings.Join(s, "\n")
	}
	return keys(a) == keys(b)
}

// watchConfig returns true once the file says something different and usable,
// or false when ctx ends. A file that is missing or has a mistake in it is left
// alone: what is running keeps running.
func watchConfig(ctx context.Context, seen []byte, current Config, currentNodes []proxy.Node) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Second):
		}
		c, nodes, data, err := loadConfig(configPath)
		if data == nil || bytes.Equal(data, seen) {
			continue
		}
		seen = data
		if err == nil {
			err = checkNodes(ctx, nodes)
		}
		if err != nil {
			log.Printf("%s changed but has a problem, carrying on as before: %v", configPath, err)
		} else if c != current || !same(nodes, currentNodes) {
			return true
		}
	}
}
