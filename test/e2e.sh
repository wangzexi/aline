#!/bin/sh
# End-to-end test in throwaway network namespaces: a client, a server and a machine
# running two proxy nodes, all on one virtual switch. Nothing on the host is touched.
#   sudo test/e2e.sh <aline binary> <sing-box binary>
set -eu
BIN=$(realpath "$1") SINGBOX=$(realpath "$2")
D=$(mktemp -d /tmp/aline-e2e.XXXXXX)
PIDS=""
cleanup() {
	for p in $PIDS; do kill "$p" 2>/dev/null || true; done
	sleep 1
	for n in b s c n; do ip netns del alt-$n 2>/dev/null || true; done
	rm -rf "$D"
}
trap cleanup EXIT INT TERM
c() { ip netns exec alt-c "$@"; }
s() { ip netns exec alt-s "$@"; }
fail() { echo "FAIL: $*"; echo "--- client log"; tail -20 "$D/client.log"; echo "--- server log"; tail -5 "$D/server.log"; exit 1; }

for n in b s c n; do ip netns add alt-$n; ip -n alt-$n link set lo up; done
ip -n alt-b link add br0 type bridge
ip -n alt-b link set br0 up
for n in s c n; do
	ip link add nic0 netns alt-$n type veth peer name to-$n netns alt-b
	ip -n alt-b link set to-$n master br0 up
	ip -n alt-$n link set nic0 up
done
ip -n alt-s addr add 10.201.0.1/24 dev nic0
ip -n alt-c addr add 10.201.0.2/24 dev nic0
ip -n alt-n addr add 10.201.0.11/24 dev nic0
ip -n alt-n addr add 10.201.0.12/24 dev nic0

