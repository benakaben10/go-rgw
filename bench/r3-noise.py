#!/usr/bin/env python3
"""Danh gia nhieu cua mot o do (bench/run-tls-plan.sh step_cell).
python3 -I bench/r3-noise.py RAW TAG GATE_NOISY LOAD0 GATE_WAIT EXT_RETRY
In mot dong JSON: loadavg 1 phut dau/cuoi/lon nhat trong o, CPU ngoai uoc luong (nhan) = nhan ban cua may chu
(/proc/stat) tru tong CPU cac container cua cum (docker stats). Ma thoat 3 = nen do lai (cong da yen luc dau
nhung CPU ngoai trung binh > EXT_RETRY nhan)."""
import collections, json, re, sys
raw, tag, noisy, load0, gwait, ext_retry = sys.argv[1], sys.argv[2], int(sys.argv[3]), float(sys.argv[4]), int(sys.argv[5]), float(sys.argv[6])
try: a, b = [float(x) for x in open(f'{raw}/{tag}.win').read().split()[:2]]
except (OSError, ValueError): a = b = 0
loads = []
try:
    for l in open(f'{raw}/{tag}.load'):
        f = l.split()
        if len(f) == 2 and a <= float(f[0]) <= b + 5: loads.append(float(f[1]))
except OSError: pass
cur = None; host = []; cpu = []; ts = []; lastT = None
try:
    for l in open(f'{raw}/{tag}.dstats'):
        f = l.split()
        if not f: continue
        if f[0] == 'T': lastT = float(f[1])
        elif f[0] == 'H' and len(f) > 5:
            host.append([int(x) for x in f[2:]]); ts.append(lastT)
            if cur is not None: cpu.append(cur)
            cur = 0.0
        elif len(f) >= 3 and f[1].endswith('%') and cur is not None:
            cur += float(f[1].rstrip('%')) / 100
except OSError: pass
ext = None
if len(host) >= 2:
    h0, h1 = host[0], host[-1]
    tot = sum(h1[:8]) - sum(h0[:8]); busy = tot - ((h1[3] + h1[4]) - (h0[3] + h0[4]))
    # H dong: "H cpu user nice system idle iowait irq softirq steal"; moi dong dstats cach nhau ~1-2 s, thoi gian = tot / (100 * nhan)
    cores_busy = busy / 100.0 / max(1.0, ts[-1] - ts[0]) if ts[-1] and ts[0] else None
    mine = sum(cpu[1:]) / max(1, len(cpu[1:])) if len(cpu) > 1 else 0
    ext = max(0.0, cores_busy - mine) if cores_busy is not None else None
bb = b > a
r = dict(tag=tag, noisy=noisy, load_start=load0, gate_wait_s=gwait, load_end=loads[-1] if loads else None,
         load_max=max(loads) if loads else None, load_mean=sum(loads) / len(loads) if loads else None,
         host_busy_cores=round(cores_busy, 2) if len(host) >= 2 and cores_busy is not None else None, my_cores=round(mine, 2) if len(host) >= 2 else None,
         ext_cores=round(ext, 2) if ext is not None else None)
retry = noisy == 0 and ext is not None and ext > ext_retry
r['retry'] = int(retry)
print(json.dumps(r))
sys.exit(3 if retry else 0)
