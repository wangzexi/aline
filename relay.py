#!/usr/bin/env python3
"""aqiao: two-path redundant UDP relay carrying WireGuard between a client and a server.

  relay.py c   on sh: WireGuard -> 127.0.0.1:47984 -> two of N paths (sing-box nodes + direct)
  relay.py s   on sg: paths -> 127.0.0.1:47985 (WireGuard); replies go to the same two paths

WireGuard's replay window drops the duplicate copy, so there is no dedup here.
Every path is probed all the time; the client picks the pair and tells the server in each header.

DUP=auto: packets up to SMALL bytes always go over both paths. Larger ones use only the primary
path while it is clean, and both paths as soon as it shows loss or lateness. The first path byte in
the header is the primary; its high bit tells the server to duplicate large packets too.
"""
import collections, hashlib, itertools, json, os, select, socket, struct, subprocess, sys, time

MAGIC = b'SHSGPROBE\xfe\x02'          # sg's NAT rule matches the 'SHSGPROBE' prefix
HDR = struct.Struct('!cBBBII')        # type, path, active a, active b, epoch, seq
HLEN = len(MAGIC) + HDR.size + 4
def addr_env(name):
    host, port = os.environ[name].rsplit(':', 1)
    return host, int(port)


DIR = os.path.dirname(os.path.abspath(__file__))
WG_SH, WG_SG = ('127.0.0.1', 47984), ('127.0.0.1', 47985)
KEY = open(os.path.join(DIR, 'relay.key'), 'rb').read().strip()[:32]
DUP = os.environ.get('DUP', 'auto')   # auto | all | small (only packets <= SMALL are duplicated)
SMALL = 300
MIRROR = 0x80                         # flag on the primary path id: duplicate large packets too
WINDOW = 20                           # s of probes that decide whether the primary is clean
BAD_PROBES = 3                        # this many lost or late in WINDOW (about 3%) turns mirroring on
HOLD = float(os.environ.get('HOLD', 60))   # s the primary must stay clean before mirroring stops
# tunnel shaping on sh: its uplink is 6 Mbit and mirrored traffic costs twice
RATE = {True: os.environ.get('RATE_MIRROR', '2000kbit'), False: os.environ.get('RATE_SINGLE', '3500kbit')}


def mac(head, body):
    return hashlib.blake2s(head + body[:32], key=KEY, digest_size=4).digest()


def pack(kind, pid, a, b, epoch, seq, body=b''):
    head = HDR.pack(kind, pid, a, b, epoch, seq)
    return MAGIC + head + mac(head, body) + body


def unpack(d):
    if len(d) < HLEN or not d.startswith(MAGIC):
        return None
    head = d[len(MAGIC):len(MAGIC) + HDR.size]
    body = d[HLEN:]
    if d[len(MAGIC) + HDR.size:HLEN] != mac(head, body):
        return None
    return HDR.unpack(head) + (body,)


def udp(bind=None, conn=None):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4 << 20)
    if bind:
        s.bind(bind)
    if conn:
        s.connect(conn)
    s.setblocking(False)
    return s


def send(s, d, addr=None):
    try:
        s.sendto(d, addr) if addr else s.send(d)
    except OSError:
        pass


class Path:
    def __init__(self, pid, name, sock):
        self.pid, self.name, self.sock = pid, name, sock
        self.pending = collections.OrderedDict()   # seq -> send time
        self.samples = collections.deque()         # (send time, rtt ms or None)
        self.last_echo = 0.0
        self.next_probe = 0.0

    def expire(self, now):
        while self.pending:
            seq, t = next(iter(self.pending.items()))
            if now - t < 2.0:
                break
            del self.pending[seq]
            self.samples.append((t, None))
        while self.samples and now - self.samples[0][0] > 120:
            self.samples.popleft()

    def stalled(self, now):
        """oldest unanswered probe older than 1 s: stop feeding it data, it would only queue up"""
        return bool(self.pending) and now - next(iter(self.pending.values())) > 1.0

    def trouble(self, now):
        """why large packets should not rely on this path alone, or None"""
        if sum(1 for t in itertools.islice(self.pending.values(), 2) if now - t > 0.5) == 2:
            return 'two probes unanswered for 0.5s'
        bad = sum(1 for t, r in self.samples if now - t < WINDOW and (r is None or r > 200))
        return f'{bad} probes lost or late in {WINDOW}s' if bad >= BAD_PROBES else None

    def dead(self, now, limit=3.0):
        return now - self.last_echo > limit

    def bad_seconds(self):
        return {int(t) for t, r in self.samples if r is None or r > 200}

    def score(self):
        """lower is better, in ms: 80th percentile rtt plus 1000 ms x share of late/lost probes"""
        if len(self.samples) < 15:
            return None
        good = sorted(r for _, r in self.samples if r is not None and r <= 200)
        bad = 1 - len(good) / len(self.samples)
        return (good[int(len(good) * .8)] if good else 200) + 1000 * bad


