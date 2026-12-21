#!/usr/bin/env python3
"""Bang tong hop cho bench/run-tls-plan.sh.  python3 bench/tls-summary.py [PREFIX] [RAW]
Doc bench/results/PREFIX.jsonl (client), PREFIX-osd.jsonl, PREFIX-gw.jsonl va mau tho 5 s o RAW
(mac dinh /var/tmp/go-rgw-PREFIX-raw): .win, .iostat, .dstats, costusage.log.
Ghi bang vao bench/results/PREFIX-summary.txt va in ra man hinh."""
import collections, json, os, re, sys

PREFIX = sys.argv[1] if len(sys.argv) > 1 else 'tls-baseline'
RAW = sys.argv[2] if len(sys.argv) > 2 else f'/var/tmp/go-rgw-{PREFIX}-raw'
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'results')
def jl(name):
    p = os.path.join(ROOT, name)
    return [json.loads(l) for l in open(p) if l.strip()] if os.path.exists(p) else []
client, osdj, gwj = jl(PREFIX + '.jsonl'), jl(PREFIX + '-osd.jsonl'), jl(PREFIX + '-gw.jsonl')
OSD = {r['tag']: r for r in osdj}
GW = {r['tag']: r for r in gwj}
HDD = {os.path.basename(os.path.realpath(f'/dev/gorgw-hdd{i}')) for i in range(6)}
SSD = {os.path.basename(os.path.realpath(f'/dev/gorgw-nvme{i}')) for i in range(3)}
LOADS = ['W2', 'W5', 'W30', 'WMIX']
out = []
def P(s=''): out.append(s)
def f(x, n=0): return '-' if x is None else (f'{x:,.{n}f}'.replace(',', '.') if n == 0 else f'{x:.{n}f}'.replace('.', ','))

def window(tag):
    try:
        a, b = [float(x) for x in open(f'{RAW}/{tag}.win').read().split()[:2]]
        return a, b
    except (OSError, ValueError):
        return None

def blocks(path, header_prefix=None):
    """[(epoch, [dong...])] tu file 'T epoch' roi cac dong."""
    res, cur = [], None
    try:
        for l in open(path):
            if l.startswith('T '):
                cur = (float(l.split()[1]), []); res.append(cur)
            elif cur is not None and l.strip():
                cur[1].append(l.rstrip('\n'))
    except OSError:
        pass
    return res

def iostat(tag, win):
    """Trung binh / lon nhat cua HDD va SSD trong cua so, tu iostat -x 5 s."""
    if not win: return {}
    res = {'hdd': collections.defaultdict(list), 'ssd': collections.defaultdict(list)}
    for t, lines in blocks(f'{RAW}/{tag}.iostat'):
        if not (win[0] + 4 <= t <= win[1] + 3): continue
        hdr = None; rows = {'hdd': [], 'ssd': []}
        for l in lines:
            c = l.split()
            if c[0] == 'Device': hdr = c; continue
            if hdr is None or len(c) != len(hdr): continue
            d = dict(zip(hdr, c))
            kind = 'hdd' if c[0] in HDD else 'ssd' if c[0] in SSD else None
            if kind: rows[kind].append(d)
        for k, rs in rows.items():
            if not rs: continue
            g = lambda n: [float(r.get(n, 0)) for r in rs]
            res[k]['util_mean'].append(sum(g('%util')) / len(rs)); res[k]['util_max'].append(max(g('%util')))
            res[k]['iops'].append(sum(a + b for a, b in zip(g('r/s'), g('w/s'))) / len(rs))     # moi o
            res[k]['mibs'].append(sum(a + b for a, b in zip(g('rkB/s'), g('wkB/s'))) / len(rs) / 1024)
            res[k]['aqu'].append(sum(g('aqu-sz')) / len(rs))
    o = {}
    for k, d in res.items():
        if not d['util_mean']: continue
        n = len(d['util_mean'])
        o[k] = dict(n=n, util_avg=sum(d['util_mean']) / n, util_peak=max(d['util_max']), iops=sum(d['iops']) / n,
                    mibs=sum(d['mibs']) / n, aqu=sum(d['aqu']) / n)
    return o

