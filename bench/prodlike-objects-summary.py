"""Bang tong hop (markdown) cho bench/run-prodlike-objects.sh (object 200-267 KB / 5 s / 30 s tren replica 3).
python3 bench/prodlike-objects-summary.py [tien-to] > bench/results/prodlike-objects-summary.txt"""
import json, os, re, statistics as S, sys
P = sys.argv[1] if len(sys.argv) > 1 else 'bench/results/prodlike-objects'
def jl(p): return [json.loads(l) for l in open(p)] if os.path.exists(p) else []
cli = {r['label']: r for r in jl(P + '.jsonl')}
osd = {r['tag']: r for r in jl(P + '-osd.jsonl')}
gw = {r['tag']: r for r in jl(P + '-gw.jsonl')}
def f1(x): return '' if x is None else f'{x:,.1f}'.replace(',', ' ')
def f0(x): return '' if x is None else f'{x:,.0f}'.replace(',', ' ')
def f2(x): return '' if x is None else f'{x:.2f}'
CFG = {'b1': 'packgw, batch 1 MiB, blob 16 MiB', 'b4': 'packgw, batch 4 MiB, blob 16 MiB', 'B64': 'packgw, batch 1 MiB, blob 64 MiB', None: 'RGW rep3'}
def appends(g):
    return sum(v for k, v in (g or {}).get('rados_ops', {}).items() if k.startswith('append')) or None
def putrow(name, l):
    c = cli[l]; o = osd.get(l) or {}; g = gw.get(l) or {}; n = c['ok'] or 1; ap = appends(g)
    return (f"| {name} | {l} | {f1(c['ops_per_s'])} | {f1(c['mb_per_s'])} | {f0(c['p50_ms'])} | {f0(c['p99_ms'])} | {f0(c['max_ms'])} | {c['errors']} | {c.get('errors_503', 0)} | "
            f"{f2(o['hdd_w_ios'] / n) if o else ''} | {f0(o['hdd_w_bytes'] / n / 1024) if o else ''} | {f1(o.get('iocost_busy_avg'))} | {f1(o.get('osdperf_commit_ms_avg'))} | "
            f"{f1(n / ap) if ap else ''} | {f0(g.get('rss_max_one_mib'))} |")
PH = ('| Cau hinh | Lan chay | object/s | MB/s | p50 ms | p99 ms | max ms | loi | 503 | IO ghi HDD/object | KiB ghi HDD/object | iocost busy % | commit (osd perf) ms | object/append | RSS max 1 instance MiB |\n' + '|' + ' --- |' * 15)
for obj in ('2s', '5s', '30s'):
    for c in (64, 256):
        rows = []
        for cfg in ('b1', None, 'b4', 'B64'):
            pre = f'put-gw-{object}-c{c}-{cfg}-r' if cfg else f'put-rgw-{object}-c{c}-r'
            runs = sorted(l for l in cli if l.startswith(pre))
            rows += [putrow(CFG[cfg], l) for l in runs]
            if len(runs) > 1:
                cs = [cli[l] for l in runs]; os_ = [(osd[l], cli[l]) for l in runs if l in osd]
                rows.append(f"| **{CFG[cfg]} TB** | {len(runs)} lan | **{f1(S.mean(x['ops_per_s'] for x in cs))}** | **{f1(S.mean(x['mb_per_s'] for x in cs))}** | {f0(S.mean(x['p50_ms'] for x in cs))} | **{f0(S.mean(x['p99_ms'] for x in cs))}** | {f0(max(x['max_ms'] for x in cs))} | {sum(x['errors'] for x in cs)} | {sum(x.get('errors_503', 0) for x in cs)} | "
                            f"**{f2(S.mean(o['hdd_w_ios'] / (x['ok'] or 1) for o, x in os_)) if os_ else ''}** | {f0(S.mean(o['hdd_w_bytes'] / (x['ok'] or 1) / 1024 for o, x in os_)) if os_ else ''} | | | | |")
        if rows: print(f'\n## PUT obj {object}, c={c}, 60 s, 3 gateway\n\n{PH}\n' + '\n'.join(rows))
print('\n## 1 gateway (bo dem PUT theo lop kich thuoc: RSS va 503)\n\n' + PH)
for l in sorted(l for l in cli if l.startswith('one-')): print(putrow('packgw x1', l))
print('\n## GET nguoi (drop cache, moi key mot lan, c=32, 3 gateway)\n')
print('| Obj | Target | Lan | object/s | MB/s | p50 ms | p90 ms | p99 ms | max ms | loi | IO doc HDD/GET | KiB doc HDD/GET |\n' + '|' + ' --- |' * 12)
for obj in ('2s', '5s', '30s'):
    for t, name in (('gw', 'packgw blob 16 MiB'), ('gwB64', 'packgw blob 64 MiB'), ('rgw', 'RGW rep3')):
        runs = sorted(l for l in cli if re.fullmatch(f'cold-{t}-{object}-\\d', l))
        for l in runs:
            c = cli[l]; o = osd.get(l); n = c['ok'] or 1
            print(f"| {object} | {name} | {l[-1]} | {f1(c['ops_per_s'])} | {f1(c['mb_per_s'])} | {f0(c['p50_ms'])} | {f0(c['p90_ms'])} | {f0(c['p99_ms'])} | {f0(c['max_ms'])} | {c['errors']} | {f2(o['hdd_r_ios'] / n) if o else ''} | {f0(o['hdd_r_bytes'] / n / 1024) if o else ''} |")
        if len(runs) > 1:
            cs = [cli[l] for l in runs]; os_ = [(osd[l], cli[l]) for l in runs if l in osd]
            print(f"| {object} | **{name} TB** | {len(runs)} lan | **{f1(S.mean(x['ops_per_s'] for x in cs))}** | {f1(S.mean(x['mb_per_s'] for x in cs))} | {f0(S.mean(x['p50_ms'] for x in cs))} | {f0(S.mean(x['p90_ms'] for x in cs))} | **{f0(S.mean(x['p99_ms'] for x in cs))}** | {f0(max(x['max_ms'] for x in cs))} | {sum(x['errors'] for x in cs)} | {f2(S.mean(o['hdd_r_ios'] / (x['ok'] or 1) for o, x in os_)) if os_ else ''} | {f0(S.mean(o['hdd_r_bytes'] / (x['ok'] or 1) / 1024 for o, x in os_)) if os_ else ''} |")
