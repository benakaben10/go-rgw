#!/bin/bash
# Phep do bo sung sau bench/run-prodlike-all.sh:
#   rgwshards: RGW EC 4+2, bucket 11 shard index (mac dinh cua RGW 19.x, nhu cum dev cu) so voi 257 (prod), PUT 100 KB c=64 60 s
#   expiryec: lifecycle RGW tren EC 4+2 (50.000 x 100 KB) de so voi so do cu (cum cu do tren EC)
#   gwcounts: packbench 200.000 x 100 KB vao cam-45d-su roi tools/indexsize (object RADOS + omap index cua gateway)
#   getsu4k: gateway tren pool EC 4+2 stripe 4 KiB (pack.data.ec42, bucket cam-45d-trust): PUT 100 KB 60 s roi GET nguoi 3 lan
#     (so voi su64: GET nguoi su64 doc ca stripe 256 KiB)
#   m4put3: them mot lan PUT 100 KB cho 4 target (co so do iocost busy %, xem bench/prodlike-costsampler.sh)
set -uo pipefail
source "$(dirname "$0")/prodlike-lib.sh"
M4=bench/results/prodlike-m4.jsonl
scale() { $DC up -d --scale packgw=$1 packgw >/dev/null 2>&1; sleep 15; log "packgw x$1"; }
step_rgwshards() {
  $DC exec -T dev go run ./tools/devseed >/dev/null
  $CE radosgw-admin bucket reshard --bucket rgw-ec-s11 --num-shards 11 --yes-i-really-mean-it >/dev/null 2>&1 || true
  $CE radosgw-admin bucket stats --bucket rgw-ec-s11 | grep -E '"num_shards"' | tee -a bench/results/prodlike-counts.txt
  for r in 1 2; do
    measure put-rgw-ec-s11-r$r s3b -json /src/$M4 -mode put -bucket rgw-ec-s11 -size 102400 -c 64 -d 60s -label put-rgw-ec-s11-r$r
    measure put-rgw-ec-r$((r+3)) s3b -json /src/$M4 -mode put -bucket rgw-ec -size 102400 -c 64 -d 60s -label put-rgw-ec-r$((r+3))
  done
}
EXP=bench/results/prodlike-expiry.txt
eval "$(sed -n '/^lc_run()/,/^}/p' bench/run-prodlike-all.sh)"
step_expiryec() {
  echo "== $(date -u +%FT%TZ) RGW lifecycle, EC 4+2, 50000 x 100 KB" | tee -a $EXP
  lc_run rgw-lc-ec default.rgw.buckets.data 102400 50000 exp-rgw-ec-100k
}
CNT=bench/results/prodlike-counts.txt
step_gwcounts() {
  PACKGW_RGW_ADMIN_SECRET_KEY=$(grep -o "PACKGW_RGW_ADMIN_SECRET_KEY: [a-z0-9]*" compose.yaml | awk "{print \$2}"); export PACKGW_RGW_ADMIN_SECRET_KEY   # key dev trong compose.yaml, chi truyen ten bien (khong in ra log)
  measure counts-gw-200k $DC exec -T -e PACKGW_RGW_ADMIN_SECRET_KEY dev go run ./tools/packbench -bucket cam-45d-su -n 200000 -min 102400 -max 102400 -c 64 -sample 5000 2>&1 | tee -a $CNT
  $DC exec -T dev /tmp/indexsize -bucket cam-45d-su -data pack.data.ec42su64 | tee -a $CNT
  $CEPH df | tee -a $CNT
}
step_getsu4k() {
  scale 1
  measure put-gw-ec4k-r1 s3b -json /src/$M4 -mode put -bucket cam-45d-trust -size 102400 -c 64 -d 60s -keys /tmp/pl-gw-ec4k.keys -label put-gw-ec4k-r1
  scale 3
  for rep in 1 2 3; do
    dropcache
    measure cold-gw-ec4k-$rep s3b -json /src/$M4 -mode get -once -maxkeys 5000 -bucket cam-45d-trust -c 32 -d 10m -keys /tmp/pl-gw-ec4k.keys -label cold-gw-ec4k-$rep
  done
}
step_m4put3() {
  scale 1
  for p in gw-ec:cam-45d rgw-ec:rgw-ec gw-r3:cam-45d-r3s rgw-r3:rgw-r3; do l=${p%%:*}; b=${p#*:}
    measure put-$l-r3 s3b -json /src/$M4 -mode put -bucket $b -size 102400 -c 64 -d 60s -label put-$l-r3
  done
  scale 3
}
pgrep -f prodlike-costsampler.sh >/dev/null || { nohup bench/prodlike-costsampler.sh >/dev/null 2>&1 & }
$DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench && go build -o /tmp/indexsize ./tools/indexsize'
s3b() { $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 "$@"; }
rm -f "$RAW/ABORT"
for s in ${*:-m4put3 rgwshards getsu4k expiryec gwcounts}; do log "######## buoc $s"; step_$s; [ -f "$RAW/ABORT" ] && { log "DUNG"; exit 2; }; done
log "xong extra"
