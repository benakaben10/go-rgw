#!/usr/bin/env python3
"""Bang tong hop vong 8 (S3/S0 so voi RGW).  python3 -I bench/r10-summary.py [RAW]
Doc bench/results/r10-{p2,p3,p4,p4x,g1}[-osd|-gw|-noise].jsonl va mau tho 5 s o RAW (mac dinh /var/tmp/go-rgw-r10-raw).
Ghi bench/results/r10-summary.txt."""
import collections, json, os, re, statistics, sys
RAW = sys.argv[1] if len(sys.argv) > 1 else '/var/tmp/go-rgw-r10-raw'
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'results')
HDDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-hdd{i}')) for i in range(6)}
SSDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-nvme{i}')) for i in range(3)}
KINDS = ['p2', 'p2c', 'p2m4', 'p2m8', 'p4', 'p3', 'p1', 'g1', 'g1c']
def jl(n):
    p = os.path.join(ROOT, n)
    return [json.loads(l) for l in open(p) if l.strip()] if os.path.exists(p) else []
def fm(x, n=1): return '-' if x is None else f'{x:.{n}f}'.replace('.', ',')
def mean(v): return sum(v) / len(v) if v else None
def med(v): return statistics.median(v) if v else None

def gwmetrics(path):
    tot = collections.Counter()
    try:
        for l in open(path):
            f = l.split()
            if len(f) == 2 and f[0].startswith(('packgw_blob_', 'packgw_put_register_')): tot[f[0]] += float(f[1])
    except OSError: return None
    return tot
def gwdelta(tag):
    a, b = gwmetrics(f'{RAW}/{tag}.gw.pre'), gwmetrics(f'{RAW}/{tag}.gw.post')
    if not a or not b: return None
    d = {k: b[k] - a.get(k, 0) for k in b}
    ap, ob = d.get('packgw_blob_appends_total', 0), d.get('packgw_blob_objects_total', 0)
    if not ap or not ob: return None
    r = lambda s, c: d.get(s, 0) / d[c] * 1e3 if d.get(c) else None
    return dict(queue=r('packgw_blob_queue_wait_seconds_total', 'packgw_blob_queue_wait_count_total'), append=r('packgw_blob_append_seconds_total', 'packgw_blob_append_count_total'),
                get=r('packgw_blob_index_get_seconds_total', 'packgw_blob_index_get_count_total'), set=r('packgw_blob_index_set_seconds_total', 'packgw_blob_index_set_count_total'),
                obj_per_append=ob / ap, conflicts=d.get('packgw_blob_index_conflicts_total', 0))
def window(tag):
    try: return [float(x) for x in open(f'{RAW}/{tag}.win').read().split()[:2]]
    except (OSError, ValueError): return None
def osdperf(tag, win):
    h, s = [], []; cur = None
    try:
        for l in open(f'{RAW}/{tag}.samples'):
            if l.startswith('T '): cur = float(l.split()[1])
            elif l.startswith('P ') and cur and win[0] + 2 <= cur <= win[1] + 2:
                try: d = json.loads(l[2:])
                except ValueError: continue
                for o in d['osdstats']['osd_perf_infos']: (h if o['id'] < 6 else s).append(o['perf_stats']['commit_latency_ms'])
    except OSError: pass
    return mean(h), mean(s)
def iostat(tag, win):
    res = {'hdd': collections.defaultdict(list), 'ssd': collections.defaultdict(list)}; blocks, cur = [], None
    try:
        for l in open(f'{RAW}/{tag}.iostat'):
            if l.startswith('T '): cur = (float(l.split()[1]), []); blocks.append(cur)
            elif cur is not None and l.strip(): cur[1].append(l.split())
    except OSError: return {}
    for t, rows in blocks:
        if not (win[0] + 4 <= t <= win[1] + 3): continue
        hdr = None; acc = {'hdd': [], 'ssd': []}
        for c in rows:
            if c[0] == 'Device': hdr = c; continue
            if hdr is None or len(c) != len(hdr): continue
            d = dict(zip(hdr, c)); k = 'hdd' if c[0] in HDDDEV else 'ssd' if c[0] in SSDDEV else None
            if k: acc[k].append(d)
        for k, rs in acc.items():
            if rs:
                res[k]['util'].append(mean([float(r['%util']) for r in rs]))
                res[k]['wmb'].append(sum(float(r['wkB/s']) for r in rs) / 1024)
    out = {k: mean(v['util']) for k, v in res.items() if v['util']}
    for k, v in res.items():
        if v['wmb']: out[k + '_wmb'] = mean(v['wmb'])
    return out
