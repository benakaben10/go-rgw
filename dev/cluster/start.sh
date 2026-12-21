#!/bin/bash
# Cum Ceph 19.2.7 mot container cho dev/test. CLUSTER_PROFILE (giong disks.sh):
#   prodlike (mac dinh), giong cum prod (docs/REPORT-prodlike.md):
#     osd.0-5: 6 "HDD" gia lap (/dev/gorgw-hdd*), DB/WAL nam ngay tren HDD (khong co block.db rieng),
#       moi OSD HDD la mot host ao gorgw-h0..h5 nen pool du lieu dung failure domain host nhu prod
#       (EC 4+2 host can dung 6 host).
#     osd.6-8: 3 o nhanh class ssd o 3 host ao khac nhau (gorgw-h0..h2): pool index/meta, rule class ssd, failure domain host.
#     Cau hinh RGW/OSD cua prod (rgw_override_bucket_index_max_shards 257, lc/gc, objecter...). BlueStore mac dinh.
#   legacy: cum dev cu (DB/WAL tren /dev/gorgw-db*, class nvme, failure domain osd, cau hinh RGW mac dinh).
#   1 mon, 1 mgr, 1 RGW (HTTP :8000; 3 RGW TLS :443 chay o container rgw1..3, xem rgw-tls.sh). Lan dau: tao cum, pool, user. Cac lan sau: chi khoi dong lai daemon.
set -euo pipefail
PROFILE=${CLUSTER_PROFILE:-prodlike}
HDDS=(/dev/gorgw-hdd0 /dev/gorgw-hdd1 /dev/gorgw-hdd2 /dev/gorgw-hdd3 /dev/gorgw-hdd4 /dev/gorgw-hdd5)
NVMES=(/dev/gorgw-nvme0 /dev/gorgw-nvme1 /dev/gorgw-nvme2)
DBS=()
if [ "$PROFILE" = legacy ]; then
  DBS=(/dev/gorgw-db0 /dev/gorgw-db1 /dev/gorgw-db2 /dev/gorgw-db3 /dev/gorgw-db4 /dev/gorgw-db5)   # RocksDB DB/WAL tren NVMe
  FAST=nvme; FD=osd
else
  FAST=ssd; FD=host
fi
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
  local chooseleaf=0; [ "$FD" = host ] && chooseleaf=1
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
osd_crush_chooseleaf_type = $chooseleaf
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
CONF
  if [ "$PROFILE" = legacy ]; then
    for i in 0 1 2 3 4 5; do printf '[osd.%s]\nbluestore_debug_enforce_settings = hdd\nbluestore_block_db_path = /dev/gorgw-db%s\n' $i $i >> $CONF; done
    for i in 6 7 8; do printf '[osd.%s]\nbluestore_debug_enforce_settings = ssd\nosd_memory_target = 1073741824\n' $i >> $CONF; done
    cat >> $CONF <<CONF
[client.rgw.gw]
rgw_frontends = beast port=8000
rgw_enable_apis = s3, admin
rgw_thread_pool_size = 128
CONF
    return
  fi
  # prodlike: cau hinh OSD va RGW cua prod. BlueStore giu mac dinh (prefer_deferred 64K, min_alloc 4K, max_blob 64K).
  cat >> $CONF <<CONF
[osd]
osd_max_backfills = 6
osd_recovery_max_active = 4
osd_max_scrubs = 12
CONF
  # loop device bao rotational=0: ep BlueStore dung thong so hdd cho osd.0-5 (nhu HDD that), ssd cho osd.6-8.
  for i in 0 1 2 3 4 5; do printf '[osd.%s]\nbluestore_debug_enforce_settings = hdd\ncrush_location = root=default host=gorgw-h%s\n' $i $i >> $CONF; done
  for i in 6 7 8; do printf '[osd.%s]\nbluestore_debug_enforce_settings = ssd\nosd_memory_target = 1073741824\ncrush_location = root=default host=gorgw-h%s\n' $i $((i - 6)) >> $CONF; done
  cat >> $CONF <<CONF
