#!/usr/bin/env python3
"""Bang tong hop vong 5 (chi phan het han L1/L2).  python3 -I bench/r6-lcsummary.py [RAW]
Doc bench/results/r6-{p2,p1,p4,p4x,g1,lc}[-osd|-gw|-noise].jsonl va mau tho 5 s o RAW (mac dinh /var/tmp/go-rgw-r6-raw).
Ghi bench/results/r6-lc-summary.txt."""
import collections, json, os, re, statistics, sys
RAW = sys.argv[1] if len(sys.argv) > 1 else '/var/tmp/go-rgw-r6-raw'
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'results')
HDDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-hdd{i}')) for i in range(6)}
SSDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-nvme{i}')) for i in range(3)}
KINDS = ['p2', 'p1', 'p4', 'p4x', 'g1', 'lc']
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
            if rs: res[k]['util'].append(mean([float(r['%util']) for r in rs]))
    return {k: mean(v['util']) for k, v in res.items() if v['util']}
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

noise = {}
for k in KINDS:
    for r in jl(f'r6-{k}-noise.jsonl'): noise[r['tag']] = r
rows = []
for k in KINDS:
    client = jl(f'r6-{k}.jsonl'); osdj = {r['tag']: r for r in jl(f'r6-{k}-osd.jsonl')}
    labels = {r['label'] for r in client}
    for r in client:
        lb = r['label']
        if re.search(r'-m\d+$', lb) or r.get('mode') != 'put' and r.get('mode') != 'get': continue
        if lb.startswith(('lcwrite', 'ingest')): continue
        sup = (lb + '-retry') in labels
        base = lb[:-6] if lb.endswith('-retry') else lb
        p = base.split('-')
        if len(p) < 3 or p[0] != k and not (k == 'lc'): continue
        w = window(lb); ok = r['ok']; o = osdj.get(lb, {})
        rows.append(dict(kind=k, label=lb, base=base, cfg=p[1], ld=p[2], sup=sup, r=r, w=w, noise=noise.get(lb, {}),
                         hdd_w=(o.get('hdd_w_ios', 0) / ok if o and ok else None), gd=gwdelta(lb) if p[1] != 'RGW' else None))
for x in rows:
    w = x['w']
    if w:
        x['hc'], x['sc'] = osdperf(x['label'], w); x['io'] = iostat(x['label'], w); x['ic'] = iocost(w); x['ds'] = dstats(x['label'], w)
    else: x['hc'] = x['sc'] = x['ic'] = None; x['io'] = {}; x['ds'] = {}
out = []
def P(s=''): out.append(s)
cfgname = lambda c: {'RGW': 'RGW', 'G3': 'G3', 'G0': 'G0'}.get(c, c)

P('## Bảng từng ô (mọi lần đo; ô bị đo lại vì nhiễu ghi "bị thay")'); P()
P('| Ô | nhịp / đạt (object/s) | p50 ms | p99 ms | max ms | lỗi / 503 | object/append | chờ / append ms | index get / set ms | HDD ghi IO/object | osd perf commit HDD / SSD ms | HDD %bận iostat / iocost | SSD %bận iostat | CPU gw / RGW / HAProxy (nhân) | RAM gw / RGW MiB | load đầu / cuối / ext nhân | noisy |')
P('| ' + ' | '.join(['---'] * 17) + ' |')
for x in rows:
    if x['kind'] == 'lc': continue
    r, g, n, ds = x['r'], x['gd'] or {}, x['noise'], x['ds']
    cp = lambda k: fm(ds[k][0], 2) if k in ds else '-'
    rm = lambda k: fm(ds[k][1], 0) if k in ds else '-'
    P(f"| {x['label']}{' (bị thay)' if x['sup'] else ''} | {fm(r.get('rate'), 1)} / {fm(r['ops_per_s'], 1)} | {fm(r['p50_ms'], 0)} | {fm(r['p99_ms'], 0)} | {fm(r['max_ms'], 0)} | {r['errors']} / {r['errors_503']} | "
      f"{fm(g.get('obj_per_append'), 2)} | {fm(g.get('queue'), 1)} / {fm(g.get('append'), 1)} | {fm(g.get('get'), 1)} / {fm(g.get('set'), 1)} | {fm(x['hdd_w'], 2)} | {fm(x['hc'], 0)} / {fm(x['sc'], 0)} | "
      f"{fm(x['io'].get('hdd'), 0)} / {fm(x['ic'], 0)} | {fm(x['io'].get('ssd'), 1)} | {cp('gw')} / {cp('rgw')} / {cp('haproxy')} | {rm('gw')} / {rm('rgw')} | "
      f"{fm(n.get('load_start'), 1)} / {fm(n.get('load_end'), 1)} / {fm(n.get('ext_cores'), 1)} | {n.get('noisy', '?')} |")