print('\n## Tai co dinh 10 phut (10 x 60 s), theo phut\n')
SUS = sorted({re.sub(r'-m\d+$', '', l) for l in cli if re.fullmatch(r'sus-.*-m\d+', l)})
for tag in SUS:
            t, obj, pct = tag.split('-')[1:4]; pct = re.match(r'\d+', pct).group(); ms = [cli.get(f'{tag}-m{i}') for i in range(1, 11)]; ms = [m for m in ms if m]
            if not ms: continue
            o = osd.get(tag) or {}; g = gw.get(tag) or {}; pm = o.get('per_min', []); cb = o.get('iocost_busy_per_min', [])
            print(f"\n{'packgw rep3' if t == 'gw' else 'RGW rep3'}, obj {object}, {pct}% [{tag}] (dat {ms[0].get('rate')} object/s, c toi da {ms[0]['concurrency']}):\n")
            print('| Phut | object/s | MB/s | p50 ms | p99 ms | max ms | loi | 503 | %util HDD | iocost busy % | HDD ghi MB/s |\n' + '|' + ' --- |' * 11)
            for i, m in enumerate(ms):
                u = pm[i] if i < len(pm) else {}
                print(f"| {i+1} | {f1(m['ops_per_s'])} | {f1(m['mb_per_s'])} | {f0(m['p50_ms'])} | {f0(m['p99_ms'])} | {f0(m['max_ms'])} | {m['errors']} | {m.get('errors_503', 0)} | {f1(u.get('util'))} | {f1(cb[i]) if i < len(cb) else ''} | {f1(u.get('w_mbs'))} |")
            n = sum(m['ok'] for m in ms) or 1; ap = appends(g)
            print(f"\nCa lan: {len(ms)} phut, {sum(m['ok'] for m in ms)} object, loi {sum(m['errors'] for m in ms)}, 503 phia gateway {g.get('put_503', '')}; IO ghi HDD/object {f2(o['hdd_w_ios'] / n) if o else ''}; "
                  f"commit (osd perf) avg {f1(o.get('osdperf_commit_ms_avg'))} ms, p95 {o.get('osdperf_commit_ms_p95')} ms, max {o.get('osdperf_commit_ms_max')} ms; object/append {f1(n / ap) if ap else ''}; RSS max 1 instance {f0(g.get('rss_max_one_mib'))} MiB")
print('\n## Quet blob.lanes x batch_bytes sau khi co pickLane (60 s, moi o 1 lan)\n')
LH = ('| Obj | Gateway | c | lanes | batch MiB | object/s | MB/s | p50 ms | p99 ms | max ms | loi | 503 | IO ghi HDD/object | commit (osd perf) ms | object/append | RSS max 1 instance MiB |\n' + '|' + ' --- |' * 16)
def lrow(obj, g, c, l, bm, lab):
    x = cli.get(lab)
    if not x: return None
    o = osd.get(lab) or {}; gg = gw.get(lab) or {}; n = x['ok'] or 1; ap = appends(gg)
    return (f"| {object} | {g} | {c} | {l} | {bm} | {f1(x['ops_per_s'])} | {f1(x['mb_per_s'])} | {f0(x['p50_ms'])} | {f0(x['p99_ms'])} | {f0(x['max_ms'])} | {x['errors']} | {x.get('errors_503', 0)} | "
            f"{f2(o['hdd_w_ios'] / n) if o else ''} | {f1(o.get('osdperf_commit_ms_avg'))} | {f1(n / ap) if ap and g != 'RGW' else ''} | {f0(gg.get('rss_max_one_mib')) if g != 'RGW' else ''} |")
for obj in ('2s', '5s', '30s'):
    rows = []
    for g in (1, 3):
        for c in (64, 256):
            rows.append(lrow(obj, 'RGW', c, '', '', f'lane-rgw-{object}-c{c}-g{g}'))
            for l in (4, 8, 16):
                for bm in (1, 4): rows.append(lrow(obj, f'{g} packgw', c, l, bm, f'lane-{g}gw-{object}-c{c}-l{l}-b{bm}'))
    rows = [r for r in rows if r]
    if rows: print(LH + '\n' + '\n'.join(rows) + '\n')
print('\n## PUT object 200-267 KB (c=64, 20 s) khi job het han dang xoa blob\n\n' + PH)
for l in sorted(l for l in cli if l.startswith('exp-put-')): print(putrow('packgw', l))
