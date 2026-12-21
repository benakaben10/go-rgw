#!/bin/bash
# Tra lai cho may chu phan dia trong cua 6 OSD HDD (CHI cum dev). Loop tren cung khong chuyen discard
# nen sau khi xoa du lieu benchmark, file anh HDD (sparse) khong nho lai. Lan luot tung OSD:
# noout, dung OSD, ceph-bluestore-tool free-dump, fallocate --punch-hole cac vung trong tren file anh, bat lai OSD.
# Ban do offset 1:1: file -> loop -> dm-delay (linear, offset 0) -> loop -> BlueStore.
set -euo pipefail
DIR=${DISK_DIR:-/var/lib/go-rgw-disks}
CE="sudo docker exec go-rgw-ceph-1"
$CE ceph osd set noout >/dev/null
for i in ${OSDS:-0 1 2 3 4 5}; do
  before=$(sudo du -k "$DIR/hdd$i.img" | cut -f1)
  # OSD da dung tro thanh zombie (PID 1 cua container khong thu don): cho toi khi khong con tien trinh song
  $CE sh -c "pkill -f '^ceph-osd -i $i\$' || true; while ps -eo stat=,args= | grep -v '^Z' | grep -q 'ceph-osd -i $i\$'; do sleep 1; done"
  # OSD vua thoat co the chua nha khoa thiet bi: thu lai vai lan (neu khong, set -e dung script khi OSD con tat)
  for _ in 1 2 3 4 5 6; do
    $CE ceph-bluestore-tool --path /var/lib/ceph/osd/ceph-$i free-dump > /tmp/claude-freedump.$i.json 2>/dev/null && [ -s /tmp/claude-freedump.$i.json ] && break
    sleep 5
  done
  sudo python3 - "$DIR/hdd$i.img" /tmp/claude-freedump.$i.json <<'PY'
import json, os, sys, ctypes
img, dump = sys.argv[1], sys.argv[2]
t = open(dump).read()   # "block:" roi JSON
d = json.JSONDecoder().raw_decode(t[t.index('{'):])[0]
assert d.get('alloc_name', 'block') == 'block'
print(f"{img}: dung {(d['capacity'] - sum(int(str(e['length']), 0) for e in d['extents'])) / 2**30:.1f} GiB / {d['capacity'] / 2**30:.0f} GiB")
ext = d.get('extents') or d.get('alloc', {}).get('extents') or []
libc = ctypes.CDLL('libc.so.6', use_errno=True)
fd = os.open(img, os.O_RDWR)
n = tot = 0
for e in ext:
    off = int(str(e['offset']), 0); ln = int(str(e['length']), 0)
    if ln < (1 << 20): continue          # chi vung >= 1 MiB
    if libc.fallocate(fd, 3, ctypes.c_long(off), ctypes.c_long(ln)) != 0:  # PUNCH_HOLE|KEEP_SIZE
        raise OSError(ctypes.get_errno(), 'fallocate')
    n += 1; tot += ln
os.close(fd)
print(f"{img}: punch {n} vung, {tot/2**30:.1f} GiB")
PY
  rm -f /tmp/claude-freedump.$i.json
  $CE ceph-osd -i $i
  echo "osd.$i: $((before/1048576)) GiB -> $(( $(sudo du -k "$DIR/hdd$i.img" | cut -f1) / 1048576 )) GiB"
  for _ in $(seq 1 60); do $CE ceph osd stat -f json | python3 -c "import json,sys;d=json.load(sys.stdin);sys.exit(0 if d['num_up_osds']==d['num_osds'] else 1)" && break; sleep 2; done
done
$CE ceph osd unset noout >/dev/null
for _ in $(seq 1 90); do $CE ceph pg stat | grep -qE '^[0-9]+ pgs: [0-9]+ active\+clean;' && break; sleep 2; done
$CE ceph -s | grep -E 'health|osd:|pgs:'
df -h / | tail -1