def agg(kind, title):
    P(); P(f'## {title}'); P()
    P('| Tải | Hệ | số lần | object/s trung vị (min–max) | p50 trung vị ms | p99 trung vị ms (min–max) | lỗi / 503 | object/append | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận | số ô noisy |')
    P('| ' + ' | '.join(['---'] * 12) + ' |')
    for ld in ('W2', 'W5', 'W30', 'WMIX'):
        for cfg in ('RGW', 'G3', 'G0'):
            xs = [x for x in rows if x['kind'] == kind and x['ld'] == ld and x['cfg'] == cfg and not x['sup']]
            if not xs: continue
            ops = [x['r']['ops_per_s'] for x in xs]; p99 = [x['r']['p99_ms'] for x in xs]
            P(f"| {ld} | {cfg} | {len(xs)} | {fm(med(ops), 1)} ({fm(min(ops), 1)}–{fm(max(ops), 1)}) | {fm(med([x['r']['p50_ms'] for x in xs]), 0)} | {fm(med(p99), 0)} ({fm(min(p99), 0)}–{fm(max(p99), 0)}) | "
              f"{sum(x['r']['errors'] for x in xs)} / {sum(x['r']['errors_503'] for x in xs)} | {fm(med([(x['gd'] or {}).get('obj_per_append') for x in xs if x['gd']]), 2)} | {fm(med([x['hdd_w'] for x in xs if x['hdd_w']]), 2)} | "
              f"{fm(med([x['io'].get('hdd') for x in xs if x['io'].get('hdd') is not None]), 0)} / {fm(med([x['ic'] for x in xs if x['ic'] is not None]), 0)} | {fm(med([x['io'].get('ssd') for x in xs if x['io'].get('ssd') is not None]), 1)} | {sum(1 for x in xs if x['noise'].get('noisy'))} |")
agg('p2', 'P2: công suất tối đa (vòng kín 256 kết nối, 60 s)')
agg('p1', 'P1: 64 kết nối, 60 s')

# P4: theo phut
def minutes(label):
    ms = []
    for k in ('p4', 'p4x'):
        for r in jl(f'r6-{k}.jsonl'):
            if re.fullmatch(re.escape(label) + r'-m\d+', r['label']) and r['ok'] > 0: ms.append(r)
    return sorted(ms, key=lambda r: r['minute'])
