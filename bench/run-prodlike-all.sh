#!/bin/bash
# Chay lai moi kich ban benchmark tren cum dev gia lap prod (CLUSTER_PROFILE=prodlike, docs/REPORT-prodlike.md).
# Cach dung: bench/run-prodlike-all.sh [buoc...]   (mac dinh: tat ca theo thu tu duoi)
#   m4put getcold mix rgwcounts expiry gwcounts bigput sustained expirybig
# Truoc do: sudo dev/cluster/disks.sh up; make cluster-up; docker compose up -d packgw haproxy;
#   go run ./tools/devseed (trong container dev); bench/prodlike-fio.sh (truoc khi bat cum).
# Ket qua: bench/results/prodlike-*.jsonl|txt, bench/results/prodlike-rgwbench/*.json; perf dump tho o $RAW.
# Dung ngay (ma 2) khi HEALTH_ERR, OSD down hoac host con < 25 GB.
set -uo pipefail
source "$(dirname "$0")/prodlike-lib.sh"
M4=bench/results/prodlike-m4.jsonl
RB=bench/results/prodlike-rgwbench; mkdir -p $RB
EXP=bench/results/prodlike-expiry.txt
CNT=bench/results/prodlike-counts.txt
ROUNDS=${ROUNDS:-2}
TARGETS="gw-ec:obj-45d rgw-ec:rgw-ec gw-r3:obj-45d-r3s rgw-r3:rgw-r3"
scale() { $DC up -d --scale packgw=$1 packgw >/dev/null 2>&1; sleep 15; log "packgw x$1"; }

