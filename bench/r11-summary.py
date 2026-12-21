#!/usr/bin/env python3
"""Bang tong hop vong 11.  python3 -I bench/r11-summary.py KIND [KIND...]   (KIND = p1 p2 p3 p4 ...; mac dinh p1)
Doc bench/results/r11-<KIND>.jsonl: dong tong (nhan <kind>-<cfg>-<tai>-r<n>, da bo warmup) va cac dong -interval (hau to -m<i>).
In tung o: object/s, p50/p90/p99, loi, 503, p99 tung 10 s; roi trung vi theo (tai, cfg) va ti le p99 so voi RGW cung phien."""
import json, os, re, statistics as st, sys
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'results')
CEIL = {'4M': 66.8, '16M': 122.0}   # MiB/s logic, trung binh trang thai ben cua rados bench (bench/r11-ceil.py): 4 MiB t16/t32, 16 MiB t16/t32
def mib(d): return d['mb_per_s'] * 1e6 / 2**20   # s3bench mb_per_s = 1e6 byte/s
def med(v): return st.median(v) if v else None
def f(x, n=0): return '-' if x is None else f'{x:.{n}f}'
for kind in (sys.argv[1:] or ['p1']):
    p = os.path.join(ROOT, f'r11-{kind}.jsonl')
    if not os.path.exists(p): continue
    tot, mins = {}, {}
    for l in open(p):
        d = json.loads(l); lab = d['label']
        m = re.match(rf'^({kind}(?:[a-z0-9]*))-(RGW|SC|CAND)-(W2|W5|W30|WMIX)-r(\d+)(-retry)?(?:-m(\d+))?$', lab)
        if not m: continue
        k = (m[3], m[2], int(m[4]))
        if m[6]: mins.setdefault(k, {})[int(m[6])] = d
        else: tot[k] = d
    print(f'== {kind}')
    for k in sorted(tot):
        d = tot[k]
        ms = mins.get(k, {})
        p99s = ' '.join(f'{ms[i]["p99_ms"]:.0f}' for i in sorted(ms))
        print(f'{k[0]:5} {k[1]:5} r{k[2]} {d["seconds"]:.0f}s ops={d["ops_per_s"]:.1f} MiB/s={mib(d):.1f} ({mib(d)/CEIL["16M"]*100:.0f}% tran16M)  p50={d["p50_ms"]:.0f} p90={d["p90_ms"]:.0f} p99={d["p99_ms"]:.0f} err={d["errors"]} 503={d["errors_503"]} | p99/10s: {p99s}')
    print('-- trung vi')
    for ld in ('W2', 'W5', 'W30', 'WMIX'):
        row = {}
        for cfg in ('RGW', 'SC', 'CAND'):
            ks = [k for k in tot if k[0] == ld and k[1] == cfg]
            if ks: row[cfg] = [tot[k] for k in sorted(ks)]
        if not row: continue
        out = [ld]
        for cfg, ds in row.items():
            out.append(f'{cfg}(n={len(ds)}): ops {f(med([d["ops_per_s"] for d in ds]),1)} = {f(med([mib(d) for d in ds]),1)} MiB/s ({f(med([mib(d) for d in ds])/CEIL["16M"]*100)}% tran 16M, {f(med([mib(d) for d in ds])/CEIL["4M"]*100)}% tran 4M) p50 {f(med([d["p50_ms"] for d in ds]))} p90 {f(med([d["p90_ms"] for d in ds]))} p99 {f(med([d["p99_ms"] for d in ds]))}')
        if 'RGW' in row:
            for cfg in ('SC', 'CAND'):
                if cfg in row:
                    rr = []
                    for k in sorted(tot):
                        if k[0] == ld and k[1] == cfg and (ld, 'RGW', k[2]) in tot:
                            rr.append(tot[k]['p99_ms'] / tot[(ld, 'RGW', k[2])]['p99_ms'] - 1)
                    out.append(f'p99 {cfg} so RGW theo lan: ' + ', '.join(f'{x*100:+.0f}%' for x in rr) + f' (trung vi {f(med(rr) and med(rr)*100)}%)')
        print(' | '.join(out))
