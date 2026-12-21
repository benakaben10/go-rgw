#!/bin/bash
# M4 het han: xoa N object cua mot "ngay" bang job cua gateway so voi lifecycle cua RGW.
# Gateway: tools/expirybench (dong ho gia). RGW: rule 1 ngay + rgw_lc_debug_interval=10 (1 ngay = 10 s),
# chay "radosgw-admin lc process" va do thoi gian toi khi bucket rong.
set -euo pipefail
cd "$(dirname "$0")/.."
N=${N:-100000}; SIZE=${SIZE:-102400}
DC="sudo docker compose"; CE="sudo docker exec go-rgw-ceph-1"
OUT=bench/results/expiry.txt
$DC exec -T dev sh -c 'go build -o /tmp/expirybench ./tools/expirybench && go build -o /tmp/s3bench ./tools/s3bench && go run ./tools/devseed >/dev/null'
echo "== gateway, EC 4+2, $N object" | tee -a $OUT
$DC exec -T dev /tmp/expirybench -pool pack.data.ec42 -n "$N" -size "$SIZE" | tee -a $OUT
sleep 30
echo "== RGW, EC 4+2, $N object" | tee -a $OUT
$DC exec -T dev /tmp/s3bench -endpoint http://ceph:8000 -mode put -bucket rgw-lc-ec -size "$SIZE" -c 256 -d 2h -n "$N" -label rgw-lc-put | tee -a $OUT
marker=$($CE radosgw-admin bucket stats --bucket rgw-lc-ec | python3 -c 'import json,sys; print(json.load(sys.stdin)["marker"])')
cnt() { echo "data=$($CE rados -p default.rgw.buckets.data ls | grep -c "^$marker" || true) index_shards=$($CE rados -p default.rgw.buckets.index ls | grep -c "$marker" || true) objects=$($CE radosgw-admin bucket stats --bucket rgw-lc-ec | python3 -c 'import json,sys; print(json.load(sys.stdin)["usage"].get("rgw.main",{}).get("num_objects",0))')"; }
echo "truoc: $(cnt)" | tee -a $OUT
$DC exec -T dev /tmp/s3bench -endpoint http://ceph:8000 -mode lc1 -bucket rgw-lc-ec
sleep 15
t0=$(date +%s.%N); runs=0
while :; do
  runs=$((runs+1))
  $CE radosgw-admin lc process --bucket rgw-lc-ec --rgw-lc-debug-interval=10 >/dev/null 2>&1 || true
  left=$($CE radosgw-admin bucket stats --bucket rgw-lc-ec | python3 -c 'import json,sys; print(json.load(sys.stdin)["usage"].get("rgw.main",{}).get("num_objects",0))')
  [ "$left" = 0 ] && break
  [ $runs -ge 50 ] && { echo "dung sau 50 lan, con $left object"; break; }
done
t1=$(date +%s.%N)
echo "lifecycle RGW: $(python3 -c "print(round($t1-$t0,1))") s qua $runs lan lc process; sau: $(cnt)" | tee -a $OUT
echo "RESULT rgw pool=ec42 n=$N expiry_s=$(python3 -c "print(round($t1-$t0,3))")" | tee -a $OUT
