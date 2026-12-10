#!/usr/bin/env python3
"""every 10 min: 60 s ping on the three paths at once, plus what the relay is doing"""
import os,subprocess as sp,re,time,json,datetime
T={'new':'10.99.98.2','fec':'10.99.99.2','ts':os.environ.get('TS_PEER','100.64.0.1')}
while True:
    P={k:sp.Popen(['ping','-i','0.1','-c','600','-w','70',ip],stdout=sp.PIPE,text=True) for k,ip in T.items()}
    row={'t':f'{datetime.datetime.now():%m-%d %H:%M}'}
    for k,p in P.items():
        o=p.communicate()[0]; r=sorted(float(x) for x in re.findall(r'time=([\d.]+)',o)); m=re.search(r'([\d.]+)% packet loss',o)
        row[k]={'loss':float(m.group(1)) if m else None,'p50':round(r[len(r)//2]) if r else None,'p99':round(r[int(.99*(len(r)-1))]) if r else None,'max':round(r[-1]) if r else None}
    d=json.load(open('/run/aqiao.json'))
    row['active']=d['active']; row['swaps']=d['swaps'][-10:]
    row['paths']={p['name']:[p['p50'],p['bad%']] for p in d['paths']}
    print(json.dumps(row,ensure_ascii=False),flush=True)
    time.sleep(540)
