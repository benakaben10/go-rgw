"""In bang tong hop (markdown) tu ket qua bench/run-prodlike-all.sh.
python3 bench/prodlike-summary.py > bench/results/prodlike-summary.txt"""
import glob, json, os, statistics as S
R = 'bench/results'
def jl(p): return [json.loads(l) for l in open(p)] if os.path.exists(p) else []
osd = {r['tag']: r for r in jl(f'{R}/prodlike-osd.jsonl')}
cli = {r['label']: r for r in jl(f'{R}/prodlike-m4.jsonl')}
rb = {}
for f in sorted(glob.glob(f'{R}/prodlike-rgwbench/*.json')):
    d = json.load(open(f)); rb[d['scenario']] = d
M = 1 << 20
def f1(x): return '' if x is None else f'{x:,.1f}'.replace(',', ' ')
def f0(x): return '' if x is None else f'{x:,.0f}'.replace(',', ' ')
NAMES = {'gw-ec4k': 'Gateway EC 4+2 stripe 4 KiB', 'rgw-ec-s11': 'RGW EC 4+2, index 11 shard', 'gw-ec': 'Gateway EC 4+2 su64', 'gw3-ec': 'Gateway x3 EC 4+2 su64', 'rgw-ec': 'RGW EC 4+2', 'gw-r3': 'Gateway rep3 (blob 16 MiB)', 'rgw-r3': 'RGW rep3'}
def osdcols(o, nobj):
    if not o or not nobj: return [''] * 8
    return [f1(o['hdd_w_bytes'] / nobj / 1024), f1(o['hdd_w_ios'] / nobj), f1(o.get('hdd_util_avg')), f1(o.get('iocost_busy_avg')), f0(o['defer_bytes'] / M),
            f0(o['wal_bytes'] / M), f1(o.get('osdperf_commit_ms_avg')), f1(o['txc_commit_ms_avg'])]
OH = '| HDD ghi KiB/object | IO ghi HDD/object | %util HDD | iocost busy % | deferred MiB | WAL MiB | commit (osd perf) ms | txc_commit ms |'
print('## PUT 100 KB, c=64, 60 s\n')
print('| Target | Lan | object/s | MB/s | p50 ms | p99 ms | max ms | loi ' + OH)
print('|' + ' --- |' * 16)
for pre, keys in (('put', ['gw-ec', 'gw-ec4k', 'rgw-ec', 'rgw-ec-s11', 'gw-r3', 'rgw-r3']), ('put3', ['gw3-ec', 'rgw-ec'])):
    for k in keys:
        runs = sorted(l for l in cli if l.startswith(f'{pre}-{k}-r'))
        for l in runs:
            c = cli[l]; o = osd.get(l)
            print(f"| {NAMES[k]}{' (3 gw)' if pre == 'put3' and k == 'rgw-ec' else ''} | {l[-2:]} | {f1(c['ops_per_s'])} | {f1(c['mb_per_s'])} | {f0(c['p50_ms'])} | {f0(c['p99_ms'])} | {f0(c['max_ms'])} | {c['errors']} | " + ' | '.join(osdcols(o, c['ok'])) + ' |')
        if runs:
            cs = [cli[l] for l in runs]
            print(f"| **{NAMES[k]}{' (3 gw)' if pre == 'put3' and k == 'rgw-ec' else ''} TB** | {len(runs)} | **{f1(S.mean(c['ops_per_s'] for c in cs))}** | {f1(S.mean(c['mb_per_s'] for c in cs))} | {f0(S.mean(c['p50_ms'] for c in cs))} | **{f0(S.mean(c['p99_ms'] for c in cs))}** | {f0(max(c['max_ms'] for c in cs))} | {sum(c['errors'] for c in cs)} |" + ' |' * 8)
print('\n## GET nguoi (drop cache, 5000 key moi key mot lan, c=32, 3 gateway), trung binh 3 lan\n')
print('| Target | object/s | p50 ms | p90 ms | p99 ms (tung lan) | max ms | loi | IO doc HDD/GET | KiB doc HDD/GET | iocost busy % |')
print('|' + ' --- |' * 10)
for k in ['gw-ec', 'gw-ec4k', 'rgw-ec', 'gw-r3', 'rgw-r3']:
    cs = [cli[f'cold-{k}-{i}'] for i in (1, 2, 3) if f'cold-{k}-{i}' in cli]
    if not cs: continue
    os_ = [osd.get(f'cold-{k}-{i}') for i in (1, 2, 3) if f'cold-{k}-{i}' in cli]
    pairs = [(o, c) for o, c in zip(os_, cs) if o]
    if not pairs: continue
    rio = S.mean(o['hdd_r_ios'] / c['ok'] for o, c in pairs); rkb = S.mean(o['hdd_r_bytes'] / c['ok'] / 1024 for o, c in pairs)
    print(f"| {NAMES[k]} | {f1(S.mean(c['ops_per_s'] for c in cs))} | {f0(S.mean(c['p50_ms'] for c in cs))} | {f0(S.mean(c['p90_ms'] for c in cs))} | **{f0(S.mean(c['p99_ms'] for c in cs))}** ({', '.join(f0(c['p99_ms']) for c in cs)}) | {f0(max(c['max_ms'] for c in cs))} | {sum(c['errors'] for c in cs)} | {rio:.2f} | {rkb:.0f} | {f1(S.mean(o['iocost_busy_avg'] for o, c in pairs if 'iocost_busy_avg' in o)) if any('iocost_busy_avg' in o for o, c in pairs) else ''} |")