def iocost(win):
    if not win: return None
    rows = []
    try:
        for l in open(f'{RAW}/costusage.log'):
            x = l.split()
            if len(x) == 7: rows.append([float(v) for v in x])
    except OSError: return None
    rows = [r for r in rows if win[0] - 5 <= r[0] <= win[1] + 5]
    if len(rows) < 2: return None
    a, b = rows[0], rows[-1]; dt = (b[0] - a[0]) * 1e6
    busy = [(b[i] - a[i]) / dt * 100 for i in range(1, 7)]
    # dinh theo khoang 5 s
    peak = max(sum((rows[k][i] - rows[k - 1][i]) for i in range(1, 7)) / ((rows[k][0] - rows[k - 1][0]) * 1e6) / 6 * 100 for k in range(1, len(rows)))
    return dict(avg=sum(busy) / 6, max=max(busy), peak5=peak)

GROUPS = [('gateway (3)', r'packgw-\d+'), ('RGW (3)', r'rgw[123]-1'), ('HAProxy', r'haproxy-1'), ('ceph (OSD+mon+RGW cu)', r'ceph-1'), ('client (dev)', r'dev-1')]
def mem(s):
    m = re.match(r'([\d.]+)([KMG]i?B)', s)
    return float(m.group(1)) * {'KiB': 1 / 1024, 'MiB': 1, 'GiB': 1024, 'kB': 1 / 1024, 'MB': 1, 'GB': 1024}[m.group(2)] if m else 0
def dstats(tag, win):
    if not win: return {}
    cpu = collections.defaultdict(list); rss = collections.defaultdict(list); host = []
    for t, lines in blocks(f'{RAW}/{tag}.dstats'):
        if not (win[0] + 2 <= t <= win[1] + 2): continue
        s = collections.defaultdict(float); m = collections.defaultdict(float)
        for l in lines:
            c = l.split()
            if c[0] == 'H': host.append([int(x) for x in c[2:]]); continue
            if len(c) < 3: continue
            for g, pat in GROUPS:
                if re.search(pat + '$', c[0]):
                    s[g] += float(c[1].rstrip('%')); m[g] += mem(c[2])
        for g in s: cpu[g].append(s[g]); rss[g].append(m[g])
    o = {g: dict(cpu_avg=sum(v) / len(v), cpu_max=max(v), mem_max=max(rss[g])) for g, v in cpu.items()}
    if len(host) >= 2:
        a, b = host[0], host[-1]; tot = sum(b) - sum(a); idle = (b[3] + b[4]) - (a[3] + a[4])
        o['host'] = dict(cpu_pct=(1 - idle / tot) * 100 * 32 if tot else 0)   # % cua mot nhan (32 nhan)
    return o

def sysname(s): return {'gw': 'gateway', 'rgw': 'RGW'}[s]

# ---------------- hieu chuan ----------------
cal = {}
for r in client:
    m = re.fullmatch(r'cal-(gw|rgw)-(\w+)-r(\d+)', r['label'])
    if m: cal[(m[1], m[2], int(m[3]))] = r
