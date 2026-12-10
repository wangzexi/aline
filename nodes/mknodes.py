import base64,urllib.parse as u,json,os,re,sys
# usage: AQIAO_SERVER=ip:port mknodes.py <subscription file> <output dir>
f,outdir=sys.argv[1],sys.argv[2]
host,port=os.environ['AQIAO_SERVER'].rsplit(':',1)
t=open(f,'rb').read().strip()
if b'://' not in t: t=base64.b64decode(t+b'===')
want=['HK 01 D','HK 02 D','HK 03 D','HK 04 D','SG 01 D','SG 02 D','SG 03 D','SG 04 D','JP 01 D','JP 02 D','HK A01','HK A02','HK A07','HK A08','SG A01','SG A02','SG A03','TW A01','JP A01','JP A02']
nodes=[]
for l in t.decode().splitlines():
    if '://' not in l: continue
    p=u.urlsplit(l.strip()); name=u.unquote(p.fragment); q=dict(u.parse_qsl(p.query))
    w=next((x for x in want if name==x or name.startswith(x+' ')),None)
    if not w or any(n['name']==w for n in nodes): continue
    o={'server':p.hostname,'server_port':p.port}
    tls={'enabled':True,'server_name':q.get('sni') or q.get('peer') or p.hostname}
    if q.get('insecure')=='1' or q.get('allowInsecure')=='1': tls['insecure']=True
    if q.get('fp'): tls['utls']={'enabled':True,'fingerprint':q['fp']}
    if p.scheme=='anytls': o.update(type='anytls',password=u.unquote(p.username),tls=tls)
    elif p.scheme=='vless':
        o.update(type='vless',uuid=u.unquote(p.username),packet_encoding='xudp')
        if q.get('flow'): o['flow']=q['flow']
        sec=q.get('security','none')
        if sec=='reality': tls['reality']={'enabled':True,'public_key':q.get('pbk',''),'short_id':q.get('sid','')}; tls.setdefault('utls',{'enabled':True,'fingerprint':'chrome'})
        if sec in('tls','reality'): o['tls']=tls
        if q.get('type')=='ws': o['transport']={'type':'ws','path':q.get('path','/'),'headers':({'Host':q['host']} if q.get('host') else {})}
        elif q.get('type')=='grpc': o['transport']={'type':'grpc','service_name':q.get('serviceName','')}
    else: continue
    nodes.append({'name':w,'o':o})
inb=[];out=[];rules=[]
for i,n in enumerate(nodes):
    o=n['o'];o['tag']=f'n{i}';out.append(o)
    inb.append({'type':'direct','tag':f'i{i}','listen':'127.0.0.1','listen_port':50000+i,'network':'udp','override_address':host,'override_port':int(port)})
    rules.append({'inbound':f'i{i}','outbound':f'n{i}'})
def save(name,data):
    with open(os.open(os.path.join(outdir,name),os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600),'w') as w: json.dump(data,w,ensure_ascii=False)
save('nodes.names',[n['name'] for n in nodes])
save('nodes.json',{'log':{'level':'error'},'dns':{'servers':[{'type':'local','tag':'local'}]},'inbounds':inb,'outbounds':out+[{'type':'direct','tag':'d'}],'route':{'rules':rules,'final':'d','default_domain_resolver':'local'}})
print(len(nodes),'nodes written to',outdir)