for kind, title in (('p4', 'P4: nhịp cố định 80% công suất tối đa của RGW (5 phút mỗi ô, xem 15.1 về đĩa)'), ('p4x', 'Nhịp cố định 80% công suất tối đa của G3 (5 phút)')):
    P(); P(f'## {title}'); P()
    P('| Ô | nhịp / đạt (object/s) | đạt/nhịp | p50 ms | p99 ms | p50 theo phút (min–max) | p99 theo phút (min–max) | lỗi / 503 | object/append | chờ / append ms | index get / set ms | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận | osd perf HDD / SSD ms | CPU gw / RGW / HAProxy | noisy |')
    P('| ' + ' | '.join(['---'] * 17) + ' |')
    for x in rows:
        if x['kind'] != kind or x['sup']: continue
        r, g, ds = x['r'], x['gd'] or {}, x['ds']; ms = minutes(x['label'])
        rg = lambda key: f"{fm(min(m[key] for m in ms), 0)}–{fm(max(m[key] for m in ms), 0)}" if ms else '-'
        keep = r['ops_per_s'] >= 0.97 * r['rate'] if r.get('rate') else None
        cp = lambda k: fm(ds[k][0], 2) if k in ds else '-'
        P(f"| {x['label']} | {fm(r.get('rate'), 1)} / {fm(r['ops_per_s'], 1)} | {fm(100 * r['ops_per_s'] / r['rate'], 1) + '%' if r.get('rate') else '-'} | {fm(r['p50_ms'], 0)} | {fm(r['p99_ms'], 0)} | {rg('p50_ms')} | {rg('p99_ms')} | {r['errors']} / {r['errors_503']} | "
          f"{fm(g.get('obj_per_append'), 2)} | {fm(g.get('queue'), 1)} / {fm(g.get('append'), 1)} | {fm(g.get('get'), 1)} / {fm(g.get('set'), 1)} | {fm(x['hdd_w'], 2)} | {fm(x['io'].get('hdd'), 0)} / {fm(x['ic'], 0)} | {fm(x['io'].get('ssd'), 1)} | {fm(x['hc'], 0)} / {fm(x['sc'], 0)} | {cp('gw')} / {cp('rgw')} / {cp('haproxy')} | {x['noise'].get('noisy', '?')} |")

# G1
P(); P('## G1: GET nguội (32 kết nối, 60 s, 2 lần)'); P()
P('| Tải | Hệ | số lần | object/s (từng lần) | p50 ms | p99 ms (từng lần) | lỗi | noisy |'); P('| ' + ' | '.join(['---'] * 8) + ' |')
for ld in ('W2', 'W5', 'W30'):
    for cfg in ('RGW', 'G3'):
        xs = [x for x in rows if x['kind'] == 'g1' and x['ld'] == ld and x['cfg'] == cfg and not x['sup']]
        if xs: P(f"| {ld} | {cfg} | {len(xs)} | {' / '.join(fm(x['r']['ops_per_s'], 1) for x in xs)} | {' / '.join(fm(x['r']['p50_ms'], 0) for x in xs)} | {' / '.join(fm(x['r']['p99_ms'], 0) for x in xs)} | {sum(x['r']['errors'] for x in xs)} | {sum(1 for x in xs if x['noise'].get('noisy'))} |")

# LC
P(); P('## Hết hạn (L1: cụm rảnh; L2: cùng PUT nhịp 80%)'); P()
def rd(path):
    try: return open(path).read().split()
    except OSError: return []
