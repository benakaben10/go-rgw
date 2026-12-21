#!/bin/bash
# Chuan bi cum Ceph co san de chay thu packgw. Chay tren node admin (co ceph.client.admin).
# Chi TAO MOI pool/profile/user cua packgw; khong sua pool hay cau hinh nao cua RGW dang chay.
# Chay lai nhieu lan van an toan: cai gi da co thi bo qua.
set -euo pipefail

# ---- Tham so (sua theo cum) ----
HDD_CLASS=${HDD_CLASS:-hdd}            # device class cua OSD HDD
INDEX_CLASS=${INDEX_CLASS:-ssd}        # device class cua OSD chua index (prod: ssd)
FAILURE_DOMAIN=${FAILURE_DOMAIN:-host} # 3 ban sao nam tren 3 host khac nhau
DATA_POOL=${DATA_POOL:-pack.test.data.rep3}
INDEX_POOL=${INDEX_POOL:-pack.test.index}
PG_DATA=${PG_DATA:-256}                # chi cho thu nghiem; tinh lai truoc khi chay that
PG_INDEX=${PG_INDEX:-32}               # pool index nho (~110 MiB/trieu object/ban sao); SSD prod da ~470 PG/OSD: 32 PG x 3 / 12 OSD = 8 PG/OSD
RGW_READER_UID=${RGW_READER_UID:-packgw-reader}
CLIENT=${CLIENT:-packgw}               # ten client RADOS (client.$CLIENT)
OUT=${OUT:-./packgw-ceph}              # noi xuat keyring cho gateway

ceph -s >/dev/null
mkdir -p "$OUT"; chmod 700 "$OUT"

# Rule CRUSH: index tren SSD/NVMe, replica 3.
ceph osd crush rule ls | grep -qx packgw-index-rep || \
  ceph osd crush rule create-replicated packgw-index-rep default "$FAILURE_DOMAIN" "$INDEX_CLASS"

# Rule CRUSH: du lieu (blob) tren HDD, replica 3 (giong pool du lieu RGW cua prod).
ceph osd crush rule ls | grep -qx packgw-data-rep || \
  ceph osd crush rule create-replicated packgw-data-rep default "$FAILURE_DOMAIN" "$HDD_CLASS"

ceph osd pool ls | grep -qx "$DATA_POOL" || {
  ceph osd pool create "$DATA_POOL" "$PG_DATA" "$PG_DATA" replicated packgw-data-rep
  ceph osd pool set "$DATA_POOL" size 3
  ceph osd pool set "$DATA_POOL" min_size 2
}
ceph osd pool ls | grep -qx "$INDEX_POOL" || \
  ceph osd pool create "$INDEX_POOL" "$PG_INDEX" "$PG_INDEX" replicated packgw-index-rep
for p in "$DATA_POOL" "$INDEX_POOL"; do ceph osd pool application enable "$p" packgw >/dev/null 2>&1 || true; done

# Client RADOS cua gateway: chi duoc vao hai pool tren.
ceph auth get-or-create "client.$CLIENT" mon 'allow r' \
  osd "allow rwx pool=$DATA_POOL, allow rwx pool=$INDEX_POOL" > "$OUT/ceph.client.$CLIENT.keyring"
ceph config generate-minimal-conf > "$OUT/ceph.conf"
chmod 600 "$OUT/ceph.client.$CLIENT.keyring"

# User doc cua RGW admin API (tra chu bucket va secret cua access key). Chi quyen doc.
if ! radosgw-admin user info --uid="$RGW_READER_UID" >/dev/null 2>&1; then
  radosgw-admin user create --uid="$RGW_READER_UID" --display-name="packgw admin reader" >/dev/null
fi
radosgw-admin caps add --uid="$RGW_READER_UID" --caps="users=read;buckets=read" >/dev/null
radosgw-admin user info --uid="$RGW_READER_UID" | python3 -c '
import json,sys; k=json.load(sys.stdin)["keys"][0]
open(sys.argv[1]+"/rgw-reader.env","w").write("PACKGW_RGW_ADMIN_ACCESS_KEY=%s\nPACKGW_RGW_ADMIN_SECRET_KEY=%s\n"%(k["access_key"],k["secret_key"]))' "$OUT"
chmod 600 "$OUT/rgw-reader.env"

echo "Xong. Pool: $DATA_POOL, $INDEX_POOL. File cho gateway nam o $OUT (giu bi mat: keyring va rgw-reader.env)."
ceph osd pool get "$DATA_POOL" crush_rule; ceph osd pool get "$DATA_POOL" size
