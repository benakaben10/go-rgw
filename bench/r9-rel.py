"""Phan bo nha credit tu mau 200 ms (.gws): python3 -I bench/r9-rel.py FILE [bo_qua_s=10]
Moi gateway: so mau, khoang lang (cac mau lien tiep flush_count khong doi), byte nha moi mau, so cho (waiters) trung binh."""
import json, sys, statistics as st
f = sys.argv[1]; skip = float(sys.argv[2]) if len(sys.argv) > 2 else 10
rows = [json.loads(l) for l in open(f)]
t0 = rows[0]['t']
def pct(a, p):
    a = sorted(a); return a[min(len(a) - 1, int(p * len(a)))] if a else 0
for g in ('0', '1', '2'):
    ser = [(r['t'] - t0, r[g]) for r in rows if g in r and r['t'] - t0 >= skip]
    if len(ser) < 5: continue
    gaps, cur, rel, wt, used = [], 0.0, [], [], []
    for (ta, a), (tb, b) in zip(ser, ser[1:]):
        dc = b.get('packgw_wal_flush_count_total', 0) - a.get('packgw_wal_flush_count_total', 0)
        db = b.get('packgw_wal_flush_bytes_total', 0) - a.get('packgw_wal_flush_bytes_total', 0)
        rel.append(db / 1048576)
        wt.append(b.get('packgw_wal_gate_waiters', 0)); used.append(b.get('packgw_wal_gate_used_bytes', 0) / 1048576)
        if dc == 0: cur += tb - ta
        else:
            if cur: gaps.append(cur)
            cur = 0.0
    if cur: gaps.append(cur)
    dur = ser[-1][0] - ser[0][0]
    print(f'gw{g}: {dur:.0f}s flush={(ser[-1][1]["packgw_wal_flush_count_total"]-ser[0][1]["packgw_wal_flush_count_total"])/dur:.1f}/s '
          f'MiB/s={sum(rel)/dur:.1f} nha/mau MiB p50={pct(rel,.5):.1f} p90={pct(rel,.9):.1f} max={max(rel):.1f}; '
          f'mau 0 nha={sum(1 for x in rel if x==0)}/{len(rel)}; khoang lang >=0.4s: {sum(1 for x in gaps if x>=.4)} max={max(gaps or [0]):.2f}s p90={pct(gaps,.9):.2f}s; '
          f'waiters mean={st.mean(wt):.1f} used mean={st.mean(used):.0f} MiB')