P('| Ô | dữ liệu (object, byte) | thời gian job/LC (s) | thu hồi: pool ceph df / HDD raw (s) | GC rỗng sau (s) | HDD %bận iostat / iocost (cửa sổ xoá) | SSD %bận | ghi chú |'); P('| ' + ' | '.join(['---'] * 8) + ' |')
lcosd = {r['tag']: r for r in jl('r6-lc-osd.jsonl')}
lcnoise = noise
tags = sorted({os.path.basename(f).split('.')[0] for f in os.listdir(RAW) if re.match(r'L[12]-', f) and f.endswith('.tdel')}) if os.path.isdir(RAW) else []
for t in tags:
    td = [float(x) for x in rd(f'{RAW}/{t}.tdel')]; base = rd(f'{RAW}/{t}.base'); ret = rd(f'{RAW}/{t}.ret'); w = window(t)
    dl = ' '.join(rd(f'{RAW}/{t}.del'))
    jobs = None
    m = re.search(r'JOB_START ([\d.]+) JOB_END ([\d.]+)', dl)
    m2 = re.search(r'job het han: (\S+),', dl)
    if m: jobs = float(m.group(2)) - float(m.group(1))
    m3 = re.search(r'LC_END ([\d.]+) runs=(\d+) remaining=(\d+)', dl)
    if m3: jobs = float(m3.group(1)) - td[0]
    gc = (re.search(r'GC_EMPTY ([\d.]+) pending=(-?\d+)', dl))
    gcs = float(gc.group(1)) - td[0] if gc else None
    nbytes = None
    try: nbytes = int(base[1]) - int(base[0])
    except (ValueError, IndexError): pass
    io = iostat(t, w) if w else {}
    ic = iocost([td[0], td[1] if len(td) > 1 else w[1]]) if w and td else None
    nt = lcnoise.get(t, {})
    P(f"| {t} | {base[4] if len(base) > 4 else '-'} obj, {fm(nbytes / 2**30 / 3 if nbytes else None, 2)} GiB logic (pool used tăng / 3) | {fm(jobs, 1)} | {' / '.join(ret) if ret else '-'} | {fm(gcs, 0)} | {fm(io.get('hdd'), 0)} / {fm(ic, 0)} | {fm(io.get('ssd'), 1)} | noisy={nt.get('noisy', '?')} load {fm(nt.get('load_start'), 1)}→{fm(nt.get('load_end'), 1)} ext {fm(nt.get('ext_cores'), 1)}; {('LC còn ' + m3.group(3) + ' object') if m3 and m3.group(3) != '0' else ''} |")
P(); P('### L2: PUT trước / trong / sau khi xoá (p50 và p99 theo khoảng 30 s: trung vị; p99 max)'); P()
P('| Ô | nhịp / đạt | pha | số khoảng | p50 ms | p99 ms trung vị | p99 ms max | HDD %bận iostat | SSD %bận | lỗi / 503 |'); P('| ' + ' | '.join(['---'] * 10) + ' |')
for t in tags:
    if not t.startswith('L2-'): continue
    td = [float(x) for x in rd(f'{RAW}/{t}.tdel')]; w = window(t)
    if len(td) < 3 or not w: continue
    s0, a, b, c = w[0], td[0], td[1], td[2]; end_del = max(b, c)
    iv = [r for r in jl('r6-lc.jsonl') if re.fullmatch(re.escape(t) + r'-m\d+', r['label'])]
    tot = [r for r in jl('r6-lc.jsonl') if r['label'] == t]
    ph = {'trước': [], 'trong': [], 'sau': []}
    for r in iv:
        st, en = s0 + (r['minute'] - 1) * 30, s0 + r['minute'] * 30
        ph['trước' if en <= a + 1 else 'trong' if st >= a - 1 and en <= end_del + 1 else 'sau' if st >= end_del - 1 else 'trong'].append(r)
    win = {'trước': (s0, a), 'trong': (a, end_del), 'sau': (end_del, w[1])}
    for k, rs in ph.items():
        if not rs: continue
        io = iostat(t, win[k]) if win[k][1] > win[k][0] + 6 else {}
        rt = tot[0] if tot else None
        P(f"| {t} | {fm(rt.get('rate'), 1) if rt else '-'} / {fm(rt['ops_per_s'], 1) if rt else '-'} | {k} | {len(rs)} | {fm(med([r['p50_ms'] for r in rs]), 0)} | {fm(med([r['p99_ms'] for r in rs]), 0)} | {fm(max(r['p99_ms'] for r in rs), 0)} | {fm(io.get('hdd'), 0)} | {fm(io.get('ssd'), 1)} | {sum(r['errors'] for r in rs)} / {sum(r['errors_503'] for r in rs)} |")
txt = '\n'.join(out) + '\n'
open(os.path.join(ROOT, 'r6-lc-summary.txt'), 'w').write(txt); print(txt)
