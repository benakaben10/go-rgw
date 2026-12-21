"""Thoi diem bluestore.allocated that ve moc: python3 -I bench/r9-allocsum.py RAW TAG
Moc = gia tri dau mau (truoc ghi); dinh = max truoc tdel; 've moc' = <= moc + 5% (dinh - moc); tinh giay tu tdel (luc bat dau xoa)."""
import sys
raw, tag = sys.argv[1:3]
rows = [tuple(map(float, l.split())) for l in open(f'{raw}/{tag}.alloc')]
td = float(open(f'{raw}/{tag}.tdel').read().split()[0])
base = rows[0][1]; peak = max(v for t, v in rows if t <= td + 1)
thr = base + 0.05 * (peak - base)
first = next((t - td for t, v in rows if t >= td and v <= thr), None)
half = next((t - td for t, v in rows if t >= td and v <= base + 0.5 * (peak - base)), None)
print(f'{tag}: moc {base/2**30:.2f} GiB, dinh {peak/2**30:.2f} GiB, 50% sau {half}, ve moc (5%) sau {first} s tu luc bat dau xoa; mau cuoi {rows[-1][1]/2**30:.2f} GiB')
