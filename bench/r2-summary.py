#!/usr/bin/env python3
"""Bang tach chang cho bench/run-r2.sh (nen SSD RAM).  python3 -I bench/r2-summary.py PREFIX [PREFIX...]
Moi PREFIX: bench/results/PREFIX.jsonl (client), PREFIX-osd.jsonl, mau tho o /var/tmp/go-rgw-PREFIX-raw
(.win, .iostat, .samples = ceph osd perf moi 5 s, .gw.pre/.gw.post = metric 3 gateway). In bang Markdown va ghi bench/results/r2-summary.txt."""
import collections, json, os, re, sys
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'results')
HDDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-hdd{i}')) for i in range(6)}
SSDDEV = {os.path.basename(os.path.realpath(f'/dev/gorgw-nvme{i}')) for i in range(3)}
def jl(n):
    p = os.path.join(ROOT, n)
    return [json.loads(l) for l in open(p) if l.strip()] if os.path.exists(p) else []
def fm(x, n=1): return '-' if x is None else f'{x:.{n}f}'.replace('.', ',')
def mean(v): return sum(v) / len(v) if v else None

def gwmetrics(path):
    tot = collections.Counter(); hist = collections.Counter()
    try:
        for l in open(path):
            f = l.split()
            if len(f) == 2 and f[0].startswith(('packgw_blob_', 'packgw_put_register_')):
                if f[0].startswith('packgw_blob_batch_objects_total'): hist[f[0]] += float(f[1])
                else: tot[f[0]] += float(f[1])
    except OSError: return None
    return tot
def gwdelta(raw, tag):
    a, b = gwmetrics(f'{raw}/{tag}.gw.pre'), gwmetrics(f'{raw}/{tag}.gw.post')
    if not a or not b: return None
    d = {k: b[k] - a.get(k, 0) for k in b}
    ap, ob = d.get('packgw_blob_appends_total', 0), d.get('packgw_blob_objects_total', 0)
    if not ap or not ob: return None
    q, qc = d['packgw_blob_queue_wait_seconds_total'], d['packgw_blob_queue_wait_count_total']
    a_, ac = d['packgw_blob_append_seconds_total'], d['packgw_blob_append_count_total']
    i_, ic = d['packgw_blob_index_seconds_total'], d['packgw_blob_index_count_total']
    g_, gc = d.get('packgw_blob_index_get_seconds_total', 0), d.get('packgw_blob_index_get_count_total', 0)
    s_, sc = d.get('packgw_blob_index_set_seconds_total', 0), d.get('packgw_blob_index_set_count_total', 0)
    rg, rc = d.get('packgw_put_register_seconds_total', 0), d.get('packgw_put_register_count_total', 0)
    return dict(get_ms=g_ / gc * 1e3 if gc else None, set_ms=s_ / sc * 1e3 if sc else None, reg_ms=rg / rc * 1e3 if rc else None,
                conflicts=d.get('packgw_blob_index_conflicts_total', 0), obj_per_append=ob / ap, queue_ms=q / qc * 1e3 if qc else None, append_ms=a_ / ac * 1e3 if ac else None,
                append_per_obj_ms=a_ / ob * 1e3, index_ms=i_ / ic * 1e3 if ic else None, spills=d.get('packgw_blob_lane_spills_total', 0),
                pad_per_obj=d.get('packgw_blob_pad_bytes_total', 0) / ob, objects=ob)

def window(raw, tag):
    try: return [float(x) for x in open(f'{raw}/{tag}.win').read().split()[:2]]
    except (OSError, ValueError): return None
def osdperf(raw, tag, win):
    h, s, ha, sa = [], [], [], []
    cur = None
    try:
        for l in open(f'{raw}/{tag}.samples'):
            if l.startswith('T '): cur = float(l.split()[1])
            elif l.startswith('P ') and cur and win[0] + 2 <= cur <= win[1] + 2:
                try: d = json.loads(l[2:])
                except ValueError: continue
                for o in d['osdstats']['osd_perf_infos']:
                    (h if o['id'] < 6 else s).append(o['perf_stats']['commit_latency_ms'])
                    (ha if o['id'] < 6 else sa).append(o['perf_stats']['apply_latency_ms'])
    except OSError: pass
    return mean(h), mean(ha), mean(s), mean(sa)