def iocost(win):
    rows = []
    try:
        for l in open(f'{RAW}/costusage.log'):
            x = l.split()
            if len(x) == 7: rows.append([float(v) for v in x])
    except OSError: return None
    rows = [r for r in rows if win[0] - 5 <= r[0] <= win[1] + 5]
    if len(rows) < 2: return None
    a, b = rows[0], rows[-1]; dt = (b[0] - a[0]) * 1e6
    return mean([(b[i] - a[i]) / dt * 100 for i in range(1, 7)]) if dt > 0 else None
GROUPS = [('gw', r'packgw-\d+'), ('rgw', r'rgw[123]-1'), ('haproxy', r'haproxy-1')]
def mem(s):
    m = re.match(r'([\d.]+)([KMG]i?B)', s)
    return float(m.group(1)) * {'KiB': 1 / 1024, 'MiB': 1, 'GiB': 1024, 'kB': 1 / 1024, 'MB': 1, 'GB': 1024}[m.group(2)] if m else 0
def dstats(tag, win):
    cpu = collections.defaultdict(list); rss = collections.defaultdict(list); cur = None; s = m = None
    try:
        for l in open(f'{RAW}/{tag}.dstats'):
            f = l.split()
            if not f: continue
            if f[0] == 'T':
                if s is not None and win[0] + 2 <= cur <= win[1] + 2:
                    for g in s: cpu[g].append(s[g]); rss[g].append(m[g])
                cur = float(f[1]); s = collections.defaultdict(float); m = collections.defaultdict(float)
            elif s is not None and len(f) >= 3 and f[1].endswith('%'):
                for g, pat in GROUPS:
                    if re.search(pat + '$', f[0]): s[g] += float(f[1].rstrip('%')) / 100; m[g] += mem(f[2])
    except OSError: pass
    return {g: (mean(v), max(rss[g])) for g, v in cpu.items()}


def walstat(tag, win):
    """pending byte dinh (tong 3 gateway cung thoi diem), tuoi pending lon nhat, byte pool pack.wal dinh, SSD raw dinh"""
    pend, age, wal, raw, cur, acc = 0, 0, 0, 0, None, 0
    try:
        for l in open(f'{RAW}/{tag}.wal'):
            f = l.split()
            if not f: continue
            if f[0] == 'T':
                pend = max(pend, acc); acc = 0; cur = float(f[1])
            elif cur and win[0] <= cur <= win[1] + 6:
                if f[0] == 'G' and len(f) >= 4:
                    try: a, b = float(f[2]), float(f[3])
                    except ValueError: continue
                    acc += b; age = max(age, a)
                elif f[0] == 'D' and len(f) == 3: wal = max(wal, float(f[1])); raw = max(raw, float(f[2]))
        pend = max(pend, acc)
    except OSError: return None
    return dict(pend=pend / 2**20, age=age, wal=wal / 2**20, raw=raw / 2**30)
def walctr(tag):
    a, b = {}, {}
    for path, d in ((f'{RAW}/{tag}.gw.pre', a), (f'{RAW}/{tag}.gw.post', b)):
        try:
            for l in open(path):
                f = l.split()
                if len(f) == 2 and f[0].startswith(('packgw_wal_', 'packgw_requests_total')):
                    d[f[0]] = d.get(f[0], 0) + (float(f[1]) if not f[0].startswith('packgw_wal_pending') and not f[0].startswith('packgw_wal_oldest') else 0)
        except OSError: return None
    k = lambda n: b.get(n, 0) - a.get(n, 0)
    return dict(walw=k('packgw_wal_write_count_total'), walsec=k('packgw_wal_write_seconds_total'), reads=k('packgw_wal_reads_total'), bp=k('packgw_wal_backpressure_total'), flb=k('packgw_wal_flush_bytes_total'),
                flsec=k('packgw_wal_flush_seconds_total'), flc=k('packgw_wal_flush_count_total'), fe=k('packgw_wal_flush_errors_total'))
