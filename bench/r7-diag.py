"""Chan doan GET (vong 7): python3 -I bench/r7-diag.py FILE.gws
Chia khoang lay mau 200 ms theo moi gateway: 'flush' (co lan ghi HDD cua flusher dang chay o dau hoac cuoi khoang) hay 'rong'.
In so GET theo khoang cua packgw_get_read_ms / packgw_get_stat_ms moi loai khoang va ty le thoi gian."""
import json, sys, collections, re
rows = [json.loads(l) for l in open(sys.argv[1]) if l.strip()]
def bk(d, name):
    h = {}
    for k, v in d.items():
        m = re.match(r'%s_bucket_total\{upto="([^"]+)"\}' % name, k)
        if m: h[m.group(1)] = v
    return h
def key(u): return float('inf') if u == '+Inf' else float(u)
def pct(h, p):
    tot = sum(h.values()); acc = 0
    if not tot: return '-'
    for u in sorted(h, key=key):
        acc += h[u]
        if acc >= tot * p: return '<=' + u
agg = {c: {n: collections.Counter() for n in ('packgw_get_read_ms', 'packgw_get_stat_ms')} for c in ('flush', 'rong')}
dur = collections.Counter()
for gi in (0, 1, 2):
    prev = None
    for r in rows:
        d = r.get(str(gi))
        if not d: continue
        if prev is not None:
            pt, pd = prev
            act = pd.get('packgw_wal_flush_active', 0) > 0 or d.get('packgw_wal_flush_active', 0) > 0
            c = 'flush' if act else 'rong'
            dur[c] += r['t'] - pt
            for n in agg[c]:
                a, b = bk(pd, n), bk(d, n)
                for u in b: agg[c][n][u] += b[u] - a.get(u, 0)
        prev = (r['t'], d)
tot = sum(dur.values())
for c in agg:
    print(f"{c}: {100*dur[c]/tot:.0f}% thoi gian", end='; ')
    for n, h in agg[c].items():
        print(f"{n[6:]} n={sum(h.values()):.0f} p50{pct(h,.5)} p99{pct(h,.99)} >=100ms={100*sum(v for u,v in h.items() if key(u)>100)/max(1,sum(h.values())):.1f}%", end='; ')
    print()
