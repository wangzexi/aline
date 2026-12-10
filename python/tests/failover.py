import json,subprocess as sp,time,re
names=json.load(open('/opt/aqiao/nodes.names'))
state=lambda:json.load(open('/run/aqiao.json'))
def block(n,op):
    port=str(50000+names.index(n))
    sp.run(['iptables',op,'OUTPUT','-o','lo','-p','udp','--dport',port,'-j','DROP']); sp.run(['iptables',op,'INPUT','-i','lo','-p','udp','--sport',port,'-j','DROP'])
def go(title,cut):
    n=state()['active'][0] if cut else None
    ping=sp.Popen('ping -D -i 0.02 -w 18 10.99.98.2',shell=True,stdout=sp.PIPE,text=True)
    t0=time.time(); time.sleep(5); tc=time.time()
    try:
        if cut: block(n,'-I')
        out=ping.communicate()[0]
    finally:
        if cut: block(n,'-D')
    r=[(float(a),float(b)) for a,b in re.findall(r'\[([\d.]+)\].*icmp_seq=\d+ ttl=\d+ time=([\d.]+)',out)]
    gaps=[(round((y[0]-x[0])*1000),round(x[0]-tc,1)) for x,y in zip(r,r[1:]) if y[0]-x[0]>0.15]
    print(title,n,re.search(r'[\d.]+% packet loss',out).group(0),'max rtt',max(b for _,b in r),'gaps(ms, s after cut)',gaps[:5],flush=True)
    time.sleep(15)
for i in range(2): go('no cut ',False)
for i in range(3): go('cut one',True)
