#!/bin/sh
systemctl stop aqiao-relay 2>/dev/null; systemctl reset-failed aqiao-relay 2>/dev/null
iptables -t nat -S PREROUTING | grep -w aqiao | sed 's/^-A/-D/' | while read -r l; do eval "iptables -t nat $l"; done
ip link del aqiao0 2>/dev/null
true
