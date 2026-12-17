#!/bin/bash
# Do ghi dong bo qd1 4k tren nen gia lap. File thu o $D (mac dinh /var/lib/go-rgw-disks, cung ext4 /dev/vda1 voi cac *.img cua OSD). KHONG ghi len thiet bi OSD.
set -u
D=${D:-/var/lib/go-rgw-disks}; OUT=$1; RT=${RT:-20}
: > $OUT
run() { # name file/dev extra...
  n=$1; f=$2; shift 2
  echo "== $n ($f) $*" | tee -a $OUT
  fio --name=$n --filename=$f --direct=1 --ioengine=psync --rw=write --bs=4k --iodepth=1 --numjobs=1 --size=1g --runtime=$RT --time_based --group_reporting --output-format=json "$@" > /tmp/fio-$n.json
  python3 -I - /tmp/fio-$n.json <<'PY' | tee -a $OUT
import json,sys
j=json.load(open(sys.argv[1]))['jobs'][0]['write']
c=j['clat_ns']['percentile']; s=j.get('sync',{}).get('lat_ns',{})
sp=s.get('percentile',{}) if s else {}
print(f"  iops={j['iops']:.1f} write clat p50={c['50.000000']/1e6:.2f} p99={c['99.000000']/1e6:.2f} ms", end='')
if s: print(f"; fsync mean={s['mean']/1e6:.2f} p50={sp.get('50.000000',0)/1e6:.2f} p99={sp.get('99.000000',0)/1e6:.2f} ms", end='')
print()
PY
}
dd if=/dev/zero of=$D/fio-scratch.img bs=1M count=2048 status=none
# 1. file tren ext4 (nen cua moi thu)
run ext4-file-fsync1 $D/fio-scratch.img --fsync=1
run ext4-file-sync1 $D/fio-scratch.img --sync=1
# 2. loop direct-io tren file (giong nvmeN.img: SSD gia lap)
L1=$(losetup -f --show --direct-io=on $D/fio-scratch.img)
run ssdlike-loop-fsync1 $L1 --fsync=1
run ssdlike-loop-sync1 $L1 --sync=1
# 3. loop -> dm-delay 9 ms -> loop (giong gorgw-hddN, khong co iocost)
S=$(blockdev --getsz $L1)
dmsetup create fio-scratch-lat --table "0 $S delay $L1 0 9 $L1 0 9"
L2=$(losetup -f --show --direct-io=on /dev/mapper/fio-scratch-lat)
run hddlike-fsync1 $L2 --fsync=1
run hddlike-sync1 $L2 --sync=1
losetup -d $L2; dmsetup remove fio-scratch-lat; losetup -d $L1; rm -f $D/fio-scratch.img /tmp/fio-*.json
