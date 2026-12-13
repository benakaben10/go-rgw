#!/bin/bash
# Tao o dia gia lap cho cum dev (chay tren host bang sudo, idempotent, chay lai sau moi lan reboot).
#
# 6 "HDD" du lieu, moi o la mot chong:
#     file -> loop (direct-io) -> dm-delay (tre moi IO) -> loop tren cung /dev/gorgw-hddN
#   va bo dieu khien iocost cua kernel tren loop tren cung voi mo hinh HDD 7200 vong:
#   IO ngau nhien ~150 IOPS, IO tuan tu (sau khi kernel gop) re hon nhieu, bang thong ~180 MB/s.
#   iocost tinh chi phi sau khi gop request nen 64 KiB tuan tu cua BlueStore khong bi tinh nhu
#   64 lan seek (blkio iops cua docker tinh tung bio nen qua bi quan cho ghi tuan tu).
# 6 "NVMe" DB/WAL (RocksDB) cho 6 OSD HDD, giong cum that: file -> loop direct-io.
# 3 "NVMe" cho pool index: file -> loop direct-io, khong gioi han.
# Day van la mo phong gan dung: khong mo phong vi tri dau doc, vung trong/ngoai dia, cache cua o.
set -euo pipefail
DIR=${DISK_DIR:-/var/lib/go-rgw-disks}
HDD_SIZE=${HDD_SIZE:-60G}; NVME_SIZE=${NVME_SIZE:-20G}; DB_SIZE=${DB_SIZE:-8G}
HDD_READ_MS=${HDD_READ_MS:-4}; HDD_WRITE_MS=${HDD_WRITE_MS:-1}
RANDIOPS=${HDD_RANDIOPS:-150}; SEQIOPS=${HDD_SEQIOPS:-4000}; BPS=${HDD_BPS:-188743680}
cmd=${1:-up}
mkdir -p "$DIR"
loop_of() { losetup -j "$1" -O NAME -n | head -1; }
majmin() { lsblk -dno MAJ:MIN "$1" | tr -d ' '; }
if [ "$cmd" = down ]; then
  for i in 0 1 2 3 4 5; do
    t=$(readlink -f /dev/gorgw-hdd$i 2>/dev/null || true)
    [ -b "$t" ] && { echo "$(majmin $t) enable=0" > /sys/fs/cgroup/io.cost.qos || true; losetup -d "$t" || true; }
    rm -f /dev/gorgw-hdd$i
    dmsetup remove "gorgw-hdd$i-lat" 2>/dev/null || true
  done
  for i in 0 1 2 3 4 5; do t=$(readlink -f /dev/gorgw-db$i 2>/dev/null || true); [ -b "$t" ] && losetup -d "$t" || true; rm -f /dev/gorgw-db$i; done
  for i in 0 1 2; do t=$(readlink -f /dev/gorgw-nvme$i 2>/dev/null || true); [ -b "$t" ] && losetup -d "$t" || true; rm -f /dev/gorgw-nvme$i; done
  for f in "$DIR"/*.img; do l=$(loop_of "$f"); [ -n "$l" ] && losetup -d "$l" || true; done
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
  mm=$(majmin "$top")
  echo "$mm ctrl=user model=linear rbps=$BPS rseqiops=$SEQIOPS rrandiops=$RANDIOPS wbps=$BPS wseqiops=$SEQIOPS wrandiops=$RANDIOPS" > /sys/fs/cgroup/io.cost.model
  echo "$mm enable=1 ctrl=user rpct=0 rlat=0 wpct=0 wlat=0 min=100 max=100" > /sys/fs/cgroup/io.cost.qos
done
for i in 0 1 2 3 4 5; do
  f="$DIR/db$i.img"; [ -f "$f" ] || truncate -s "$DB_SIZE" "$f"
  l=$(loop_of "$f"); [ -n "$l" ] || l=$(losetup -f --show --direct-io=on "$f")
  ln -sfn "$l" "/dev/gorgw-db$i"
done
for i in 0 1 2; do
  f="$DIR/nvme$i.img"; [ -f "$f" ] || truncate -s "$NVME_SIZE" "$f"
  l=$(loop_of "$f"); [ -n "$l" ] || l=$(losetup -f --show --direct-io=on "$f")
  ln -sfn "$l" "/dev/gorgw-nvme$i"
done
for i in 0 1 2 3 4 5; do echo "hdd$i  /dev/gorgw-hdd$i -> $(readlink -f /dev/gorgw-hdd$i) $(grep "^$(majmin $(readlink -f /dev/gorgw-hdd$i)) " /sys/fs/cgroup/io.cost.qos | cut -d' ' -f2)"; done
for i in 0 1 2 3 4 5; do echo "db$i   /dev/gorgw-db$i -> $(readlink -f /dev/gorgw-db$i)"; done
for i in 0 1 2; do echo "nvme$i /dev/gorgw-nvme$i -> $(readlink -f /dev/gorgw-nvme$i)"; done
