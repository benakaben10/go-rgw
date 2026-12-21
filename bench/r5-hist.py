"""Histogram delta (post - pre) cua 3 gateway tu mau tho cua run1: python3 -I bench/r5-hist.py RAW TAG
Bo dem 'upto' khong tich luy. In so lan, trung binh, p50/p99/max-bucket cua gate_wait, lane_wait, wal_write, flush_write (ms), flush_write_kib."""
import re, sys, collections
raw, tag = sys.argv[1:3]
def load(p):
    d = collections.Counter()
    for l in open(p):
        m = re.match(r'(packgw_\w+?)(?:_bucket_total\{upto="([^"]+)"\}|_(count|sum)) (\S+)', l)
        if m:
            name, up, cs, v = m.groups()
            d[(name, up or cs)] += float(v)
    return d
a, b = load(f'{raw}/{tag}.gw.pre'), load(f'{raw}/{tag}.gw.post')
def q(h, p):
    tot = sum(h.values()); acc = 0
    for k, v in sorted(h.items(), key=lambda kv: float('inf') if kv[0] == '+Inf' else float(kv[0])):
        acc += v
        if acc >= tot * p: return k
    return '-'
for name in ('packgw_wal_gate_wait_ms', 'packgw_blob_lane_wait_ms', 'packgw_blob_roll_ms', 'packgw_wal_write_ms', 'packgw_wal_flush_write_ms', 'packgw_wal_flush_write_kib', 'packgw_get_stat_ms', 'packgw_get_read_ms'):
    h = {k[1]: b[k] - a.get(k, 0) for k in b if k[0] == name and k[1] not in ('count', 'sum')}
    n = b[(name, 'count')] - a.get((name, 'count'), 0); s = b[(name, 'sum')] - a.get((name, 'sum'), 0)
    print(f'{name[6:]:24s} n={n:8.0f} mean={s/max(n,1):9.1f} p50<={q(h,.5)} p99<={q(h,.99)} max<={q({k:v for k,v in h.items() if v>0},1)}')
