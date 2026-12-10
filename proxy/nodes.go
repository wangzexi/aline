// Package proxy turns a node list into sing-box outbounds and dials UDP through them.
package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Node is one proxy server.
type Node struct {
	Name     string
	Host     string
	outbound map[string]any // a sing-box outbound, without its tag
}

// Key identifies everything about a node, to notice when a list really changed.
func (n Node) Key() string { return fmt.Sprint(n.Name, n.outbound) }

// ParseNodes reads a node list in either of two shapes:
//
//   - one node per line: a share link (see parseLink) or a sing-box outbound as
//     JSON. Blank lines and lines starting with # are ignored.
//   - a sing-box config file, or its "outbounds" array, as one JSON document.
//
// It returns every good node, and an error naming the first bad one by position
// only, because nodes contain passwords.
func ParseNodes(data []byte) ([]Node, error) {
	if outbounds, ok := document(data); ok {
		var nodes []Node
		for _, o := range outbounds {
			// a config also lists things that are not proxy servers
			if n, err := fromOutbound(o); err == nil {
				nodes = append(nodes, n)
			}
		}
		if len(nodes) == 0 {
			return nil, errors.New("no proxy outbounds in this config")
		}
		return nodes, nil
	}
	var nodes []Node
	var bad error
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var n Node
		var err error
		if strings.HasPrefix(line, "{") {
			var o map[string]any
			if err = json.Unmarshal([]byte(strings.TrimSuffix(line, ",")), &o); err == nil {
				n, err = fromOutbound(o)
			}
		} else {
			n, err = parseLink(line)
		}
		if err == nil {
			nodes = append(nodes, n)
		} else if bad == nil {
			bad = fmt.Errorf("line %d is not a share link or a sing-box outbound", i+1)
		}
	}
	return nodes, bad
}

// document recognises a whole config or an array of outbounds.
func document(data []byte) ([]map[string]any, bool) {
	data = bytes.TrimSpace(data)
	var list []map[string]any
	if json.Unmarshal(data, &list) == nil {
		return list, true
	}
	var config struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if json.Unmarshal(data, &config) == nil && config.Outbounds != nil {
		return config.Outbounds, true
	}
	return nil, false
}

// fromOutbound takes a sing-box outbound as is; its tag becomes the name.
func fromOutbound(o map[string]any) (Node, error) {
	kind, _ := o["type"].(string)
	server, _ := o["server"].(string)
	if kind == "" || server == "" || slices.Contains([]string{"direct", "block", "dns", "selector", "urltest"}, kind) {
		return Node{}, errors.New("not a proxy server")
	}
	if o["detour"] != nil {
		return Node{}, errors.New("chained outbounds are not supported")
	}
	name, _ := o["tag"].(string)
	if name == "" {
		name = kind + " " + server
	}
	clean := map[string]any{}
	for k, v := range o {
		if k != "tag" {
			clean[k] = v
		}
	}
	return Node{Name: name, Host: server, outbound: clean}, nil
}
