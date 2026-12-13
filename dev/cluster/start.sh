#!/bin/bash
# Cum Ceph 19.2.7 mot container cho dev/test, gan voi cum that:
#   osd.0-5: du lieu tren 6 "HDD" gia lap (/dev/gorgw-hdd*, xem disks.sh), DB/WAL tren NVMe (/dev/gorgw-db*)
#   osd.6-8: pool index/manifest va index cua RGW tren 3 "NVMe" (/dev/gorgw-nvme*)
#   1 mon, 1 mgr, 1 RGW. Lan dau: tao cum, pool, user. Cac lan sau: chi khoi dong lai daemon.
set -euo pipefail
HDDS=(/dev/gorgw-hdd0 /dev/gorgw-hdd1 /dev/gorgw-hdd2 /dev/gorgw-hdd3 /dev/gorgw-hdd4 /dev/gorgw-hdd5)
DBS=(/dev/gorgw-db0 /dev/gorgw-db1 /dev/gorgw-db2 /dev/gorgw-db3 /dev/gorgw-db4 /dev/gorgw-db5)   # RocksDB DB/WAL tren NVMe
NVMES=(/dev/gorgw-nvme0 /dev/gorgw-nvme1 /dev/gorgw-nvme2)
for d in "${HDDS[@]}" "${DBS[@]}" "${NVMES[@]}"; do
  [ -b "$(readlink -f $d)" ] || { echo "[cluster] thieu $d: chay 'sudo dev/cluster/disks.sh up' tren host"; exit 1; }
done
IP=$(hostname -i | awk '{print $1}')
CONF=/etc/ceph/ceph.conf
EXPORT=/export                        # volume chia se cho container dev/gateway
log() { echo "[cluster] $*"; }
# BlueStore 19.x ghi nhan o 0, 1 GiB, 10 GiB, 100 GiB, 1000 GiB: xoa het truoc khi mkfs lai.
wipe() {
  local sz; sz=$(blockdev --getsize64 "$1")
  for off in 0 1 10 100 1000; do
    [ $((off * 1024)) -lt $((sz / 1048576)) ] || [ "$off" = 0 ] || continue
    dd if=/dev/zero of="$1" bs=1M count=1 seek=$((off * 1024)) oflag=direct status=none
  done
}

write_conf() {
  cat > $CONF <<CONF
[global]
fsid = $1
mon_host = $IP
public_network = ${IP%.*}.0/24
auth_cluster_required = cephx
auth_service_required = cephx
auth_client_required = cephx
osd_pool_default_size = 3
osd_pool_default_min_size = 2
osd_crush_chooseleaf_type = 0
mon_allow_pool_delete = true
mon_warn_on_pool_no_redundancy = false
mon_max_pg_per_osd = 500
osd_objectstore = bluestore
bluestore_block_create = false
osd_memory_target = 1610612736
osd_class_update_on_start = false
osd_mclock_skip_benchmark = true
osd_mclock_max_capacity_iops_hdd = 150
osd_mclock_max_capacity_iops_ssd = 20000
[osd.0]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db0
[osd.1]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db1
[osd.2]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db2
[osd.3]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db3
[osd.4]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db4
[osd.5]
bluestore_debug_enforce_settings = hdd
bluestore_block_db_path = /dev/gorgw-db5
[osd.6]
bluestore_debug_enforce_settings = ssd
osd_memory_target = 1073741824
[osd.7]
bluestore_debug_enforce_settings = ssd
osd_memory_target = 1073741824
[osd.8]
bluestore_debug_enforce_settings = ssd
osd_memory_target = 1073741824
log_to_file = true
log_file = /var/log/ceph/\$cluster-\$name.log
[client.rgw.gw]
rgw_frontends = beast port=8000
rgw_enable_apis = s3, admin
rgw_thread_pool_size = 128
CONF
}

