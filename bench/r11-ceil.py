# Vong 11: tom tat rados bench (tran cum): MB/s trung binh o trang thai ben (bo SKIP giay dau, bo giay cuoi) va ca bang tong
import re, sys, glob, os
raw = sys.argv[1] if len(sys.argv) > 1 else '/var/tmp/go-rgw-r11-raw'
SKIP = 5
for f in sorted(glob.glob(f'{raw}/ceil-*.out')):
    name = os.path.basename(f)[:-4]
    cur, tot, lat = [], None, None
    for l in open(f):
        m = re.match(r'\s*(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+([\d.]+)\s+(\d+)\s+', l)
        if m: cur.append((int(m.group(1)), float(m.group(6))))
        m = re.match(r'Bandwidth \(MB/sec\):\s+([\d.]+)', l)
        if m: tot = float(m.group(1))
        m = re.match(r'Average Latency\(s\):\s+([\d.]+)', l)
        if m: lat = float(m.group(1))
    st = [v for s, v in cur if s > SKIP]
    avg = sum(st) / len(st) if st else 0
    util = ''
    io = f'{raw}/{name}.iostat'
    if os.path.exists(io):
        u = [float(l.split()[-1]) for l in open(io) if re.match(r'^(sd|vd|loop|dm-|nvme)\S+\s', l) and len(l.split()) > 10]
        # %util lon nhat moi dong thiet bi; lay trung binh cac gia tri khac 0
        nz = [x for x in u if x > 0]
        util = f' HDD util tb(khac 0)={sum(nz)/len(nz):.0f}%' if nz else ''
    print(f'{name}: tong {tot} MB/s; ben (giay {SKIP+1}-{cur[-1][0] if cur else 0}) {avg:.1f} MB/s (logic); ghi vat ly ~{avg*3:.0f} MB/s; tre tb {lat} s{util}')