def fw(tag):
    try: x = open(f'{RAW}/{tag}.fw').read().split(); return int(x[0]), int(x[1]), int(x[2])
    except (OSError, ValueError, IndexError): return None

noise = {}
for k in KINDS:
    for r in jl(f'r10-{k}-noise.jsonl'): noise[r['tag']] = r
rows = []
for k in KINDS:
    client = jl(f'r10-{k}.jsonl'); osdj = {r['tag']: r for r in jl(f'r10-{k}-osd.jsonl')}
    labels = {r['label'] for r in client}
    for r in client:
        lb = r['label']
        if re.search(r'-m\d+$', lb) or r.get('mode') not in ('put', 'get'): continue
        if lb.startswith(('lcwrite', 'ingest')): continue
        sup = (lb + '-retry') in labels
        base = lb[:-6] if lb.endswith('-retry') else lb
        p = base.split('-')
        if len(p) < 3 or p[0] != k: continue
        w = window(lb); ok = r['ok']; o = osdj.get(lb, {})
        rows.append(dict(kind=k, label=lb, cfg=p[1], ld=p[2], sup=sup, r=r, w=w, noise=noise.get(lb, {}),
                         hdd_w=(o.get('hdd_w_ios', 0) / ok if o and ok else None), gd=gwdelta(lb) if p[1] != 'RGW' else None))
for x in rows:
    w = x['w']
    if w:
        x['hc'], x['sc'] = osdperf(x['label'], w); x['io'] = iostat(x['label'], w); x['ic'] = iocost(w); x['ds'] = dstats(x['label'], w)
        x['wal'] = walstat(x['label'], w) if x['cfg'] != 'RGW' else None
    else: x['hc'] = x['sc'] = x['ic'] = x['wal'] = None; x['io'] = {}; x['ds'] = {}
    x['wc'] = walctr(x['label']) if x['cfg'] != 'RGW' else None; x['fw'] = fw(x['label'])
out = []
def P(s=''): out.append(s)

P('## Bảng từng ô (mọi lần đo; ô bị đo lại vì nhiễu ghi "bị thay")'); P()
P('| Ô | nhịp / đạt (object/s) | p50 ms | p99 ms | max ms | lỗi / 503 | object/append | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận | SSD ghi MB/s (3 OSD, trung bình) | WAL ghi trung bình ms | pending đỉnh MiB / tuổi đỉnh s | pool pack.wal đỉnh MiB | SSD raw đỉnh GiB | backpressure | GET qua WAL | flush nốt s / byte còn / object wal.* | CPU gw / RGW (nhân) | load đầu / ext nhân | noisy |')
P('| ' + ' | '.join(['---'] * 21) + ' |')
for x in rows:
    r, g, n, ds, wl, wc = x['r'], x['gd'] or {}, x['noise'], x['ds'], x['wal'] or {}, x['wc'] or {}
    cp = lambda k: fm(ds[k][0], 2) if k in ds else '-'
    wms = wc.get('walsec') / wc['walw'] * 1e3 if wc.get('walw') else None
    f = x['fw']
    P(f"| {x['label']}{' (bị thay)' if x['sup'] else ''} | {fm(r.get('rate'), 1)} / {fm(r['ops_per_s'], 1)} | {fm(r['p50_ms'], 0)} | {fm(r['p99_ms'], 0)} | {fm(r['max_ms'], 0)} | {r['errors']} / {r['errors_503']} | "
      f"{fm(g.get('obj_per_append'), 2)} | {fm(x['hdd_w'], 2)} | {fm(x['io'].get('hdd'), 0)} / {fm(x['ic'], 0)} | {fm(x['io'].get('ssd'), 1)} | {fm(x['io'].get('ssd_wmb'), 1)} | {fm(wms, 2)} | "
      f"{fm(wl.get('pend'), 1)} / {fm(wl.get('age'), 1)} | {fm(wl.get('wal'), 0)} | {fm(wl.get('raw'), 2)} | {fm(wc.get('bp'), 0)} | {fm(wc.get('reads'), 0)} | {'-' if not f else f'{f[0]} / {f[1]} / {f[2]}'} | "
      f"{cp('gw')} / {cp('rgw')} | {fm(n.get('load_start'), 1)} / {fm(n.get('ext_cores'), 1)} | {n.get('noisy', '?')} |")

