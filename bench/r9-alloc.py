"""Lay mau bluestore.allocated cua 6 OSD HDD (perf dump, tuc thoi, khong qua mgr): python3 -I bench/r9-alloc.py OUT STOPFILE [max_s]
Moi dong: epoch tong_allocated. Dung khi STOPFILE ton tai (them 25 s) hoac het max_s."""
import json, os, subprocess, sys, time
out, stop = sys.argv[1], sys.argv[2]; mx = float(sys.argv[3]) if len(sys.argv) > 3 else 3000
cmd = ['sudo', 'docker', 'exec', 'go-rgw-ceph-1', 'sh', '-c', 'for o in 0 1 2 3 4 5; do ceph daemon osd.$o perf dump bluestore; done']
t0 = time.time(); end = None; f = open(out, 'w')
while time.time() - t0 < mx:
    t = time.time()
    r = subprocess.run(cmd, capture_output=True, text=True).stdout
    dec = json.JSONDecoder(); i = 0; tot = 0
    while i < len(r):
        while i < len(r) and r[i] in ' \n': i += 1
        if i >= len(r): break
        o, j = dec.raw_decode(r, i); i = j; tot += o['bluestore']['allocated']
    f.write(f'{t:.3f} {tot}\n'); f.flush()
    if end is None and os.path.exists(stop): end = time.time() + 25
    if end and time.time() > end: break
    time.sleep(max(0, 0.5 - (time.time() - t)))
