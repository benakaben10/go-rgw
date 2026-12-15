"""Delta bo dem OSD/HDD cho mot lan do cua bench/prodlike-lib.sh. In mot dong JSON.
python3 bench/prodlike-osd.py RAW TAG
HDD: 6 loop tren cung cua HDD gia lap (osd.0-5, DB/WAL nam tren HDD). /sys/block/<dev>/stat:
reads(0) rsect(2) writes(4) wsect(6) io_ticks(9)."""
import json, sys
RAW, tag = sys.argv[1], sys.argv[2]
def blk(path):
    d = {}
    for l in open(path):
        f = l.split()
        if f[0] == 't': d['t'] = float(f[1])
        else: d[f[0]] = [int(x) for x in f[1:]]
    return d
def lat(a, b):
    n = b['avgcount'] - a['avgcount']; return (b['sum'] - a['sum']) / n * 1000 if n else 0.0
pre, post = blk(f'{RAW}/{tag}.pre.blk'), blk(f'{RAW}/{tag}.post.blk')
r = dict(tag=tag)
H = [f'hdd{i}' for i in range(6)]
r['hdd_w_bytes'] = sum((post[h][6] - pre[h][6]) * 512 for h in H)
r['hdd_w_ios'] = sum(post[h][4] - pre[h][4] for h in H)
r['hdd_r_bytes'] = sum((post[h][2] - pre[h][2]) * 512 for h in H)
r['hdd_r_ios'] = sum(post[h][0] - pre[h][0] for h in H)
r['fast_w_bytes'] = sum((post[f'fast{i}'][6] - pre[f'fast{i}'][6]) * 512 for i in range(3))
s = dict(defer_ops=0, defer_bytes=0, wal_bytes=0, write_big=0, write_small=0)
commit, opw, opr = [], [], []
for i in range(6):
    a = json.load(open(f'{RAW}/{tag}.pre.osd{i}.json')); b = json.load(open(f'{RAW}/{tag}.post.osd{i}.json'))
    s['defer_ops'] += b['submitted_deferred_writes'] - a['submitted_deferred_writes']
    s['defer_bytes'] += b['submitted_deferred_write_bytes'] - a['submitted_deferred_write_bytes']
    s['wal_bytes'] += b['bluefs_bytes_written_wal'] - a['bluefs_bytes_written_wal']
    s['write_big'] += b['write_big'] - a['write_big']; s['write_small'] += b['write_small'] - a['write_small']
    commit.append(lat(a['txc_commit_lat'], b['txc_commit_lat']))
    opw.append(lat(a['op_w_latency'], b['op_w_latency'])); opr.append(lat(a['op_r_latency'], b['op_r_latency']))
r.update(s)
r['txc_commit_ms_avg'] = sum(commit) / 6; r['op_w_ms_avg'] = sum(opw) / 6; r['op_r_ms_avg'] = sum(opr) / 6
# mau 5 s trong luc chay: %util HDD va commit_latency_ms cua ceph osd perf (osd.0-5)
samples, cur = [], None
try:
    for l in open(f'{RAW}/{tag}.samples'):
        f = l.split(None, 1)
        if not f: continue
        if f[0] == 'T': cur = {'t': float(f[1])}; samples.append(cur)
        elif f[0] == 'P' and cur is not None:
            try: cur['perf'] = json.loads(f[1])
            except ValueError: pass
        elif cur is not None and f[0].startswith(('hdd', 'fast')): cur[f[0]] = [int(x) for x in f[1].split()]
except FileNotFoundError: pass
samples = [x for x in samples if all(h in x for h in H)]
perf = []
for x in samples:
    p = x.get('perf', {}); infos = p.get('osdstats', p).get('osd_perf_infos', [])
    perf += [o['perf_stats']['commit_latency_ms'] for o in infos if o['id'] < 6]
perf.sort()
r['osdperf_commit_ms_avg'] = round(sum(perf) / len(perf), 1) if perf else None
r['osdperf_commit_ms_p95'] = perf[int(.95 * (len(perf) - 1))] if perf else None
r['osdperf_commit_ms_max'] = perf[-1] if perf else None
if len(samples) >= 2:
    a, b = samples[0], samples[-1]; dt = (b['t'] - a['t']) * 1000
    u = [(b[h][9] - a[h][9]) / dt * 100 for h in H]
    r['run_s'] = round(dt / 1000, 1); r['hdd_util_avg'] = round(sum(u) / 6, 1); r['hdd_util_max'] = round(max(u), 1)
    # %util HDD (trung binh 6 o) va MB/s ghi theo tung phut
    per, j = [], 0
    for k in range(1, len(samples)):
        if samples[k]['t'] - samples[j]['t'] >= 59.5 or k == len(samples) - 1:
            dtm = (samples[k]['t'] - samples[j]['t'])
            per.append(dict(util=round(sum((samples[k][h][9] - samples[j][h][9]) for h in H) / (dtm * 1000) / 6 * 100, 1),
                            w_mbs=round(sum((samples[k][h][6] - samples[j][h][6]) * 512 for h in H) / dtm / 1e6, 1), s=round(dtm)))
            j = k
    r['per_min'] = per
# iocost busy %: phan ngan sach thiet bi (mo hinh iocost) da dung trong cua so chay, tu bench/prodlike-costsampler.sh
import os
cu = os.path.join(RAW, 'costusage.log')
if len(samples) >= 2 and os.path.exists(cu):
    t0, t1 = samples[0]['t'], samples[-1]['t']
    rows = [[float(x) for x in l.split()] for l in open(cu) if len(l.split()) == 7]
    rows = [x for x in rows if t0 - 5 <= x[0] <= t1 + 5]
    if len(rows) >= 2:
        a, b = rows[0], rows[-1]; dt = (b[0] - a[0]) * 1e6
        busy = [(b[i] - a[i]) / dt * 100 for i in range(1, 7)]
        r['iocost_busy_avg'] = round(sum(busy) / 6, 1); r['iocost_busy_max'] = round(max(busy), 1)
        per, j = [], 0
        for k in range(1, len(rows)):
            if rows[k][0] - rows[j][0] >= 59.5 or k == len(rows) - 1:
                d = (rows[k][0] - rows[j][0]) * 1e6
                per.append(round(sum(rows[k][i] - rows[j][i] for i in range(1, 7)) / d / 6 * 100, 1)); j = k
        r['iocost_busy_per_min'] = per
print(json.dumps(r))