P(); P('## P2: công suất tối đa (vòng kín 256 kết nối, 60 s)'); P()
P('| Tải | Hệ | số lần | object/s trung vị (min–max) | p50 ms | p99 ms (min–max) | lỗi / 503 | HDD ghi IO/object | HDD %bận | SSD %bận | SSD ghi MB/s | số ô noisy |'); P('| ' + ' | '.join(['---'] * 12) + ' |')
for ld in ('W2', 'W5', 'W30', 'WMIX'):
    for kk, cfg in (('p2', 'RGW'), ('p2', 'SC'), ('p2c', 'RGW'), ('p2c', 'SC'), ('p2m4', 'SC'), ('p2m8', 'SC')):
        xs = [x for x in rows if x['kind'] == kk and x['ld'] == ld and x['cfg'] == cfg and not x['sup']]
        if not xs: continue
        ops = [x['r']['ops_per_s'] for x in xs]; p99 = [x['r']['p99_ms'] for x in xs]
        mm = lambda key: med([x['io'][key] for x in xs if key in x['io']])
        P(f"| {ld} | {cfg} ({kk}) | {len(xs)} | {fm(med(ops), 1)} ({fm(min(ops), 1)}–{fm(max(ops), 1)}) | {fm(med([x['r']['p50_ms'] for x in xs]), 0)} | {fm(med(p99), 0)} ({fm(min(p99), 0)}–{fm(max(p99), 0)}) | "
          f"{sum(x['r']['errors'] for x in xs)} / {sum(x['r']['errors_503'] for x in xs)} | {fm(med([x['hdd_w'] for x in xs if x['hdd_w']]), 2)} | {fm(mm('hdd'), 0)} | {fm(mm('ssd'), 1)} | {fm(mm('ssd_wmb'), 1)} | {sum(1 for x in xs if x['noise'].get('noisy'))} |")

for kind, title in (('p4', 'P4: nhịp 80% công suất tối đa của RGW (5 phút)'), ('p3', 'P3: nhịp 50% công suất tối đa của RGW (5 phút)'), ('p4x', 'Nhịp 80% công suất tối đa của G3 cũ (5 phút)')):
    P(); P(f'## {title}'); P()
    P('| Ô | nhịp / đạt | đạt/nhịp | p50 ms | p99 ms | p99 theo phút (min–max) | lỗi / 503 | noisy |'); P('| ' + ' | '.join(['---'] * 8) + ' |')
    for x in rows:
        if x['kind'] != kind or x['sup']: continue
        r = x['r']; ms = sorted([m for m in jl(f'r10-{kind}.jsonl') if re.fullmatch(re.escape(x['label']) + r'-m\d+', m['label']) and m['ok'] > 0], key=lambda m: m['minute'])
        rg = f"{fm(min(m['p99_ms'] for m in ms), 0)}–{fm(max(m['p99_ms'] for m in ms), 0)}" if ms else '-'
        P(f"| {x['label']} | {fm(r.get('rate'), 1)} / {fm(r['ops_per_s'], 1)} | {fm(100 * r['ops_per_s'] / r['rate'], 1) + '%' if r.get('rate') else '-'} | {fm(r['p50_ms'], 0)} | {fm(r['p99_ms'], 0)} | {rg} | {r['errors']} / {r['errors_503']} | {x['noise'].get('noisy', '?')} |")

P(); P('## G1: GET nguội W2 sau khi flush (32 kết nối, 60 s)'); P()
for x in rows:
    if x['kind'] == 'g1': P(f"- {x['label']}: {fm(x['r']['ops_per_s'], 1)} object/s, p50 {fm(x['r']['p50_ms'], 0)} ms, p99 {fm(x['r']['p99_ms'], 0)} ms, lỗi {x['r']['errors']}, GET qua WAL {fm((x['wc'] or {}).get('reads'), 0)}, noisy {x['noise'].get('noisy', '?')}")
open(os.path.join(ROOT, 'r10-summary.txt'), 'w').write('\n'.join(out) + '\n')
print('\n'.join(out))
