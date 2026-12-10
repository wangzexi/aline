// Package proxy takes proxy nodes from a sing-box config and dials UDP through them.
package proxy

import (
	"errors"
	"fmt"
	"slices"

	"github.com/sagernet/sing/common/json"
)

// Node is one proxy server.
type Node struct {
	Name     string
	Host     string
	outbound map[string]any // a sing-box outbound, without its tag
}

// Key identifies everything about a node, to notice when a list really changed.
func (n Node) Key() string { return fmt.Sprint(n.Name, n.outbound) }

// not proxy servers, though a config lists them among its outbounds
var others = []string{"direct", "block", "dns", "selector", "urltest"}

// ParseNodes reads the proxy servers among the "outbounds" of a sing-box config.
// The rest of the config is ignored. Comments are allowed, as in sing-box.
func ParseNodes(data []byte) ([]Node, error) {
	var config struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		// the parser's message may quote the file, which contains passwords
		return nil, errors.New(`not valid JSON; expected a sing-box config: {"outbounds": [...]}`)
	}
	var nodes []Node
	for i, o := range config.Outbounds {
		kind, _ := o["type"].(string)
		if slices.Contains(others, kind) {
			continue
		}
		server, _ := o["server"].(string)
		if kind == "" || server == "" {
			return nil, fmt.Errorf(`outbound %d needs a "type" and a "server"`, i+1)
		}
		if o["detour"] != nil {
			return nil, fmt.Errorf(`outbound %d uses "detour", which is not supported`, i+1)
		}
		name, _ := o["tag"].(string)
		if name == "" {
			name = kind + " " + server
		}
		delete(o, "tag")
		nodes = append(nodes, Node{Name: name, Host: server, outbound: o})
	}
	if len(nodes) == 0 {
		return nil, errors.New(`no proxy servers in "outbounds"`)
	}
	return nodes, nil
}
