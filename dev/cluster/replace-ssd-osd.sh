#!/bin/bash
# Thay MOT OSD ssd (6, 7 hoac 8) cua cum dang chay bang OSD moi cung id tren file trong tmpfs (RAM). Chay tren host bang sudo.
#   sudo dev/cluster/replace-ssd-osd.sh <6|7|8>
# Cac buoc: dung OSD, `ceph osd destroy` (giu id, class, vi tri CRUSH), dung lai /dev/gorgw-nvmeN tren file tmpfs,
# xoa nhan BlueStore, `ceph osd new` cung id, mkfs, khoi dong. Pool index/meta la replica 3 tren 3 OSD ssd nen sau khi chay
# phai cho `ceph pg stat` ve active+clean (backfill tu hai ban con lai) roi moi thay OSD ke tiep.
# Khong doi tham so OSD/BlueStore nao (ceph.conf giu nguyen). Kich thuoc: NVME_SIZE (mac dinh 5G), thu muc RAM_DIR.
set -euo pipefail
ID=${1:?dung: $0 <6|7|8>}; N=$((ID - 6)); [ $N -ge 0 ] && [ $N -le 2 ] || { echo "id phai la 6, 7 hoac 8"; exit 1; }
RAM_DIR=${RAM_DIR:-/var/lib/go-rgw-disks-ram}; SIZE=${NVME_SIZE:-5G}; C=${CEPH_CONTAINER:-go-rgw-ceph-1}
CE="docker exec $C"
f="$RAM_DIR/nvme$N.img"
mountpoint -q "$RAM_DIR" || { echo "$RAM_DIR chua la tmpfs (dev/cluster/disks.sh up voi NVME_BACKING=ram)"; exit 1; }
UUID_OLD=$($CE cat /var/lib/ceph/osd/ceph-$ID/fsid)
echo "[osd.$ID] dung va huy (giu id)"
$CE ceph osd ok-to-stop $ID >/dev/null
$CE sh -c "pkill -f 'ceph-osd -i $ID\$' || true; while pgrep -f 'ceph-osd -i $ID\$' >/dev/null; do sleep 1; done"
$CE ceph osd destroy $ID --yes-i-really-mean-it
old=$(readlink -f /dev/gorgw-nvme$N); rm -f /dev/gorgw-nvme$N
[ -b "$old" ] && losetup -d "$old" || true
rm -f "$f"; truncate -s "$SIZE" "$f"
l=$(losetup -f --show --direct-io=on "$f"); ln -sfn "$l" /dev/gorgw-nvme$N
echo "[osd.$ID] /dev/gorgw-nvme$N -> $l ($f, $SIZE)"
$CE sh -c "
set -e
dev=\$(readlink -f /dev/gorgw-nvme$N)
for off in 0 1; do dd if=/dev/zero of=\$dev bs=1M count=1 seek=\$((off*1024)) oflag=direct status=none; done
rm -rf /var/lib/ceph/osd/ceph-$ID; mkdir -p /var/lib/ceph/osd/ceph-$ID
U=\$(uuidgen); K=\$(ceph-authtool --gen-print-key)
echo \"{\\\"cephx_secret\\\": \\\"\$K\\\"}\" | ceph osd new \$U $ID -i - >/dev/null
ln -sfn /dev/gorgw-nvme$N /var/lib/ceph/osd/ceph-$ID/block
ceph-authtool --create-keyring /var/lib/ceph/osd/ceph-$ID/keyring --name osd.$ID --add-key \$K >/dev/null
ceph-osd -i $ID --mkfs --osd-uuid \$U > /var/log/ceph/mkfs-osd.$ID.log 2>&1 || { tail -20 /var/log/ceph/mkfs-osd.$ID.log; exit 1; }
ceph-osd -i $ID
"
echo "[osd.$ID] da khoi dong; cho backfill: ceph pg stat -> active+clean"
