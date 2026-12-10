#!/bin/sh -e
# domestic side. needs in /opt/aqiao: relay.py relay.key wg.key config.env nodes.json nodes.names sing-box
cd /opt/aqiao
. ./config.env
./down-client.sh
systemd-run -q --unit=aqiao-nodes -p Restart=always /opt/aqiao/sing-box run -c /opt/aqiao/nodes.json
ip link add aqiao0 type wireguard
wg set aqiao0 private-key /opt/aqiao/wg.key peer "$PEER_PUBKEY" allowed-ips 10.99.98.2/32 endpoint 127.0.0.1:47984 persistent-keepalive 15
ip addr add 10.99.98.1/30 dev aqiao0
ip link set aqiao0 mtu 1360 up  # tailscale packets need 1340
# uplink shaping; relay.py switches between the single and mirrored rate. cake lets small flows jump the queue
tc qdisc replace dev aqiao0 root cake bandwidth 2000kbit
systemd-run -q --unit=aqiao-relay -p Restart=always -p RestartSec=1 -E DUP=${DUP:-auto} -E AQIAO_SERVER="$AQIAO_SERVER" \
  -p StandardOutput=append:/opt/aqiao/relay.log /usr/bin/python3 /opt/aqiao/relay.py c
