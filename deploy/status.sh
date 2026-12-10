#!/bin/sh
python3 - <<'PY'
import json
d=json.load(open('/run/aqiao.json'))
c=d['counters']
print('active:',' + '.join(d['active']),'| dup:',d['dup'],'| copies/pkt up:',round(c.get('up_copies',0)/max(c.get('up_pkts',1),1),2))
for p in sorted(d['paths'],key=lambda p:(not p['active'],p['score'] if p['score'] is not None else 1e9)):
    print(('* ' if p['active'] else '  ')+p['name'].ljust(8),'score',p['score'],'p50',p['p50'],'bad%',p['bad%'])
print(*d['swaps'][-5:],sep='\n')
PY