if [ ! -f /var/lib/ceph/.bootstrapped ]; then
  log "khoi tao cum moi tai $IP"
  FSID=$(uuidgen); write_conf "$FSID"
  mkdir -p /var/lib/ceph/{mon/ceph-a,mgr/ceph-x,radosgw/ceph-rgw.gw} /var/log/ceph
  ceph-authtool --create-keyring /tmp/mon.keyring --gen-key -n mon. --cap mon 'allow *' >/dev/null
  ceph-authtool --create-keyring /etc/ceph/ceph.client.admin.keyring --gen-key -n client.admin \
    --cap mon 'allow *' --cap osd 'allow *' --cap mgr 'allow *' --cap mds 'allow *' >/dev/null
  ceph-authtool /tmp/mon.keyring --import-keyring /etc/ceph/ceph.client.admin.keyring >/dev/null
  monmaptool --create --add a "$IP" --fsid "$FSID" /tmp/monmap >/dev/null
  ceph-mon --mkfs -i a --monmap /tmp/monmap --keyring /tmp/mon.keyring
  ceph-mon -i a
  ceph auth get-or-create mgr.x mon 'allow profile mgr' osd 'allow *' mds 'allow *' > /var/lib/ceph/mgr/ceph-x/keyring
  ceph-mgr -i x
  DEVS=("${HDDS[@]}" "${NVMES[@]}")
  for i in "${!DEVS[@]}"; do
    dev=$(readlink -f "${DEVS[$i]}")
    wipe "$dev"   # xoa nhan bluestore cu
    U=$(uuidgen); K=$(ceph-authtool --gen-print-key)
    ID=$(echo "{\"cephx_secret\": \"$K\"}" | ceph osd new "$U" -i - -n client.admin)
    mkdir -p /var/lib/ceph/osd/ceph-$ID
    ln -sfn "${DEVS[$i]}" /var/lib/ceph/osd/ceph-$ID/block
    if [ "$i" -lt ${#HDDS[@]} ]; then
      wipe "$(readlink -f "${DBS[$i]}")"   # block.db do mkfs tao theo bluestore_block_db_path
    fi
    ceph-authtool --create-keyring /var/lib/ceph/osd/ceph-$ID/keyring --name osd.$ID --add-key "$K" >/dev/null
    ceph-osd -i "$ID" --mkfs --osd-uuid "$U" > /var/log/ceph/mkfs-osd.$ID.log 2>&1 || { tail -20 /var/log/ceph/mkfs-osd.$ID.log; exit 1; }
    cls=hdd; [ "$i" -ge ${#HDDS[@]} ] && cls=nvme
    ceph osd crush rm-device-class osd.$ID >/dev/null 2>&1 || true
    ceph osd crush set-device-class $cls osd.$ID >/dev/null
    ceph-osd -i "$ID"
  done
  log "tao pool: du lieu tren hdd (EC 4+2, replica 3), index tren nvme"
  ceph osd crush rule create-replicated rep-hdd default osd hdd
  ceph osd crush rule create-replicated rep-nvme default osd nvme
  ceph osd erasure-code-profile set ec42 k=4 m=2 crush-failure-domain=osd crush-device-class=hdd
  ceph osd pool create pack.data.ec42 32 32 erasure ec42 >/dev/null
  # EC 4+2 voi stripe_unit 64 KiB: object 100 KB nam tren 2-3 shard, GET p99 thap hon RGW (docs/RESULTS.md)
  ceph osd erasure-code-profile set ec42su64 k=4 m=2 crush-failure-domain=osd crush-device-class=hdd stripe_unit=65536
  ceph osd pool create pack.data.ec42su64 32 32 erasure ec42su64 >/dev/null
  ceph osd pool create pack.data.rep3 32 32 replicated rep-hdd >/dev/null
  ceph osd pool create pack.index 32 32 replicated rep-nvme >/dev/null
  for p in pack.data.ec42 pack.data.ec42su64 pack.data.rep3 pack.index; do ceph osd pool application enable $p packgw >/dev/null; done
  # Pool cua RGW tao truoc de dat dung loai o: du lieu tren hdd, index/meta tren nvme.
  ceph osd pool create default.rgw.buckets.data 32 32 erasure ec42 >/dev/null
  ceph osd pool create rgw.data.rep3 32 32 replicated rep-hdd >/dev/null
  for p in default.rgw.control default.rgw.meta default.rgw.log default.rgw.buckets.index default.rgw.buckets.non-ec; do
    ceph osd pool create $p 16 16 replicated rep-nvme >/dev/null
  done
  for p in default.rgw.control default.rgw.meta default.rgw.log default.rgw.buckets.index default.rgw.buckets.non-ec default.rgw.buckets.data rgw.data.rep3; do
    ceph osd pool application enable $p rgw >/dev/null
  done
  ceph auth get-or-create client.packgw mon 'allow r' \
    osd 'allow rwx pool=pack.data.ec42, allow rwx pool=pack.data.rep3, allow rwx pool=pack.index, allow rwx pool=pack.data.ec42su64' \
    > /etc/ceph/ceph.client.packgw.keyring
  ceph auth get-or-create client.rgw.gw mon 'allow rw' osd 'allow rwx' > /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
  radosgw -n client.rgw.gw --keyring /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
  log "cho RGW san sang"; for _ in $(seq 1 120); do curl -sf -o /dev/null http://127.0.0.1:8000/ && break; sleep 1; done
  # Key co dinh, CHI dung cho moi truong dev.
  radosgw-admin user create --uid=packgw-reader --display-name="packgw admin reader" \
    --access-key=DEVPACKGWREADER00001 --secret=devpackgwreadersecret000000000000000001 >/dev/null
  radosgw-admin caps add --uid=packgw-reader --caps="users=read;buckets=read" >/dev/null
  radosgw-admin user create --uid=cam-owner --display-name="camera owner" \
    --access-key=DEVCAMOWNER000000001 --secret=devcamownersecret00000000000000000000001 >/dev/null
  radosgw-admin user create --uid=other-user --display-name="other user" \
    --access-key=DEVOTHERUSER00000001 --secret=devotherusersecret0000000000000000000001 >/dev/null
  # Placement thu hai cho RGW: du lieu replica 3 tren hdd (bucket tao voi LocationConstraint ":rep3").
  radosgw-admin zonegroup placement add --rgw-zonegroup default --placement-id rep3 >/dev/null
  radosgw-admin zone placement add --rgw-zone default --placement-id rep3 --data-pool rgw.data.rep3 \
    --index-pool default.rgw.buckets.index --data-extra-pool default.rgw.buckets.non-ec >/dev/null
  pkill -x radosgw || true; while pgrep -x radosgw >/dev/null; do sleep 1; done
  radosgw -n client.rgw.gw --keyring /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
  for _ in $(seq 1 120); do curl -sf -o /dev/null http://127.0.0.1:8000/ && break; sleep 1; done
  for p in .rgw.root .mgr; do ceph osd pool set $p crush_rule rep-nvme >/dev/null 2>&1 || true; done
  touch /var/lib/ceph/.bootstrapped
else
  log "khoi dong lai cum co san"
  sed -i "s/^mon_host = .*/mon_host = $IP/" $CONF
  ceph-mon -i a; ceph-mgr -i x
  for d in /var/lib/ceph/osd/ceph-*; do ceph-osd -i "${d##*-}"; done
  radosgw -n client.rgw.gw --keyring /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
fi

# Xuat cau hinh cho client (ten mien noi bo cua compose).
mkdir -p $EXPORT
cp $CONF /etc/ceph/ceph.client.packgw.keyring /etc/ceph/ceph.client.admin.keyring $EXPORT/
chmod 644 $EXPORT/*
log "cho PG active+clean"
for _ in $(seq 1 180); do
  ceph pg stat 2>/dev/null | grep -qE '^[0-9]+ pgs: [0-9]+ active\+clean;' && break; sleep 2
done
ceph -s | sed -n 1,20p
touch /tmp/ready
log "san sang"
# Tien trinh chinh khong phu thuoc vao tail (tail -F tung thoat ma 1 lam dung ca cum).
tail -F /var/log/ceph/ceph-client.rgw.gw.log 2>/dev/null &
exec sleep infinity