[client]
# rgw_* cua prod de ca radosgw va radosgw-admin (lc process) dung cung gia tri (vd so shard lc).
rgw_obj_stripe_size = 8388608
rgw_override_bucket_index_max_shards = 257
rgw_lc_max_worker = 6
rgw_lc_max_wp_worker = 64
rgw_lc_max_objs = 10240
rgw_lifecycle_work_time = 14:00-23:59
rgw_gc_max_concurrent_io = 64
rgw_gc_max_objs = 1024
rgw_gc_obj_min_wait = 300
rgw_gc_processor_period = 1200
rgw_bucket_index_max_aio = 512
[client.rgw.gw]
rgw_frontends = beast port=8000
rgw_enable_apis = s3, admin
rgw_thread_pool_size = 4096
rgw_max_concurrent_requests = 20480
objecter_inflight_ops = 8192
objecter_inflight_op_bytes = 2147483648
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
    if [ "$i" -lt ${#DBS[@]} ]; then
      wipe "$(readlink -f "${DBS[$i]}")"   # block.db do mkfs tao theo bluestore_block_db_path
    fi
    ceph-authtool --create-keyring /var/lib/ceph/osd/ceph-$ID/keyring --name osd.$ID --add-key "$K" >/dev/null
    ceph-osd -i "$ID" --mkfs --osd-uuid "$U" > /var/log/ceph/mkfs-osd.$ID.log 2>&1 || { tail -20 /var/log/ceph/mkfs-osd.$ID.log; exit 1; }
    cls=hdd; [ "$i" -ge ${#HDDS[@]} ] && cls=$FAST
    ceph osd crush rm-device-class osd.$ID >/dev/null 2>&1 || true
    ceph osd crush set-device-class $cls osd.$ID >/dev/null
    ceph-osd -i "$ID"
  done
  log "tao pool: du lieu tren hdd (EC 4+2, replica 3), index tren $FAST, failure domain $FD"
  ceph osd crush rule create-replicated rep-hdd default $FD hdd
  ceph osd crush rule create-replicated rep-$FAST default $FD $FAST
  ceph osd erasure-code-profile set ec42 k=4 m=2 crush-failure-domain=$FD crush-device-class=hdd
  ceph osd pool create pack.data.ec42 32 32 erasure ec42 >/dev/null
  # EC 4+2 voi stripe_unit 64 KiB: object 100 KB nam tren 2-3 shard, GET p99 thap hon RGW (docs/RESULTS.md)
  ceph osd erasure-code-profile set ec42su64 k=4 m=2 crush-failure-domain=$FD crush-device-class=hdd stripe_unit=65536
  ceph osd pool create pack.data.ec42su64 32 32 erasure ec42su64 >/dev/null
  ceph osd pool create pack.data.rep3 32 32 replicated rep-hdd >/dev/null
  ceph osd pool create pack.index 32 32 replicated rep-$FAST >/dev/null
  for p in pack.data.ec42 pack.data.ec42su64 pack.data.rep3 pack.index; do ceph osd pool application enable $p packgw >/dev/null; done
  # Pool cua RGW tao truoc de dat dung loai o: du lieu tren hdd, index/meta tren o nhanh.
  # Placement mac dinh: EC 4+2 (stripe 4 KiB mac dinh); placement "rep3": replica 3 tren hdd (nhu pool du lieu RGW cua prod).
  ceph osd pool create default.rgw.buckets.data 32 32 erasure ec42 >/dev/null
  ceph osd pool create rgw.data.rep3 32 32 replicated rep-hdd >/dev/null
  for p in default.rgw.control default.rgw.meta default.rgw.log default.rgw.buckets.index default.rgw.buckets.non-ec; do
    ceph osd pool create $p 16 16 replicated rep-$FAST >/dev/null
  done
  for p in default.rgw.control default.rgw.meta default.rgw.log default.rgw.buckets.index default.rgw.buckets.non-ec default.rgw.buckets.data rgw.data.rep3; do
    ceph osd pool application enable $p rgw >/dev/null
  done
  ceph auth get-or-create client.packgw mon 'allow r' \
    osd 'allow rwx pool=pack.data.ec42, allow rwx pool=pack.data.rep3, allow rwx pool=pack.index, allow rwx pool=pack.data.ec42su64, allow rwx pool=pack.wal' \
    > /etc/ceph/ceph.client.packgw.keyring
  ceph auth get-or-create client.rgw.gw mon 'allow rw' osd 'allow rwx' > /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
  radosgw -n client.rgw.gw --keyring /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
  log "cho RGW san sang"; for _ in $(seq 1 120); do curl -sf -o /dev/null http://127.0.0.1:8000/ && break; sleep 1; done
  # Key co dinh, CHI dung cho moi truong dev.
  radosgw-admin user create --uid=packgw-reader --display-name="packgw admin reader" \
    --access-key=DEVPACKGWREADER00001 --secret=devpackgwreadersecret000000000000000001 >/dev/null
  radosgw-admin caps add --uid=packgw-reader --caps="users=read;buckets=read" >/dev/null
  radosgw-admin user create --uid=obj-owner --display-name="source owner" \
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
  for p in .rgw.root .mgr; do ceph osd pool set $p crush_rule rep-$FAST >/dev/null 2>&1 || true; done
  ceph osd pool set noautoscale >/dev/null 2>&1 || true   # pg_num co dinh: khong tach PG giua cac lan do
  touch /var/lib/ceph/.bootstrapped
else
  log "khoi dong lai cum co san"
  sed -i "s/^mon_host = .*/mon_host = $IP/" $CONF
  ceph-mon -i a; ceph-mgr -i x
  for d in /var/lib/ceph/osd/ceph-*; do ceph-osd -i "${d##*-}"; done
  radosgw -n client.rgw.gw --keyring /var/lib/ceph/radosgw/ceph-rgw.gw/keyring
fi

# Pool WAL cho che do ack: ssd (docs/DESIGN-rep3.md muc 11): replica 3 tren o nhanh, cung rule voi pack.index. Idempotent, chay ca khi cum da co.
if ! ceph osd pool ls | grep -qx pack.wal; then
  log "tao pool pack.wal (rule rep-$FAST)"
  ceph osd pool create pack.wal 32 32 replicated rep-$FAST >/dev/null
  ceph osd pool set pack.wal size 3 >/dev/null
  ceph osd pool set pack.wal min_size 2 >/dev/null
  ceph osd pool application enable pack.wal rados >/dev/null
  ceph osd pool set pack.wal pg_autoscale_mode off >/dev/null 2>&1 || true
fi
if ! ceph auth get client.packgw | grep -q 'pool=pack.wal'; then
  caps=$(ceph auth get client.packgw -f json | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["caps"]["osd"])')
  ceph auth caps client.packgw mon 'allow r' osd "$caps, allow rwx pool=pack.wal" >/dev/null
fi
# Xuat cau hinh cho client (ten mien noi bo cua compose).
mkdir -p $EXPORT
cp $CONF /etc/ceph/ceph.client.packgw.keyring /etc/ceph/ceph.client.admin.keyring $EXPORT/
# Keyring cho 3 RGW tu phuc vu TLS (container rgw1..3, dev/cluster/rgw-tls.sh). Tao neu chua co, cum cu cung co.
for n in 1 2 3; do
  ceph auth get-or-create client.rgw.rgw$n mon 'allow rw' osd 'allow rwx' > $EXPORT/ceph.client.rgw.rgw$n.keyring
done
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
