#!/usr/bin/env python3
"""on sh. test.py echo (on sg) | test.py perf | test.py fail"""
import os,socket,sys,time,threading,json,subprocess as sp,re
if sys.argv[1]=='echo':
    s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(('0.0.0.0',47982)); s.listen()
    def h(c):
        while True:
            d=c.recv(200)
            if not d: break
            c.sendall(d)
    while True:
        c,_=s.accept(); threading.Thread(target=h,args=(c,),daemon=True).start()
PATHS={'new(2-node)':'10.99.98.2','fec(old)':'10.99.99.2','direct(ts)':os.environ.get('TS_PEER','100.64.0.1')}
def probe(ip,secs,out,key):
    r=[]
    try:
        c=socket.create_connection((ip,47982),timeout=20); c.settimeout(20); c.setsockopt(socket.IPPROTO_TCP,socket.TCP_NODELAY,1)
        end=time.time()+secs
        while time.time()<end:
            t=time.time(); c.sendall(b'x'*100); n=0
            while n<100: n+=len(c.recv(200))
            r.append((time.time()-t)*1000); time.sleep(0.1)
    except Exception as e: out[key]=f'err {e}'; return
    r.sort(); out[key]=f'n={len(r)} p50={r[len(r)//2]:.0f} p99={r[int(len(r)*.99)]:.0f} max={r[-1]:.0f}'
def latency(title,secs=30):
    out={}; T=[threading.Thread(target=probe,args=(ip,secs,out,k)) for k,ip in PATHS.items()]
    [t.start() for t in T]; [t.join() for t in T]
    print('##',title)
    for k in PATHS: print(f'  {k:12}',out.get(k))
def iperf(args,secs=15):
    p=sp.run(f'timeout {secs+30} iperf3 -J -p 47969 -t {secs} {args}',shell=True,capture_output=True,text=True)
    d=json.loads(p.stdout or '{}'); e=d.get('end',{}); s=e.get('sum_received') or e.get('sum')
    if not s: return d.get('error','fail')
    out=f'{s["bits_per_second"]/1e6:.2f} Mbit'
    if 'lost_percent' in s: out+=f' lost={s["lost_percent"]:.2f}%'
    return out
if sys.argv[1]=='perf':
    for label,args in (('udp up 500K','-u -b 500K -l 1000'),('udp up 2M','-u -b 2M -l 1000'),('tcp up','-O 3'),('tcp down','-O 3 -R')):
        for k,ip in list(PATHS.items())[:2]:
            print(f'{label:12} {k:12} {iperf(f"-c {ip} {args}")}',flush=True); time.sleep(3)
    latency('latency, idle')
    p=sp.Popen('timeout 60 iperf3 -c 10.99.98.2 -p 47969 -t 34',shell=True,stdout=sp.DEVNULL); time.sleep(3)
    latency('latency while new tunnel uploads at full speed'); p.wait()
if sys.argv[1]=='fail':
    names=json.load(open('/opt/aqiao/nodes.names'))
    state=lambda:json.load(open('/run/aqiao.json'))
    def block(n,on):
        port=str(50000+names.index(n)); op='-I' if on else '-D'
        sp.run(['iptables',op,'OUTPUT','-o','lo','-p','udp','--dport',port,'-j','DROP']); sp.run(['iptables',op,'INPUT','-i','lo','-p','udp','--sport',port,'-j','DROP'])
    for title,count in (('cut ONE active path',1),('cut BOTH active paths',2)):
        cut=[n for n in state()['active'] if n!='direct'][:count]
        ping=sp.Popen('ping -D -i 0.02 -w 25 10.99.98.2',shell=True,stdout=sp.PIPE,text=True)
        time.sleep(5)
        try:
            for n in cut: block(n,True)
            time.sleep(15); during=state()
            out=ping.communicate()[0]
        finally:
            for n in cut: block(n,False)
        t=[float(a) for a in re.findall(r'\[([\d.]+)\].*icmp_seq=\d+ ttl',out)]
        print(f'## {title}: {cut} -> now {during["active"]} | ping {re.search(r"[0-9.]+% packet loss",out).group(0)} | longest gap {max(y-x for x,y in zip(t,t[1:]))*1000:.0f} ms')
        time.sleep(20)
    for l in state()['swaps'][-6:]: print('  ',l)
