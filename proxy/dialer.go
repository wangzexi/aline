package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter/certificate"
	"github.com/sagernet/sing-box/adapter/endpoint"
	"github.com/sagernet/sing-box/adapter/inbound"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/adapter/service"
	"github.com/sagernet/sing-box/dns"
	"github.com/sagernet/sing-box/dns/transport/local"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/anytls"
	"github.com/sagernet/sing-box/protocol/direct"
	"github.com/sagernet/sing-box/protocol/http"
	"github.com/sagernet/sing-box/protocol/hysteria"
	"github.com/sagernet/sing-box/protocol/hysteria2"
	"github.com/sagernet/sing-box/protocol/shadowsocks"
	"github.com/sagernet/sing-box/protocol/socks"
	"github.com/sagernet/sing-box/protocol/ssh"
	"github.com/sagernet/sing-box/protocol/trojan"
	"github.com/sagernet/sing-box/protocol/tuic"
	"github.com/sagernet/sing-box/protocol/vless"
	"github.com/sagernet/sing-box/protocol/vmess"
	singjson "github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"
)

// Dialer runs the outbounds for a set of nodes.
type Dialer struct{ box *box.Box }

func tag(i int) string { return fmt.Sprintf("n%d", i) }

// NewDialer starts sing-box with one outbound per node and nothing else.
func NewDialer(ctx context.Context, nodes []Node) (*Dialer, error) {
	outbounds := []map[string]any{}
	for i, n := range nodes {
		o := map[string]any{"tag": tag(i)}
		for k, v := range n.outbound {
			o[k] = v
		}
		outbounds = append(outbounds, o)
	}
	outbounds = append(outbounds, map[string]any{"type": "direct", "tag": "direct"})
	raw, err := json.Marshal(map[string]any{
		"log":       map[string]any{"disabled": true},
		"dns":       map[string]any{"servers": []any{map[string]any{"type": "local", "tag": "local"}}},
		"outbounds": outbounds,
		"route":     map[string]any{"final": "direct", "default_domain_resolver": "local"},
	})
	if err != nil {
		return nil, err
	}
	// register the proxy protocols and nothing else, to keep the binary small
	out := outbound.NewRegistry()
	direct.RegisterOutbound(out)
	for _, register := range []func(*outbound.Registry){
		anytls.RegisterOutbound, vless.RegisterOutbound, vmess.RegisterOutbound, trojan.RegisterOutbound,
		shadowsocks.RegisterOutbound, hysteria.RegisterOutbound, hysteria2.RegisterOutbound,
		tuic.RegisterOutbound, socks.RegisterOutbound, http.RegisterOutbound, ssh.RegisterOutbound,
	} {
		register(out)
	}
	transports := dns.NewTransportRegistry()
	local.RegisterTransport(transports)
	ctx = box.Context(ctx, inbound.NewRegistry(), out, endpoint.NewRegistry(), transports,
		service.NewRegistry(), certificate.NewRegistry())

	options, err := singjson.UnmarshalExtendedContext[option.Options](ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("node config: %w", err)
	}
	b, err := box.New(box.Options{Context: ctx, Options: options})
	if err != nil {
		return nil, err
	}
	if err := b.Start(); err != nil {
		b.Close()
		return nil, err
	}
	return &Dialer{b}, nil
}

// DialUDP opens a UDP flow to address ("ip:port") through node i.
func (d *Dialer) DialUDP(ctx context.Context, i int, address string) (net.Conn, error) {
	o, ok := d.box.Outbound().Outbound(tag(i))
	if !ok {
		return nil, fmt.Errorf("no node %d", i)
	}
	return o.DialContext(ctx, "udp", M.ParseSocksaddr(address))
}

func (d *Dialer) Close() error { return d.box.Close() }
