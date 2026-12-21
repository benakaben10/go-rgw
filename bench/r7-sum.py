"""Tong hop vong 7: python3 -I bench/r7-sum.py [nhan-tien-to ...]   doc bench/results/r7-*.jsonl (khong -gw/-osd/-noise).
Moi o: PUT object/s, p50/p99; GET p50/p99; HDD IO (ghi, doc) moi object (PUT+GET), HDD %ban, op_r OSD ms."""
import glob, json, sys, re
pre = sys.argv[1:]
rows = []
for f in sorted(glob.glob('bench/results/r7-*.jsonl')):
    if re.search(r'-(gw|osd|noise)\.jsonl$', f): continue
    for l in open(f):
        try: d = json.loads(l)
        except Exception: continue
        if re.search(r'-m\d$', d.get('label', '')) or d.get('label', '').startswith('ingest'): continue
        rows.append((f, d))
osd = {}
for f in glob.glob('bench/results/r7-*-osd.jsonl'):
    for l in open(f):
        try: d = json.loads(l); osd[d['tag']] = d
        except Exception: pass
for f, d in rows:
    lb = d['label']
    if pre and not any(lb.startswith(p) for p in pre): continue
    g = d.get('get') or {}
    o = osd.get(lb, {})
    n = d['ok'] + g.get('ok', 0)
    io = f"w {o['hdd_w_ios']/n:.1f} r {o['hdd_r_ios']/n:.2f} util {o['hdd_util_avg']:.0f}% opr {o['op_r_ms_avg']:.1f}" if o else '-'
    print(f"{lb:22s} PUT {d['ops_per_s']:6.1f}/s p50 {d['p50_ms']:7.1f} p99 {d['p99_ms']:7.1f} | GET {g.get('ops_per_s',0):5.1f}/s p50 {g.get('p50_ms',0):5.1f} p95 {g.get('p95_ms',0):5.1f} p99 {g.get('p99_ms',0):6.1f} | err {d['errors']}/{d['errors_503']} | HDD IO/obj {io}")
