import json, sys, collections
rows = [json.loads(l) for l in open(sys.argv[1])]
step = int(sys.argv[2]) if len(sys.argv) > 2 else 5
def g(r, k): return sum(r[i].get(k, 0) for i in '012' if i in r)
t0 = rows[0]['t']; prev = rows[0]
print('t_s  pending_MiB gate_used_MiB waiters  flushMB/s  flushes/s  oldest_s(max)')
for n, r in enumerate(rows[1:], 1):
    if n % step: continue
    dt = r['t'] - prev['t']
    fb = (g(r,'packgw_wal_flush_bytes_total') - g(prev,'packgw_wal_flush_bytes_total')) / dt / 1e6
    fc = (g(r,'packgw_wal_flush_count_total') - g(prev,'packgw_wal_flush_count_total')) / dt
    old = max((r[i].get('packgw_wal_oldest_pending_seconds', 0) for i in '012' if i in r), default=0)
    print(f"{r['t']-t0:5.1f} {g(r,'packgw_wal_pending_bytes')/2**20:8.1f} {g(r,'packgw_wal_gate_used_bytes')/2**20:8.1f} {g(r,'packgw_wal_gate_waiters'):6.0f} {fb:8.1f} {fc:8.1f} {old:6.2f}")
    prev = r
# histograms delta first->last
a, b = rows[0], rows[-1]
for pre in ('packgw_wal_gate_wait_ms_bucket_total','packgw_wal_flush_write_ms_bucket_total','packgw_wal_flush_write_kib_bucket_total','packgw_blob_lane_wait_ms_bucket_total','packgw_wal_write_ms_bucket_total'):
    d = collections.Counter()
    for i in '012':
        for k, v in b.get(i, {}).items():
            if k.startswith(pre): d[k.split('"')[1]] += v - a.get(i, {}).get(k, 0)
    tot = sum(d.values()); print(pre, 'n=%d' % tot, {k: int(v) for k, v in sorted(d.items(), key=lambda kv: float('inf') if kv[0]=='+Inf' else float(kv[0]))})
