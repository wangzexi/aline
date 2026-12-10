package proxy

// Share links, the form proxy services hand out.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

var errBadLink = errors.New("not a supported share link")

// parseLink understands vless, vmess, trojan, anytls, ss, hysteria2 (hy2), tuic
// and socks5 links. Anything else can be given as a sing-box outbound instead.
func parseLink(line string) (Node, error) {
	scheme, rest, ok := strings.Cut(line, "://")
	if !ok {
		return Node{}, errBadLink
	}
	switch scheme {
	case "vmess":
		return parseVMess(rest)
	case "ss":
		return parseShadowsocks(rest)
	}
	u, err := url.Parse(line)
	if err != nil || u.Hostname() == "" {
		return Node{}, errBadLink
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return Node{}, errBadLink
	}
	q := u.Query()
	var user, password string
	if u.User != nil {
		user = u.User.Username()
		password, _ = u.User.Password()
	}
	if user == "" && scheme != "socks5" && scheme != "socks" {
		return Node{}, errBadLink
	}

	sni := first(q.Get("sni"), q.Get("peer"), u.Hostname())
	tls := map[string]any{"enabled": true, "server_name": sni}
	if first(q.Get("insecure"), q.Get("allowInsecure"), q.Get("allow_insecure")) == "1" {
		tls["insecure"] = true
	}
	if fp := q.Get("fp"); fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	if alpn := q.Get("alpn"); alpn != "" {
		tls["alpn"] = strings.Split(alpn, ",")
	}

	o := map[string]any{"server": u.Hostname(), "server_port": port}
	switch scheme {
	case "anytls":
		o["type"], o["password"], o["tls"] = "anytls", user, tls
	case "vless":
		o["type"], o["uuid"], o["packet_encoding"] = "vless", user, "xudp"
		set(o, "flow", q.Get("flow"))
		switch q.Get("security") {
		case "reality":
			tls["reality"] = map[string]any{"enabled": true, "public_key": q.Get("pbk"), "short_id": q.Get("sid")}
			if tls["utls"] == nil {
				tls["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
			}
			o["tls"] = tls
		case "tls":
			o["tls"] = tls
		}
		setTransport(o, q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName"))
	case "trojan":
		o["type"], o["password"], o["tls"] = "trojan", user, tls
		setTransport(o, q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName"))
	case "hysteria2", "hy2":
		if password != "" {
			user += ":" + password
		}
		o["type"], o["password"], o["tls"] = "hysteria2", user, tls
		if kind := q.Get("obfs"); kind != "" {
			o["obfs"] = map[string]any{"type": kind, "password": q.Get("obfs-password")}
		}
	case "tuic":
		o["type"], o["uuid"], o["password"], o["tls"] = "tuic", user, password, tls
		set(o, "congestion_control", q.Get("congestion_control"))
		set(o, "udp_relay_mode", q.Get("udp_relay_mode"))
	case "socks5", "socks":
		o["type"] = "socks"
		set(o, "username", user)
		set(o, "password", password)
	default:
		return Node{}, errBadLink
	}
	return Node{Name: first(u.Fragment, u.Host), Host: u.Hostname(), outbound: o}, nil
}

// parseShadowsocks takes both ss://base64(method:password)@host:port and the
// older ss://base64(method:password@host:port).
func parseShadowsocks(rest string) (Node, error) {
	rest, fragment, _ := strings.Cut(rest, "#")
	rest, query, _ := strings.Cut(rest, "?")
	rest = strings.TrimSuffix(rest, "/")
	if strings.Contains(query, "plugin=") {
		return Node{}, errBadLink
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		whole, ok := decode(rest)
		if at = strings.LastIndex(whole, "@"); !ok || at < 0 {
			return Node{}, errBadLink
		}
		rest = whole
	}
	userinfo, address := rest[:at], rest[at+1:]
	if plain, ok := decode(userinfo); ok && strings.Contains(plain, ":") {
		userinfo = plain
	} else if plain, err := url.PathUnescape(userinfo); err == nil {
		userinfo = plain
	}
	method, password, ok := strings.Cut(userinfo, ":")
	host, portText, err := net.SplitHostPort(address)
	port, portErr := strconv.Atoi(portText)
	if !ok || err != nil || portErr != nil {
		return Node{}, errBadLink
	}
	name, err := url.PathUnescape(fragment)
	if err != nil {
		name = fragment
	}
	return Node{Name: first(name, address), Host: host, outbound: map[string]any{
		"type": "shadowsocks", "server": host, "server_port": port, "method": method, "password": password,
	}}, nil
}

// parseVMess takes vmess://base64(JSON).
func parseVMess(rest string) (Node, error) {
	text, ok := decode(rest)
	var v map[string]any
	if !ok || json.Unmarshal([]byte(text), &v) != nil {
		return Node{}, errBadLink
	}
	get := func(key string) string { // numbers and strings are both used
		if v[key] == nil {
			return ""
		}
		return fmt.Sprint(v[key])
	}
	port, err := strconv.Atoi(get("port"))
	if err != nil || get("add") == "" || get("id") == "" {
		return Node{}, errBadLink
	}
	alterID, _ := strconv.Atoi(get("aid"))
	o := map[string]any{
		"type": "vmess", "server": get("add"), "server_port": port, "uuid": get("id"),
		"alter_id": alterID, "security": first(get("scy"), "auto"), "packet_encoding": "xudp",
	}
	if get("tls") == "tls" {
		o["tls"] = map[string]any{"enabled": true, "server_name": first(get("sni"), get("host"), get("add"))}
	}
	setTransport(o, get("net"), get("path"), get("host"), get("path"))
	return Node{Name: first(get("ps"), get("add")), Host: get("add"), outbound: o}, nil
}

func setTransport(o map[string]any, kind, path, host, service string) {
	switch kind {
	case "ws":
		t := map[string]any{"type": "ws", "path": path}
		if host != "" {
			t["headers"] = map[string]any{"Host": host}
		}
		o["transport"] = t
	case "grpc":
		o["transport"] = map[string]any{"type": "grpc", "service_name": service}
	}
}

// decode accepts base64 in any of its usual spellings.
func decode(s string) (string, bool) {
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), true
		}
	}
	return "", false
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func set(o map[string]any, key, value string) {
	if value != "" {
		o[key] = value
	}
}
