#!/bin/sh -e
# overseas side. needs in /opt/aqiao: relay.py relay.key wg.key config.env
cd /opt/aqiao
. ./config.env
./down-server.sh
ip link add aqiao0 type wireguard
wg set aqiao0 listen-port 47985 private-key /opt/aqiao/wg.key peer "$PEER_PUBKEY" allowed-ips 10.99.98.1/32
ip addr add 10.99.98.2/30 dev aqiao0
ip link set aqiao0 mtu 1360 up  # tailscale packets need 1340
tc qdisc replace dev aqiao0 root cake bandwidth 8mbit
# the direct path shares an already-open UDP port: packets starting with SHSGPROBE are redirected to the relay
iptables -t nat -I PREROUTING -p udp --dport "${AQIAO_SERVER##*:}" -m string --algo bm --string SHSGPROBE -m comment --comment aqiao -j REDIRECT --to-ports "${AQIAO_LISTEN##*:}"
systemd-run -q --unit=aqiao-relay -p Restart=always -p RestartSec=1 -E AQIAO_LISTEN="$AQIAO_LISTEN" /usr/bin/python3 /opt/aqiao/relay.py s
