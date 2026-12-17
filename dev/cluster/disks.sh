#!/bin/bash
# Tao o dia gia lap cho cum dev (chay tren host bang sudo, idempotent, chay lai sau moi lan reboot).
#
# Hai cau hinh (CLUSTER_PROFILE, phai giong bien cung ten khi bat cum, xem compose.yaml):
#   prodlike (mac dinh): giong cum prod (docs/REPORT-prodlike.md). 6 "HDD" WD Ultrastar 20 TB 7200 vong,
#     DB/WAL nam ngay tren HDD (khong co block.db rieng), tre 9 ms doc/ghi (gia dinh tat write cache),
#     ~165 IOPS ngau nhien, 266 MiB/s tuan tu, max_sectors_kb 128, mq-deadline. 3 o nhanh (class ssd) cho index.
#   legacy: cum dev cu (truoc 2026-12-15): tre 4 ms doc / 1 ms ghi, 150 IOPS, 180 MiB/s, DB/WAL tren
#     6 "NVMe" rieng (/dev/gorgw-db*). Dung de tai lap so lieu cu trong docs/RESULTS.md.
#
# Moi "HDD" la mot chong:
#     file -> loop (direct-io) -> dm-delay (tre moi IO) -> loop tren cung /dev/gorgw-hddN
#   va bo dieu khien iocost cua kernel tren loop tren cung voi mo hinh HDD 7200 vong:
#   IO ngau nhien ~RANDIOPS, IO tuan tu (sau khi kernel gop) re hon nhieu, bang thong BPS.
#   iocost tinh chi phi sau khi gop request nen 64 KiB tuan tu cua BlueStore khong bi tinh nhu
#   64 lan seek (blkio iops cua docker tinh tung bio nen qua bi quan cho ghi tuan tu).
#   iocost khong gioi han IO cua cgroup goc: chay fio kiem tra tu shell nguoi dung (cgroup con).
# 3 "NVMe/SSD" cho pool index (osd.6-8), loop direct-io, khong gioi han. NVME_BACKING chon nen:
#   ram (mac dinh): file trong tmpfs ($RAM_DIR, mac dinh /var/lib/go-rgw-disks-ram, size 16g), moi o NVME_SIZE=5G
#     (tmpfs chi cap phat RAM khi co ghi). Ghi dong bo duoi 0,1 ms (fio qd1 4 KiB fsync: ~12.500/s, bench/results/r2-fio-ram.txt).
#     Ly do: file tren ext4 cua dia ao (NVME_BACKING=disk) mat 6-8 ms moi ghi dong bo, ~150 lan/s, nut that gia o ca gateway va RGW
#     (docs/REPORT-prodlike.md muc 13, 14). LUU Y: khi may khoi dong lai tmpfs mat, ba OSD ssd mat du lieu va cum dev phai dung lai
#     tu dau (disks.sh up roi xoa volume go-rgw_ceph-data va chay lai start.sh); hdd khong bi anh huong.
#     Doi nen tren cum dang chay, tung OSD: dev/cluster/replace-ssd-osd.sh <6|7|8>.
#   disk: file nvmeN.img 20G tren ext4 nhu truoc 2026-12-17.
# Day van la mo phong gan dung: khong mo phong vi tri dau doc, vung trong/ngoai dia, cache cua o.
set -euo pipefail
PROFILE=${CLUSTER_PROFILE:-prodlike}
DIR=${DISK_DIR:-/var/lib/go-rgw-disks}
NVME_BACKING=${NVME_BACKING:-ram}; RAM_DIR=${RAM_DIR:-/var/lib/go-rgw-disks-ram}
case "$NVME_BACKING" in ram) NVME_DIR=$RAM_DIR; NVME_SIZE=${NVME_SIZE:-5G};; disk) NVME_DIR=$DIR; NVME_SIZE=${NVME_SIZE:-20G};; *) echo "NVME_BACKING phai la ram hoac disk"; exit 1;; esac
HDD_SIZE=${HDD_SIZE:-60G}; DB_SIZE=${DB_SIZE:-8G}
case "$PROFILE" in
  prodlike)
    HDD_READ_MS=${HDD_READ_MS:-9}; HDD_WRITE_MS=${HDD_WRITE_MS:-9}
    RANDIOPS=${HDD_RANDIOPS:-165}; SEQIOPS=${HDD_SEQIOPS:-4000}; BPS=${HDD_BPS:-278921216}
    # max_sectors_kb 1024 (prod: 128): voi 128 (mac dinh cua loop) iocost tinh phi seqiops cho moi request
    # 128 KiB nen doc tuan tu 1 MiB qd4 chi dat ~177 MiB/s; voi 1024 dat ~gia tri prod 266 MiB/s
    # (bench/results/prodlike-fio.txt). Day la tham so cua mo hinh, khong phai cua o that.
    MAXSECT=${HDD_MAX_SECTORS_KB:-1024}; NDB=0 ;;
  legacy)
    HDD_READ_MS=${HDD_READ_MS:-4}; HDD_WRITE_MS=${HDD_WRITE_MS:-1}
    RANDIOPS=${HDD_RANDIOPS:-150}; SEQIOPS=${HDD_SEQIOPS:-4000}; BPS=${HDD_BPS:-188743680}
    MAXSECT=${HDD_MAX_SECTORS_KB:-}; NDB=6 ;;
  *) echo "CLUSTER_PROFILE phai la prodlike hoac legacy"; exit 1 ;;
