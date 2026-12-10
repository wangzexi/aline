package main

// The node file: reading it and noticing when it changes.

import (
	"bytes"
	"context"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wangzexi/aline/proxy"
)

// loadNodes reads the node file, returning its content too. If some line is bad
// it returns the good nodes along with the error. No file means no nodes.
func loadNodes(file string) ([]proxy.Node, []byte, error) {
	if file == "" {
		return nil, nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := proxy.ParseNodes(data)
	return nodes, data, err
}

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

// watchNodes returns true once the file holds a different, usable list of nodes,
// or false when ctx ends. A file that is missing or has a mistake in it is left
// alone: the old list stays.
func watchNodes(ctx context.Context, file string, seen []byte, current []proxy.Node) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Second):
		}
		nodes, data, err := loadNodes(file)
		if data == nil || bytes.Equal(data, seen) {
			continue
		}
		seen = data
		if err == nil {
			err = checkNodes(ctx, nodes)
		}
		if err != nil {
			log.Printf("%s changed but has a problem, keeping the old nodes: %v", file, err)
		} else if !same(nodes, current) {
			return true
		}
	}
}