step_m4put() { # PUT 100 KB, c=64, 60 s; 1 gateway (nhu run-m4.sh), roi 3 gateway tren EC su64
  scale 1
  for r in $(seq 1 $ROUNDS); do for p in $TARGETS; do l=${p%%:*}; b=${p#*:}
    measure put-$l-r$r s3b -json /src/$M4 -mode put -bucket $b -size 102400 -c 64 -d 60s -keys /tmp/pl-$l-r$r.keys -label put-$l-r$r
  done; done
  scale 3
  for r in $(seq 1 $ROUNDS); do for p in gw3-ec:obj-45d rgw-ec:rgw-ec; do l=${p%%:*}; b=${p#*:}
    measure put3-$l-r$r s3b -json /src/$M4 -mode put -bucket $b -size 102400 -c 64 -d 60s -keys /tmp/pl-$l-x3-r$r.keys -label put3-$l-r$r
  done; done
}
step_getcold() { # GET nguoi: drop cache, 5000 key, moi key mot lan, 32 dong thoi, 3 gateway; 3 lan xen ke
  scale 3
  $DC exec -T dev sh -c 'for l in gw-ec rgw-ec gw-r3 rgw-r3; do cat /tmp/pl-$l-r*.keys > /tmp/pl-$l.keys; wc -l /tmp/pl-$l.keys; done'
  for rep in 1 2 3; do for p in $TARGETS; do l=${p%%:*}; b=${p#*:}
    dropcache
    measure cold-$l-$rep s3b -json /src/$M4 -mode get -once -maxkeys 5000 -bucket $b -c 32 -d 10m -keys /tmp/pl-$l.keys -label cold-$l-$rep
  done; done
}
mixyaml() { # $1 target-name $2 bucket $3 run
cat <<Y
name: prodlike-mix-$1-r$3
targets:
  - {name: $1, endpoint: "http://haproxy:8080", bucket: $2, access_key_env: RGW_ACCESS_KEY, secret_key_env: RGW_SECRET_KEY, create_bucket: false, cleanup: false}
workload: {key_pattern: "obj-{source}/{ts}/{rand}.bin", sources: 1000, size: {fixed: 102400}, verify: true}
preload: {objects: 1000, concurrency: 16}
phases:
  - {name: mixed-90-10, warmup: 10s, duration: 120s, concurrency: 64, mix: {put: 90, get: 10}}
safety: {max_error_rate: 0.05, min_ops: 200, max_concurrency: 64, max_phase_seconds: 1800, report_interval: 30s, request_timeout: 2m}
Y
}
step_mix() { # 90% PUT / 10% GET, c=64, 120 s, rgwbench; 3 gateway
  scale 3
  for r in $(seq 1 $ROUNDS); do for p in gw-ec:obj-45d-su rgw-r3:rgw-mix-r3 rgw-ec:rgw-mix-ec; do l=${p%%:*}; b=${p#*:}
    mixyaml $l $b $r > $RB/mix-$l-r$r.yaml
    measure mix-$l-r$r rgwb run -f /src/$RB/mix-$l-r$r.yaml -out /src/$RB
  done; done
}
step_rgwcounts() { # object RADOS va omap index cua RGW cho cac bucket da ghi (de quy ra moi 1 trieu object)
  for b in rgw-r3 rgw-ec; do
    sudo docker exec -i go-rgw-ceph-1 python3 - $b < bench/prodlike-rgwindex.py | tee -a $CNT
  done
}
lc_run() { # $1 bucket $2 data pool $3 size $4 n $5 tag
  local b=$1 pool=$2 size=$3 n=$4 tag=$5
  log "RGW: ghi $n object $size byte vao $b (c=64)" | tee -a $EXP
  s3b -mode put -bucket $b -size $size -c 64 -d 3h -n $n -label $tag-put -json /src/bench/results/prodlike-expiry.jsonl | tee -a $EXP
  local marker; marker=$($CE radosgw-admin bucket stats --bucket $b | python3 -c 'import json,sys; print(json.load(sys.stdin)["marker"])')
  cnt() { echo "data_objects=$($CE rados -p $pool ls | grep -c "^$marker" || true) s3_objects=$($CE radosgw-admin bucket stats --bucket $b | python3 -c 'import json,sys; print(json.load(sys.stdin)["usage"].get("rgw.main",{}).get("num_objects",0))')"; }
  echo "truoc: $(cnt)" | tee -a $EXP
  s3b -mode lc1 -bucket $b
  sleep 15
  lcloop() {
    touch $RAW/lc-started; t0=$(date +%s.%N); runs=0
    while :; do
      runs=$((runs+1))
      $CE radosgw-admin lc process --bucket $b --rgw-lc-debug-interval=10 >/dev/null 2>&1 || true
      left=$($CE radosgw-admin bucket stats --bucket $b | python3 -c 'import json,sys; print(json.load(sys.stdin)["usage"].get("rgw.main",{}).get("num_objects",0))')
      [ "$left" = 0 ] && break
      [ $runs -ge 200 ] && { echo "dung sau 200 lan, con $left object"; break; }
    done
    t1=$(date +%s.%N)
    echo "lifecycle RGW: $(python3 -c "print(round($t1-$t0,1))") s qua $runs lan lc process; sau: $(cnt)"
    echo "RESULT rgw bucket=$b pool=$pool size=$size n=$n expiry_s=$(python3 -c "print(round($t1-$t0,3))")"
  }
  measure $tag lcloop 2>&1 | tee -a $EXP
}
step_expiry() { # mot ngay 50.000 x 100 KB: job het han cua gateway vs lifecycle RGW (replica 3 nhu prod)
  $DC exec -T dev rm -f /tmp/go-expire
  echo "== $(date -u +%FT%TZ) gateway, EC 4+2 su64, 50000 x 100 KB" | tee -a $EXP
  measure exp-gw-100k $DC exec -T dev /tmp/expirybench -pool pack.data.ec42su64 -n 50000 -size 102400 -c 64 2>&1 | tee -a $EXP
  # anh huong len GET nguoi cua gateway (nhu run-expiry-impact.sh): 2 lan 40 s, lan 2 job bat dau sau 5 s
  echo "== anh huong job gateway len GET nguoi (obj-45d)" | tee -a $EXP
  ( $DC exec -T dev /tmp/expirybench -pool pack.data.ec42su64 -n 50000 -size 102400 -c 64 -wait /tmp/go-expire > $RAW/impact-gw.txt 2>&1 ) &
  local eb=$!
  until grep -q "ghi xong" $RAW/impact-gw.txt 2>/dev/null; do sleep 2; done; sleep 20
  dropcache; s3b -json /src/bench/results/prodlike-expiry-impact.jsonl -mode get -once -bucket obj-45d -c 32 -d 40s -keys /tmp/pl-gw-ec.keys -label gw-get-khong-job
  dropcache; ( sleep 5; $DC exec -T dev touch /tmp/go-expire ) &
  s3b -json /src/bench/results/prodlike-expiry-impact.jsonl -mode get -once -bucket obj-45d -c 32 -d 40s -keys /tmp/pl-gw-ec.keys -label gw-get-trong-luc-job
  wait $eb; cat $RAW/impact-gw.txt | tee -a $EXP
  echo "== $(date -u +%FT%TZ) RGW lifecycle, replica 3 (nhu prod), 50000 x 100 KB" | tee -a $EXP
  # GET nguoi rgw-r3 truoc va trong luc lifecycle chay (cung cum o HDD)
  dropcache; s3b -json /src/bench/results/prodlike-expiry-impact.jsonl -mode get -once -bucket rgw-r3 -c 32 -d 40s -keys /tmp/pl-rgw-r3.keys -label rgw-get-khong-lc
  rm -f $RAW/lc-started
  ( until [ -f $RAW/lc-started ]; do sleep 5; done; sleep 60; dropcache
    s3b -json /src/bench/results/prodlike-expiry-impact.jsonl -mode get -once -bucket rgw-r3 -c 32 -d 40s -keys /tmp/pl-rgw-r3.keys -label rgw-get-trong-luc-lc ) > $RAW/impact-rgw.txt 2>&1 &
  lc_run rgw-lc-r3 rgw.data.rep3 102400 50000 exp-rgw-r3-100k
  wait
}
step_gwcounts() { # so object RADOS + omap index cua gateway cho 200.000 object 100 KB (quy ra 1 trieu)
  scale 3
  PACKGW_RGW_ADMIN_SECRET_KEY=$(grep -o "PACKGW_RGW_ADMIN_SECRET_KEY: [a-z0-9]*" compose.yaml | awk "{print \$2}"); export PACKGW_RGW_ADMIN_SECRET_KEY   # key dev trong compose.yaml, chi truyen ten bien (khong in ra log)
  measure counts-gw-200k $DC exec -T -e PACKGW_RGW_ADMIN_SECRET_KEY dev go run ./tools/packbench -bucket obj-45d-su -n 200000 -min 102400 -max 102400 -c 64 -sample 5000 2>&1 | tee -a $CNT
  $DC exec -T dev /tmp/indexsize -bucket obj-45d-su -data pack.data.ec42su64 | tee -a $CNT
  $CEPH df | tee -a $CNT
}
gw_purge() { # $1 bucket $2 data pool: xoa du lieu benchmark cua bucket gateway (CHI dev): dung writer, xoa blob + index
  $DC restart packgw >/dev/null 2>&1; sleep 10
  $CE sh -c "rados -p $2 ls | grep '^blob\.$1\.' | xargs -r -P 16 -n 200 rados -p $2 rm; rados -p pack.index ls | grep -E '^(idx|sources)\.$1\.|^manifest\.$1\$' | xargs -r -P 16 -n 200 rados -p pack.index rm"
  log "da xoa du lieu $1"
}
rgw_purge() { # $1 bucket: xoa object (CHI dev) roi tao lai bucket
  $CE radosgw-admin bucket rm --bucket $1 --purge-objects --bypass-gc >/dev/null 2>&1 || true
  $DC exec -T dev go run ./tools/devseed >/dev/null; log "da xoa va tao lai $1"
}
bigyaml() { # $1 name $2 bucket $3 conc $4 duration $5 rate $6 phases
cat <<Y
name: $1
targets:
  - {name: t, endpoint: "http://haproxy:8080", bucket: $2, access_key_env: RGW_ACCESS_KEY, secret_key_env: RGW_SECRET_KEY, create_bucket: false, cleanup: false}
workload: {key_pattern: "obj-{source}/{ts}/{rand}.bin", sources: 1000, size: {min: 2000000, max: 4000000}, verify: false}
phases:
Y
for i in $(seq 1 $6); do echo "  - {name: p$i, duration: $4, concurrency: $3, rate: $5, mix: {put: 100}}"; done
echo "safety: {max_error_rate: 0.05, min_ops: 50, max_concurrency: 64, max_phase_seconds: 1800, report_interval: 60s, request_timeout: 5m}"
}
BIG="gw-ec:obj-big-su:pack.data.ec42su64 gw-r3:obj-big-r3:pack.data.rep3 rgw-r3:rgw-big-r3:- rgw-ec:rgw-big-ec:-"
# Loop tren cung khong chuyen discard: sau khi xoa, tra dia trong cho may khi con it (bench/prodlike-reclaim.sh)
maybe_reclaim() { local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); [ "$free" -ge ${RECLAIM_BELOW:-130} ] || bench/prodlike-reclaim.sh; }
purge_big() { local b=$1 pool=$2; if [ "$pool" = - ]; then rgw_purge $b; else gw_purge $b $pool; fi; maybe_reclaim; }
step_bigput() { # object 2-4 MB (deu), c=16 va c=64, 90 s; 3 gateway
  scale 3
  for r in $(seq 1 ${BIGROUNDS:-1}); do for c in 16 64; do for t in $BIG; do IFS=: read l b pool <<< "$t"
    bigyaml big-$l-c$c-r$r $b $c 90s 0 1 > $RB/big-$l-c$c-r$r.yaml
    measure big-$l-c$c-r$r rgwb run -f /src/$RB/big-$l-c$c-r$r.yaml -out /src/$RB
    purge_big $b $pool
  done; done; done
}
step_sustained() { # tai co dinh 50% va 80% MB/s toi da (c=64) trong 10 phut, 10 phase 60 s de thay theo phut
  scale 3
  for t in ${SUS_TARGETS:-gw-ec:obj-big-su:pack.data.ec42su64 rgw-r3:rgw-big-r3:-}; do IFS=: read l b pool <<< "$t"
    max=$(python3 bench/prodlike-maxmbs.py $RB big-$l-c64)   # MB/s toi da do o bigput
    for pct in ${SUS_PCTS:-50 80}; do
      rate=$(python3 -c "print(max(1, round($max*$pct/100/3.0, 2)))")   # op/s, object trung binh 3 MB
      log "sustained $l $pct%: max ${max} MB/s -> $rate op/s"
      bigyaml sus-$l-$pct $b 64 60s $rate 10 > $RB/sus-$l-$pct.yaml
      measure sus-$l-$pct rgwb run -f /src/$RB/sus-$l-$pct.yaml -out /src/$RB
      purge_big $b $pool
    done
  done
}
step_expirybig() { # het han voi object 3 MB, so luong nho (vua dia)
  local n=${NBIG:-5000}
  echo "== $(date -u +%FT%TZ) gateway, EC 4+2 su64, $n x 3 MB" | tee -a $EXP
  measure exp-gw-3m $DC exec -T dev /tmp/expirybench -pool pack.data.ec42su64 -n $n -size 3000000 -c 64 2>&1 | tee -a $EXP
  echo "== $(date -u +%FT%TZ) RGW lifecycle, replica 3, $n x 3 MB" | tee -a $EXP
  lc_run rgw-lcbig-r3 rgw.data.rep3 3000000 $n exp-rgw-r3-3m
  maybe_reclaim
}
build_tools
pgrep -f prodlike-costsampler.sh >/dev/null || { nohup bench/prodlike-costsampler.sh >/dev/null 2>&1 & }
STEPS=${*:-m4put getcold mix rgwcounts expiry gwcounts bigput sustained expirybig}
rm -f "$RAW/ABORT"
for s in $STEPS; do
  log "######## buoc $s"; step_$s || log "buoc $s tra ma loi"
  [ -f "$RAW/ABORT" ] && { log "DUNG: $(cat $RAW/ABORT)"; exit 2; }
done
log "xong: $STEPS"