def rbphase(name, ph=None):
    d = rb.get(name)
    if not d: return None
    ps = [p for p in d['phases'] if p['phase'] != 'preload' and (ph is None or p['phase'] == ph)]
    return ps
print('\n## Tron 90% PUT / 10% GET (rgwbench, c=64, 120 s, 100 KB)\n')
print('| Target | Lan | PUT op/s | PUT p50 | PUT p99 | PUT max | GET op/s | GET p50 | GET p99 | loi | %util HDD | iocost busy % | commit (osd perf) ms |')
print('|' + ' --- |' * 13)
for k in ['gw-ec', 'rgw-r3', 'rgw-ec']:
    for r in (1, 2, 3):
        ps = rbphase(f'prodlike-mix-{k}-r{r}')
        if not ps: continue
        p = ps[0]; pu, g = p['ops'].get('put', {}), p['ops'].get('get', {}); o = osd.get(f'mix-{k}-r{r}') or {}
        print(f"| {NAMES[k]} | r{r} | {f1(pu.get('ops_per_s'))} | {f0(pu.get('p50_ms'))} | {f0(pu.get('p99_ms'))} | {f0(pu.get('max_ms'))} | {f1(g.get('ops_per_s'))} | {f0(g.get('p50_ms'))} | {f0(g.get('p99_ms'))} | {pu.get('errors', 0) + g.get('errors', 0)} | {f1(o.get('hdd_util_avg'))} | {f1(o.get('iocost_busy_avg'))} | {f1(o.get('osdperf_commit_ms_avg'))} |")
print('\n## PUT object 2-4 MB (deu), 90 s\n')
print('| Target | c | object/s | MB/s | p50 ms | p99 ms | max ms | loi ' + OH)
print('|' + ' --- |' * 16)
for c in (16, 64):
    for k in ['gw-ec', 'gw-r3', 'rgw-r3', 'rgw-ec']:
        for r in (1, 2):
            ps = rbphase(f'big-{k}-c{c}-r{r}')
            if not ps: continue
            pu = ps[0]['ops']['put']; o = osd.get(f'big-{k}-c{c}-r{r}')
            print(f"| {NAMES[k]} | {c} | {f1(pu['ops_per_s'])} | {f1(pu['mb_per_s'])} | {f0(pu['p50_ms'])} | {f0(pu['p99_ms'])} | {f0(pu['max_ms'])} | {pu['errors']} | " + ' | '.join(osdcols(o, pu['ok'])) + ' |')
print('\n## Tai co dinh 10 phut (object 2-4 MB), theo phut\n')
for k in ['gw-ec', 'rgw-r3']:
    for pct in (50, 80):
        ps = rbphase(f'sus-{k}-{pct}')
        if not ps: continue
        o = osd.get(f'sus-{k}-{pct}') or {}; pm = o.get('per_min', [])
        print(f"\n{NAMES[k]}, {pct}% MB/s toi da (rate {ps[0].get('rate')} op/s):\n")
        print('| Phut | object/s | MB/s | p50 ms | p99 ms | max ms | loi | %util HDD | iocost busy % | HDD ghi MB/s |')
        print('|' + ' --- |' * 10)
        cb = o.get('iocost_busy_per_min', [])
        for i, p in enumerate(ps):
            pu = p['ops']['put']; u = pm[i] if i < len(pm) else {}
            print(f"| {i+1} | {f1(pu['ops_per_s'])} | {f1(pu['mb_per_s'])} | {f0(pu['p50_ms'])} | {f0(pu['p99_ms'])} | {f0(pu['max_ms'])} | {pu['errors']} | {f1(u.get('util'))} | {f1(cb[i]) if i < len(cb) else ''} | {f1(u.get('w_mbs'))} |")
        print(f"\nOSD ca lan: commit (osd perf) avg {f1(o.get('osdperf_commit_ms_avg'))} ms, p95 {o.get('osdperf_commit_ms_p95')} ms, max {o.get('osdperf_commit_ms_max')} ms; txc_commit {f1(o.get('txc_commit_ms_avg'))} ms")
print('\n## OSD trong luc het han\n')
print('| Tag | thoi gian chay s | HDD ghi MiB | IO ghi HDD | HDD doc MiB | %util HDD | iocost busy % | commit (osd perf) ms |')
print('|' + ' --- |' * 8)
for t, o in osd.items():
    if t.startswith('exp-'):
        print(f"| {t} | {f0(o.get('run_s'))} | {f0(o['hdd_w_bytes']/M)} | {f0(o['hdd_w_ios'])} | {f0(o['hdd_r_bytes']/M)} | {f1(o.get('hdd_util_avg'))} | {f1(o.get('iocost_busy_avg'))} | {f1(o.get('osdperf_commit_ms_avg'))} |")
imp = jl(f'{R}/prodlike-expiry-impact.jsonl')
if imp:
    print('\n## GET nguoi khi dang xoa\n\n| Lan | object/s | p50 ms | p99 ms | max ms | loi |\n| --- | --- | --- | --- | --- | --- |')
    for c in imp: print(f"| {c['label']} | {f1(c['ops_per_s'])} | {f0(c['p50_ms'])} | {f0(c['p99_ms'])} | {f0(c['max_ms'])} | {c['errors']} |")