def iostat(raw, tag, win):
    res = {'hdd': collections.defaultdict(list), 'ssd': collections.defaultdict(list)}
    blocks, cur = [], None
    try:
        for l in open(f'{raw}/{tag}.iostat'):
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
                g = lambda n: [float(r.get(n, 0)) for r in rs]
                res[k]['util'].append(mean(g('%util'))); res[k]['w'].append(mean(g('w/s'))); res[k]['await'].append(mean(g('w_await')))
    return {k: {n: mean(v) for n, v in d.items()} for k, d in res.items()}

rows = []
for pre in sys.argv[1:]:
    client, osdj = jl(pre + '.jsonl'), {r['tag']: r for r in jl(pre + '-osd.jsonl')}
    raw = f'/var/tmp/go-rgw-{pre}-raw'
    for r in client:
        if re.search(r'-m\d+$', r['label']): continue
        if not re.match(r'(sus|cal)-(gw|rgw)-', r['label']): continue
        lb = r['label']; w = window(raw, lb)
        o = osdj.get(lb, {}); ok = r['ok']
        gd = gwdelta(raw, lb) if '-gw-' in lb else None
        hc, ha, sc, sa = osdperf(raw, lb, w) if w else (None,) * 4
        io = iostat(raw, lb, w) if w else {}
        rows.append(dict(pre=pre, label=lb, r=r, hdd_w=(o.get('hdd_w_ios', 0) / ok if o and ok else None), gd=gd, perf=(hc, ha, sc, sa), io=io))
out = []
def P(s=''): out.append(s)
P('| Lần chạy | nhịp / đạt (object/s) | p50 ms | p99 ms | max ms | lỗi / 503 | object / append | chờ hàng đợi ms | append ms (mỗi lần) | index get ms | index set ms | index sau append ms | register ms | xung đột index | tràn lane | byte đệm / object | HDD ghi IO / object |')
P('| ' + ' | '.join(['---'] * 17) + ' |')
for x in rows:
    r, g = x['r'], x['gd'] or {}
    P(f"| {x['pre']} {x['label']} | {fm(r.get('rate'), 2)} / {fm(r['ops_per_s'], 1)} | {fm(r['p50_ms'], 0)} | {fm(r['p99_ms'], 0)} | {fm(r['max_ms'], 0)} | {r['errors']} / {r['errors_503']} | "
      f"{fm(g.get('obj_per_append'), 2)} | {fm(g.get('queue_ms'), 1)} | {fm(g.get('append_ms'), 1)} | {fm(g.get('get_ms'), 1)} | {fm(g.get('set_ms'), 1)} | {fm(g.get('index_ms'), 1)} | {fm(g.get('reg_ms'), 1)} | {fm(g.get('conflicts'), 0)} | {fm(g.get('spills'), 0)} | {fm(g.get('pad_per_obj'), 0)} | {fm(x['hdd_w'], 2)} |")
P()
P('| Lần chạy | ceph osd perf commit / apply ms, HDD (osd.0-5) | commit / apply ms, SSD (osd.6-8) | SSD %util / w_await ms / w IOPS mỗi ổ (iostat) | HDD %util / w_await ms / w IOPS mỗi ổ |')
P('| --- | --- | --- | --- | --- |')
for x in rows:
    hc, ha, sc, sa = x['perf']; s, h = x['io'].get('ssd', {}), x['io'].get('hdd', {})
    P(f"| {x['pre']} {x['label']} | {fm(hc, 0)} / {fm(ha, 0)} | {fm(sc, 0)} / {fm(sa, 0)} | {fm(s.get('util'))} / {fm(s.get('await'))} / {fm(s.get('w'), 0)} | {fm(h.get('util'))} / {fm(h.get('await'))} / {fm(h.get('w'), 0)} |")
txt = '\n'.join(out) + '\n'
open(os.path.join(ROOT, 'r2-summary.txt'), 'w').write(txt); print(txt)