esac
cmd=${1:-up}
mkdir -p "$DIR"
loop_of() { losetup -j "$1" -O NAME -n | head -1; }
majmin() { lsblk -dno MAJ:MIN "$1" | tr -d ' '; }
if [ "$cmd" = down ]; then
  for i in 0 1 2 3 4 5; do
    t=$(readlink -f /dev/gorgw-hdd$i 2>/dev/null || true)
    [ -b "$t" ] && { echo "$(majmin $t) enable=0" > /sys/fs/cgroup/io.cost.qos || true; losetup -d "$t" || true; }
    rm -f /dev/gorgw-hdd$i
  done
  udevadm settle || true
  # loop tach "lazy": dm-delay ben duoi con mo trong chot lat, thu lai toi khi go duoc
  for d in $(dmsetup ls 2>/dev/null | awk '/^gorgw-/{print $1}'); do
    for _ in $(seq 1 20); do dmsetup remove "$d" 2>/dev/null && break; sleep 0.5; done
    dmsetup info "$d" >/dev/null 2>&1 && echo "khong go duoc $d (con mo?)"
  done
  for i in 0 1 2 3 4 5; do t=$(readlink -f /dev/gorgw-db$i 2>/dev/null || true); [ -b "$t" ] && losetup -d "$t" || true; rm -f /dev/gorgw-db$i; done
  for i in 0 1 2; do t=$(readlink -f /dev/gorgw-nvme$i 2>/dev/null || true); [ -b "$t" ] && losetup -d "$t" || true; rm -f /dev/gorgw-nvme$i; done
  for f in "$DIR"/*.img "$RAM_DIR"/*.img; do [ -e "$f" ] || continue; l=$(loop_of "$f"); [ -n "$l" ] && losetup -d "$l" || true; done
  # loop con tro toi anh da xoa (vd sau khi xoa anh truoc khi go)
  for l in $(losetup -a | awk -F: -v d="$DIR/" 'index($0, d) {print $1}'); do losetup -d "$l" || true; done
  exit 0
fi
modprobe dm_delay
for i in 0 1 2 3 4 5; do
  f="$DIR/hdd$i.img"; [ -f "$f" ] || truncate -s "$HDD_SIZE" "$f"
  l=$(loop_of "$f"); [ -n "$l" ] || l=$(losetup -f --show --direct-io=on "$f")
  if ! dmsetup info "gorgw-hdd$i-lat" >/dev/null 2>&1; then
    s=$(blockdev --getsz "$l")
    dmsetup create "gorgw-hdd$i-lat" --table "0 $s delay $l 0 $HDD_READ_MS $l 0 $HDD_WRITE_MS"
  fi
  top=$(readlink -f /dev/gorgw-hdd$i 2>/dev/null || true)
  if [ ! -b "$top" ]; then
    top=$(losetup -f --show --direct-io=on "/dev/mapper/gorgw-hdd$i-lat")
    ln -sfn "$top" /dev/gorgw-hdd$i
  fi
  echo mq-deadline > /sys/block/$(basename $top)/queue/scheduler 2>/dev/null || true
  [ -z "$MAXSECT" ] || echo "$MAXSECT" > /sys/block/$(basename $top)/queue/max_sectors_kb
  mm=$(majmin "$top")
  echo "$mm ctrl=user model=linear rbps=$BPS rseqiops=$SEQIOPS rrandiops=$RANDIOPS wbps=$BPS wseqiops=$SEQIOPS wrandiops=$RANDIOPS" > /sys/fs/cgroup/io.cost.model
  echo "$mm enable=1 ctrl=user rpct=0 rlat=0 wpct=0 wlat=0 min=100 max=100" > /sys/fs/cgroup/io.cost.qos
done
for i in $(seq 0 $((NDB - 1))); do
  f="$DIR/db$i.img"; [ -f "$f" ] || truncate -s "$DB_SIZE" "$f"
  l=$(loop_of "$f"); [ -n "$l" ] || l=$(losetup -f --show --direct-io=on "$f")
  ln -sfn "$l" "/dev/gorgw-db$i"
done
[ "$NVME_BACKING" = ram ] && { mkdir -p "$RAM_DIR"; mountpoint -q "$RAM_DIR" || mount -t tmpfs -o size=16g,mode=755 tmpfs "$RAM_DIR"; }
for i in 0 1 2; do
  f="$NVME_DIR/nvme$i.img"; [ -f "$f" ] || truncate -s "$NVME_SIZE" "$f"
  l=$(loop_of "$f"); [ -n "$l" ] || l=$(losetup -f --show --direct-io=on "$f")
  ln -sfn "$l" "/dev/gorgw-nvme$i"
done
for i in 0 1 2 3 4 5; do echo "hdd$i  /dev/gorgw-hdd$i -> $(readlink -f /dev/gorgw-hdd$i) $(grep "^$(majmin $(readlink -f /dev/gorgw-hdd$i)) " /sys/fs/cgroup/io.cost.qos | cut -d' ' -f2)"; done
echo "profile=$PROFILE read=${HDD_READ_MS}ms write=${HDD_WRITE_MS}ms randiops=$RANDIOPS seqiops=$SEQIOPS bps=$BPS max_sectors_kb=${MAXSECT:-default}"
for i in $(seq 0 $((NDB - 1))); do echo "db$i   /dev/gorgw-db$i -> $(readlink -f /dev/gorgw-db$i)"; done
for i in 0 1 2; do echo "nvme$i /dev/gorgw-nvme$i -> $(readlink -f /dev/gorgw-nvme$i)"; done