def together(x, y):
    """penalty for two paths going bad in the same second"""
    return 1000 * len(x.bad_seconds() & y.bad_seconds()) / 120


def client():
    server_public = addr_env('AQIAO_SERVER')       # public ip:port of the server
    names = json.load(open(os.path.join(DIR, 'nodes.names')))
    paths = [Path(i, n, udp(conn=('127.0.0.1', 50000 + i))) for i, n in enumerate(names)]
    paths.append(Path(len(names), 'direct', udp(conn=server_public)))
    # nodes behind one entry address fail together, so never pair them while there is a choice
    servers = [o['server'] for o in json.load(open(os.path.join(DIR, 'nodes.json')))['outbounds'][:len(names)]]
    for p, host in zip(paths, servers + [server_public[0]]):
        try:
            p.entry = socket.gethostbyname(host)
        except OSError:
            p.entry = host

    def apart(cands, other):
        return [p for p in cands if p.entry != other.entry] or cands

    by_sock = {p.sock: p for p in paths}
    local = udp(bind=WG_SH)
    wg_addr = None
    prefer = [names.index(n) for n in ('HK A07', 'SG 02 D') if n in names] or [0, 1]
    active = [paths[i] for i in prefer[:2]]
    epoch = int(time.time())
    seq = itertools.count()
    start = time.time()
    next_eval, next_status, last_swap, streak, swaps = start + 12, 0, 0, 0, []
    counters = collections.Counter()
    primary, mirror = active[0], DUP != 'small'
    last_trouble, next_mode = start, 0

    def shape(on):
        try:
            subprocess.run(['tc', 'qdisc', 'change', 'dev', 'aqiao0', 'root', 'cake', 'bandwidth', RATE[on]], check=False)
        except OSError:
            pass

    shape(mirror)

    def swap(old, new, why, now):
        nonlocal epoch, last_swap, streak
        active[active.index(old)] = new
        epoch = max(epoch + 1, int(now))
        last_swap, streak = now, 0
        line = f'{time.strftime("%m-%d %H:%M:%S")} swap {old.name} -> {new.name} ({why})'
        swaps.append(line)
        del swaps[:-20]
        print(line, flush=True)

    while True:
        now = time.time()
        for p in paths:
            p.expire(now)
        if now >= next_mode or primary not in active:
            next_mode = now + 0.1
            # look at the path that has been carrying the data before moving away from it
            carrier, why = primary, primary.trouble(now)
            rank = lambda p: (p.stalled(now), p.trouble(now) is not None, p.score() or 1e4)
            best = min(active, key=rank)
            # keep the current primary unless the other one is clearly better, to avoid reordering
            if primary not in active or rank(best)[:2] < rank(primary)[:2] or rank(primary)[2] - rank(best)[2] > 15:
                if best is not primary:
                    primary = best
                    epoch = max(epoch + 1, int(now))
            if DUP == 'auto':
                if not why:
                    carrier, why = primary, primary.trouble(now)
                if why:
                    last_trouble = now
                want = bool(why) or (mirror and now - last_trouble < HOLD)
                if want != mirror:
                    mirror = want
                    epoch = max(epoch + 1, int(now))
                    counters['mode_changes'] += 1
                    shape(mirror)
                    print(f'{time.strftime("%m-%d %H:%M:%S")} mode {"mirror" if mirror else "single"} '
                          f'({carrier.name}: {why or f"clean for {HOLD:.0f}s"})', flush=True)
        secondary = next(p for p in active if p is not primary)
        a, b = primary.pid | (MIRROR if mirror else 0), secondary.pid
        for p in paths:
            if now >= p.next_probe:
                p.next_probe = now + (0.2 if p in active or now - start < 10 else 2.0)
                n = next(seq)
                p.pending[n] = now
                send(p.sock, pack(b'P', p.pid, a, b, epoch, n))

        ready = select.select([local] + list(by_sock), [], [], 0.02)[0]
        for s in ready:
            for _ in range(64):
                try:
                    d, addr = s.recvfrom(65535)
                except OSError:
                    break
                now = time.time()
                if s is local:
                    wg_addr = addr
                    both = [primary, secondary]
                    targets = [p for p in both if not p.stalled(now)] or both
                    if not mirror and len(d) > SMALL:
                        targets = targets[:1]
                    for p in targets:
                        send(p.sock, pack(b'D', p.pid, a, b, epoch, 0, d))
                    counters['up_pkts'] += 1
                    counters['up_copies'] += len(targets)
                    continue
                m = unpack(d)
                if not m:
                    continue
                kind, _, _, _, _, n, body = m
                p = by_sock[s]
                if kind == b'E' and n in p.pending:
                    t = p.pending.pop(n)
                    p.samples.append((t, (now - t) * 1000))
                    p.last_echo = now
                elif kind == b'D' and wg_addr:
                    send(local, body, wg_addr)
                    counters['down_copies'] += 1

        now = time.time()
        counters['mirror_now'] = int(mirror)
        # a dead active path is replaced at once
        # with both stalled there is nothing to fall back on, so give up on them sooner
        limit = 1.2 if all(p.stalled(now) for p in active) else 3.0
        # if nothing at all has answered lately the problem is our own uplink: swapping cannot help
        alive = now - max(p.last_echo for p in paths) < 0.8
        for old in list(active):
            if alive and now - start > 12 and old.dead(now, limit):
                other = next(p for p in active if p is not old)
                cands = apart([p for p in paths if p not in active and not p.dead(now) and not p.stalled(now)], other)
                if cands:
                    swap(old, min(cands, key=lambda p: (500 if p.score() is None else p.score()) + together(p, other)), f'no reply for {limit}s', now)
        # otherwise replace the weaker one only when a candidate stays clearly better
        if now >= next_eval:
            next_eval = now + 5
            scored = [p for p in paths if p.score() is not None and not p.dead(now)]
            if len(scored) >= 2:
                if not swaps and now - start < 20:
                    pairs = list(itertools.combinations(scored, 2))
                    best = min([c for c in pairs if c[0].entry != c[1].entry] or pairs,
                               key=lambda c: c[0].score() + c[1].score() + together(*c))
                    for old, new in zip([p for p in active if p not in best], [p for p in best if p not in active]):
                        swap(old, new, 'initial pick', now)
                    last_swap = now
                else:
                    cur = lambda p: p.score() if p.score() is not None else 1e4
                    worst = max(active, key=cur)
                    other = next(p for p in active if p is not worst)
                    have = cur(worst) + together(worst, other)
                    cands = apart([p for p in scored if p not in active], other)
                    if cands:
                        c = min(cands, key=lambda p: p.score() + together(p, other))
                        want = c.score() + together(c, other)
                        streak = streak + 1 if want < 0.7 * have and have - want > 30 else 0
                        if streak >= 3 and now - last_swap > 60:
                            swap(worst, c, f'score {have:.0f} -> {want:.0f}', now)

        if now >= next_status:
            next_status = now + 2
            table = []
            for p in paths:
                rtts = sorted(r for _, r in p.samples if r is not None)
                bad = sum(1 for _, r in p.samples if r is None or r > 200)
                table.append({'name': p.name, 'entry': p.entry, 'active': p in active, 'n': len(p.samples),
                              'p50': round(rtts[len(rtts) // 2]) if rtts else None,
                              'bad%': round(100 * bad / len(p.samples), 1) if p.samples else None,
                              'score': round(p.score()) if p.score() is not None else None})
            with open('/run/aqiao.tmp', 'w') as f:
                mode = f'{DUP}/{"mirror" if mirror else "single"} primary {primary.name}'
                json.dump({'active': [p.name for p in active], 'dup': mode, 'counters': counters,
                           'swaps': swaps, 'paths': table}, f, ensure_ascii=False)
            os.replace('/run/aqiao.tmp', '/run/aqiao.json')


def server():
    pub = udp(bind=addr_env('AQIAO_LISTEN'))
    wg = udp(conn=WG_SG)
    addrs, active, epoch, mirror = {}, (None, None), 0, True
    while True:
        for s in select.select([pub, wg], [], [])[0]:
            for _ in range(64):
                try:
                    d, addr = s.recvfrom(65535)
                except OSError:
                    break
                if s is wg:
                    # the client decides: active is (primary, secondary), mirror its large-packet mode
                    targets = [i for i in dict.fromkeys(active) if i in addrs]
                    if not mirror and len(d) > SMALL:
                        targets = targets[:1]
                    for i in targets:
                        send(pub, pack(b'D', i, 0, 0, epoch, 0, d), addrs[i])
                    continue
                m = unpack(d)
                if not m:
                    if d.startswith(b'SHSGPROBE') and not d.startswith(MAGIC):
                        send(pub, d, addr)      # plain echo used by nodeprobe.py / nodelog.py
                    continue
                kind, pid, a, b, ep, n, body = m
                addrs[pid] = addr
                if ep > epoch or (ep == epoch and active == (None, None)):
                    epoch, active, mirror = ep, (a & ~MIRROR, b), bool(a & MIRROR)
                if kind == b'P':
                    send(pub, pack(b'E', pid, a, b, ep, n), addr)
                elif kind == b'D':
                    send(wg, body)


client() if sys.argv[1] == 'c' else server()