P('## Công suất tối đa: PUT vòng kín, %s kết nối, %s s' % ('256', '60'))
P()
P('| Tải | Hệ | object/s | MB/s | p50 ms | p95 ms | p99 ms | max ms | lỗi | 503 | IO ghi HDD / object |')
P('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
capmax = {}
for ld in LOADS:
    for s in ('gw', 'rgw'):
        for (ss, l, n), r in sorted(cal.items()):
            if ss == s and l == ld:
                o = OSD.get(r['label'], {}); w = o.get('hdd_w_ios')
                P(f"| {ld} | {sysname(s)} | {f(r['ops_per_s'], 1)} | {f(r['mb_per_s'], 1)} | {f(r['p50_ms'])} | {f(r['p95_ms'])} | {f(r['p99_ms'])} | {f(r['max_ms'])} | {r['errors']} | {r['errors_503']} | {f(w / r['ok'], 2) if w else '-'} |")
                capmax[(s, ld)] = max(capmax.get((s, ld), 0), r['ops_per_s'])
P()
P('Mỗi cỡ của WMIX (calibration):')
P()
P('| Hệ | Cỡ | object/s | p50 ms | p95 ms | p99 ms | max ms |')
P('| --- | --- | --- | --- | --- | --- | --- |')
for (s, l, n), r in sorted(cal.items()):
    if l == 'WMIX':
        for c in r.get('classes', []):
            P(f"| {sysname(s)} | {c['bucket'].replace('rgw-', '').replace('-r3', '')} | {f(c['ops_per_s'], 1)} | {f(c['p50_ms'])} | {f(c['p95_ms'])} | {f(c['p99_ms'])} | {f(c['max_ms'])} |")
P()

# ---------------- nhip co dinh ----------------
sus = collections.defaultdict(dict); susm = collections.defaultdict(list)
for r in client:
    m = re.fullmatch(r'sus-(gw|rgw)-(\w+)-(\d+)(?:-m(\d+))?', r['label'])
    if not m: continue
    k = (m[1], m[2], int(m[3]))
    if m[4]: susm[k].append(r)
    else: sus[k] = r
P('## Nhịp cố định 10 phút (P3 = 50%, P4 = 80% công suất tối đa của hệ chậm hơn, cùng nhịp cho hai hệ)')
P()
P('| Tải | % | Nhịp đặt (object/s) | Hệ | Đạt (object/s) | p50 ms (từng phút min–max) | p95 ms | p99 ms (từng phút min–max) | p99 cả 10 phút | max ms | lỗi / 503 | IO ghi HDD / object |')
P('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
for ld in LOADS:
    for pct in (50, 80):
        for s in ('gw', 'rgw'):
            r = sus.get((s, ld, pct))
            if not r: continue
            ms = susm[(s, ld, pct)]
            rng = lambda key: f"{f(min(m[key] for m in ms))}–{f(max(m[key] for m in ms))}" if ms else '-'
            o = OSD.get(r['label'], {}); w = o.get('hdd_w_ios')
            ach = sum(m['ok'] for m in ms) / sum(m['seconds'] for m in ms) if ms else r['ops_per_s']
            P(f"| {ld} | {pct} | {f(r['rate'], 2)} | {sysname(s)} | {f(ach, 2)} | {rng('p50_ms')} | {f(r['p95_ms'])} | {rng('p99_ms')} | {f(r['p99_ms'])} | {f(r['max_ms'])} | {r['errors']} / {r['errors_503']} | {f(w / r['ok'], 2) if w else '-'} |")
P()
P('Theo từng phút (object/s đạt, p50 / p95 / p99 / max ms):')
P()
for ld in LOADS:
    for pct in (50, 80):
        for s in ('gw', 'rgw'):
            ms = susm.get((s, ld, pct))
            if not ms: continue
            P(f'- {ld} {pct}% {sysname(s)}: ' + '; '.join(f"ph{m['minute']} {m['ops_per_s']:.1f} ({m['p50_ms']:.0f}/{m['p95_ms']:.0f}/{m['p99_ms']:.0f}/{m['max_ms']:.0f})" for m in ms))
P()
P('WMIX, từng cỡ (cả 10 phút):')
P()
P('| % | Hệ | Cỡ | object/s | p50 ms | p95 ms | p99 ms | max ms |')
P('| --- | --- | --- | --- | --- | --- | --- | --- |')
for pct in (50, 80):
    for s in ('gw', 'rgw'):
        r = sus.get((s, 'WMIX', pct))
        for c in (r or {}).get('classes', []):
            P(f"| {pct} | {sysname(s)} | {c['bucket'].replace('rgw-', '').replace('-r3', '')} | {f(c['ops_per_s'], 2)} | {f(c['p50_ms'])} | {f(c['p95_ms'])} | {f(c['p99_ms'])} | {f(c['max_ms'])} |")
P()

# ---------------- chan doan (diag): thu tu chay va chi phi TLS/HAProxy ----------------
diag = [r for r in client if re.fullmatch(r'diag-(gw|rgw|gwhttp)-\w+-\d+', r['label'])]
if diag:
    P('## Chẩn đoán: PUT nhịp 50% trong 3 phút, đổi thứ tự chạy và bỏ TLS (không thuộc plan)')
    P()
    P('| Thứ tự | Đường vào | Nhịp (object/s) | Đạt | p50 ms (từng phút) | p95 ms | p99 ms | max ms | lỗi |')
    P('| --- | --- | --- | --- | --- | --- | --- | --- | --- |')
    names = {'gw': 'gateway qua HAProxy TLS :443', 'rgw': 'RGW TLS (3 địa chỉ)', 'gwhttp': 'gateway qua HAProxy HTTP :8080'}
    for r in diag:
        m = re.fullmatch(r'diag-(gw|rgw|gwhttp)-(\w+)-(\d+)', r['label'])
        mins = [x for x in client if x['label'].startswith(r['label'] + '-m')]
        P(f"| {m[3]} | {names[m[1]]} | {f(r['rate'], 2)} | {f(r['ops_per_s'], 1)} | {'/'.join(f(x['p50_ms']) for x in mins)} | {f(r['p95_ms'])} | {f(r['p99_ms'])} | {f(r['max_ms'])} | {r['errors']} |")
    P()

# ---------------- tai nguyen ----------------
P('## Mức bận đĩa và CPU trong cửa sổ chạy của s3bench (mẫu 5 s)')
P()
P('iocost = phần ngân sách thiết bị của mô hình HDD đã dùng (100% = HDD giả lập bão hoà; %util của iostat không dùng làm độ bão hoà vì dm-delay giữ mỗi IO 9 ms). HDD/SSD: trung bình 6 HDD (3 SSD).')
P()
P('| Lần chạy | iocost HDD avg / max ổ | iostat HDD %util avg / đỉnh | HDD IOPS mỗi ổ | HDD MiB/s mỗi ổ | HDD aqu-sz | SSD %util avg / đỉnh | SSD IOPS mỗi ổ | SSD MiB/s mỗi ổ | commit OSD ms avg / p95 / max |')
P('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
labels = [r['label'] for r in client if re.fullmatch(r'(cal-\w+-\w+-r\d+|sus-\w+-\w+-\d+)', r['label'])]
RES = {}
for lb in labels:
    w = window(lb); io = iostat(lb, w); ic = iocost(w); ds = dstats(lb, w); RES[lb] = (io, ic, ds)
    h, s = io.get('hdd', {}), io.get('ssd', {}); o = OSD.get(lb, {})
    P(f"| {lb} | {f(ic['avg'], 1) + ' / ' + f(ic['max'], 1) if ic else '-'} | {f(h.get('util_avg'), 1)} / {f(h.get('util_peak'), 1)} | {f(h.get('iops'), 0)} | {f(h.get('mibs'), 1)} | {f(h.get('aqu'), 1)} | "
      f"{f(s.get('util_avg'), 1)} / {f(s.get('util_peak'), 1)} | {f(s.get('iops'), 0)} | {f(s.get('mibs'), 1)} | {f(o.get('osdperf_commit_ms_avg'), 0)} / {f(o.get('osdperf_commit_ms_p95'), 0)} / {f(o.get('osdperf_commit_ms_max'), 0)} |")
P()
P('CPU (% của một nhân, tổng các container cùng loại; avg / max theo mẫu) và RAM lớn nhất (MiB):')
P()
P('| Lần chạy | ' + ' | '.join(g for g, _ in GROUPS) + ' | máy chủ (nhân) |')
P('| --- | ' + ' | '.join('---' for _ in GROUPS) + ' | --- |')
for lb in labels:
    ds = RES[lb][2]
    cells = [f"{f(ds[g]['cpu_avg'])} / {f(ds[g]['cpu_max'])} ({f(ds[g]['mem_max'])} MiB)" if g in ds else '-' for g, _ in GROUPS]
    P(f"| {lb} | " + ' | '.join(cells) + f" | {f(ds['host']['cpu_pct'] / 100, 1) if 'host' in ds else '-'} |")
P()
P('Ghi HDD: số lần ghi, byte ghi HDD / byte dữ liệu client (gồm 3 bản sao), deferred, và đếm phía gateway:')
P()
P('| Lần chạy | object OK | IO ghi HDD / object | byte ghi HDD / byte client | deferred / object | append RADOS | object / append | 503 phía gateway |')
P('| --- | --- | --- | --- | --- | --- | --- | --- |')
for lb in labels:
    r = next(x for x in client if x['label'] == lb); o = OSD.get(lb, {}); g = GW.get(lb)
    ok = r['ok']; cb = r['mb_per_s'] * 1e6 * r['seconds']
    ap = (g or {}).get('rados_ops', {}).get('append:ok') if g else None
    P(f"| {lb} | {ok} | {f(o['hdd_w_ios'] / ok, 2) if o else '-'} | {f(o['hdd_w_bytes'] / cb, 2) if o and cb else '-'} | {f(o['defer_ops'] / ok, 2) if o else '-'} | {ap if ap else '-'} | {f(ok / ap, 1) if ap else '-'} | {g['put_503'] if g else '-'} |")
txt = '\n'.join(out) + '\n'
open(os.path.join(ROOT, PREFIX + '-summary.txt'), 'w').write(txt)
print(txt)
