"""HDD (loop16-26, 6 cai) trong cua so do: python3 -I bench/r7-iostat.py RAW TAG [TAG...]
In trung binh r/s, w/s, r_await, w_await (ms), wareq-sz (KiB), %util va r_await lon nhat cua cac khoang 5 s."""
import sys
raw = sys.argv[1]
HDD = {'loop16', 'loop18', 'loop20', 'loop22', 'loop24', 'loop26'}
for tag in sys.argv[2:]:
    t0, t1 = [float(x) for x in open(f'{raw}/{tag}.win').read().split()[:2]]
    cur = None; acc = []
    for l in open(f'{raw}/{tag}.iostat'):
        p = l.split()
        if l.startswith('T '): cur = float(p[1]); continue
        if cur is None or not (t0 + 5 <= cur <= t1) or not p or p[0] not in HDD: continue
        v = [float(x) for x in p[1:]]
        acc.append((v[0], v[6], v[4], v[10], v[11], v[21]))
    n = len(acc)
    m = [sum(a[i] for a in acc) / n for i in range(6)]
    print(f"{tag}: r/s {m[0]:.1f} w/s {m[1]:.1f} r_await {m[2]:.1f} w_await {m[3]:.1f} wareq {m[4]:.0f}KiB util {m[5]:.1f}% max r_await(5s) {max(a[2] for a in acc):.1f} n={n}")