UUID=11111111-2222-3333-4444-555555555555
cat >"$D/nodes.json" <<EOF
{"log": {"level": "error"}, "inbounds": [
  {"type": "vless", "tag": "a", "listen": "10.201.0.11", "listen_port": 1001, "users": [{"uuid": "$UUID"}]},
  {"type": "shadowsocks", "tag": "b", "listen": "10.201.0.12", "listen_port": 1001, "method": "aes-128-gcm", "password": "test-password"}
]}
EOF
ip netns exec alt-n "$SINGBOX" run -c "$D/nodes.json" >"$D/nodes.log" 2>&1 &
PIDS="$PIDS $!"
# set up the server outside the namespaces, where its public address can be looked up
(cd "$D" && env ALINE_CONFIG="$D/s.json" "$BIN" server --no-service >server.out)
KEY=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["key"])' "$D/aline.json")
# own interface name, so that nothing collides with an aline running on this machine
sed -i 's/^{/{"interface": "alts0",/' "$D/s.json"
# the client file as the server wrote it, pointed at the test network and with
# nodes added; the "direct" entry must be ignored
clientconfig() { # the second node only if $1 is "both"
	cat <<EOF
{"server": "10.201.0.1:47975", "key": "$KEY", "interface": "altc0", "outbounds": [
  {"type": "direct", "tag": "ignored"},
  {"type": "vless", "tag": "HK 1", "server": "10.201.0.11", "server_port": 1001, "uuid": "$UUID"}
EOF
	[ "$1" != both ] || echo '  ,{"type": "shadowsocks", "tag": "SG 2", "server": "10.201.0.12", "server_port": 1001, "method": "aes-128-gcm", "password": "test-password"}'
	echo ']}'
}
clientconfig both >"$D/client.json"
c env ALINE_CONFIG="$D/c.json" "$BIN" client "$D/client.json" --no-service
# `ip netns exec` and `env` both exec, so $! is aline itself
ip netns exec alt-s env ALINE_CONFIG="$D/s.json" "$BIN" run >"$D/server.log" 2>&1 &
SERVER=$!
ip netns exec alt-c env ALINE_CONFIG="$D/c.json" "$BIN" run >"$D/client.log" 2>&1 &
CLIENT=$!
PIDS="$PIDS $SERVER $CLIENT"
status() { c env ALINE_CONFIG="$D/c.json" "$BIN" status "$@"; }
loss() { c ping -q "$@" 10.99.97.1 | grep -o '[0-9.]*% packet loss' | cut -d% -f1; }

sleep 15
echo "== 1. connect"
[ "$(loss -c 20 -i 0.1)" = 0 ] || fail "ping through the tunnel loses packets"
status
echo "== 2. full-size packets both ways"
[ "$(loss -c 20 -i 0.1 -M do -s 1332)" = 0 ] || fail "large packets lost"
echo "ok"
echo "== 3. the server can reach the client"
s ping -q -c 5 -i 0.2 10.99.97.2 | tail -2

echo "== 4. direct path cut completely"
s iptables -A INPUT -s 10.201.0.2 -p udp -j DROP
L=$(loss -c 200 -i 0.05)
echo "loss while cutting over: $L%"
sleep 3
[ "$(loss -c 40 -i 0.05)" = 0 ] || fail "did not recover from losing the direct path"
[ "$(loss -c 20 -i 0.1 -s 1332)" = 0 ] || fail "large packets do not get through without the direct path"
status | head -2
s iptables -F INPUT

echo "== 5. one proxy node dies too"
c iptables -A OUTPUT -d 10.201.0.11 -j DROP
L=$(loss -c 200 -i 0.05)
echo "loss while cutting over: $L%"
sleep 5
[ "$(loss -c 40 -i 0.05)" = 0 ] || fail "did not recover from losing a node"
[ "$(loss -c 20 -i 0.1 -s 1332)" = 0 ] || fail "large packets do not get through without that node"
status | head -2
c iptables -F OUTPUT

echo "== 6. an idle link is nearly silent"
sleep 60
sent() { c cat /sys/class/net/nic0/statistics/tx_packets; }
BEFORE=$(sent)
sleep 60
N=$(($(sent) - BEFORE))
echo "the client sent $N packets in an idle minute"
[ "$N" -lt 200 ] || fail "too chatty when idle"
[ "$(loss -c 40 -i 0.05)" = 0 ] || fail "tunnel broken after being idle"

echo "== 7. editing the config takes effect by itself"
paths() { status_all | grep -cE '(direct|HK 1|SG 2)$'; }
status_all() { status --all | sed -n '/score  delay/,/^$/p'; }
[ "$(paths)" = 3 ] || fail "expected 3 paths before the edit"
echo 'not json' >>"$D/c.json"
sleep 8
[ "$(loss -c 40 -i 0.05)" = 0 ] || fail "a broken file must not stop the tunnel"
grep -q 'carrying on as before' "$D/client.log" || fail "the mistake was not logged"
status 2>&1 | grep -q 'has a mistake' || fail "status must point out the mistake"
# nodes come and go while pinging: nothing may be lost, and the interface stays
ifindex() { c cat /sys/class/net/altc0/ifindex; }
IFACE=$(ifindex)
change() { # $1: one or both nodes, $2: paths expected afterwards
	c ping -q -c 300 -i 0.05 10.99.97.1 >"$D/ping.txt" &
	PING=$!
	clientconfig "$1" >"$D/c.json"
	wait $PING || true
	L=$(grep -o '[0-9.]*% packet loss' "$D/ping.txt")
	echo "$1 node(s): $L"
	[ "$L" = "0% packet loss" ] || fail "packets lost while the nodes changed"
	[ "$(paths)" = "$2" ] || fail "expected $2 paths"
}
change one 2
change both 3
change one 2
[ "$(ifindex)" = "$IFACE" ] || fail "the interface was torn down"

echo "== 8. finds the bandwidth by itself (10 Mbit bottleneck each way)"
for n in c s; do ip netns exec alt-$n tc qdisc add dev nic0 root tbf rate 10mbit burst 32kb latency 500ms; done
for dir in "" -R; do
	ip netns exec alt-s iperf3 -s -1 -B 10.99.97.1 >/dev/null 2>&1 &
	PIDS="$PIDS $!"
	sleep 1
	c iperf3 -c 10.99.97.1 -t 45 $dir >"$D/iperf.txt" &
	IPERF=$!
	sleep 20
	RTT=$(c ping -q -c 100 -i 0.2 10.99.97.1 | awk -F/ '/^rtt/ {printf "%d", $5}')
	wait $IPERF
	echo "${dir:-upload}: $(grep receiver "$D/iperf.txt" | awk '{print $7, $8}'), ping while full ${RTT} ms"
	[ "$RTT" -lt 150 ] || fail "latency under load is ${RTT} ms"
	status | grep 'send limit' || true
	sleep 5
done

echo "== 9. stopping cleans up"
kill -TERM $CLIENT $SERVER
sleep 2
c ip link show altc0 >/dev/null 2>&1 && fail "client interface left behind"
s ip link show alts0 >/dev/null 2>&1 && fail "server interface left behind"
echo "--- client log"
cat "$D/client.log"
echo "ALL PASSED"
