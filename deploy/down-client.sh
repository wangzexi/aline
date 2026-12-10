#!/bin/sh
systemctl stop aqiao-relay aqiao-nodes 2>/dev/null; systemctl reset-failed aqiao-relay aqiao-nodes 2>/dev/null
ip link del aqiao0 2>/dev/null
true
