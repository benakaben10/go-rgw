#!/bin/bash
# Vong 8: P2 xac nhan + thu flush_bytes 4 MiB (va 8 MiB o W5), xen ke cung phien. YAML duoc khoi phuc bang git checkout o cuoi.
cd "$(dirname "$0")/.."
trap 'git checkout deploy/dev/packgw.yaml; sudo docker compose restart -t 40 packgw >/dev/null 2>&1; echo fin > /var/tmp/r8-regress.done' EXIT
run() { echo "[$(date -u +%T)] >>> $*"; "$@" 2>&1 | grep -E '^\{"label"|DUNG|ABORT|may con|CANH BAO|NHIEU' | cut -c1-260; echo "[$(date -u +%T)] <<< rc=${PIPESTATUS[0]} df=$(df -BG --output=avail / | tail -1)"; [ -f /var/tmp/go-rgw-r8-raw/ABORT ] && exit 2; }
for r in 1 2; do for ld in ${RLOADS:-W5 W30 W2}; do
  git checkout deploy/dev/packgw.yaml; sudo docker compose restart -t 40 packgw >/dev/null 2>&1; sleep 25
  [ "$r$ld" = 1W5 ] && [ -n "$SKIP_FIRST" ] || P2_REPS=$r P2_LOADS=$ld P2_CFGS=RGW P2_TAG=p2c run bench/run-r8.sh p2
  KV="wal.flush_bytes=2097152" run bench/run-r8.sh kv
  P2_REPS=$r P2_LOADS=$ld P2_CFGS=S3 P2_TAG=p2c run bench/run-r8.sh p2
  KV="wal.flush_bytes=4194304" run bench/run-r8.sh kv
  P2_REPS=$r P2_LOADS=$ld P2_CFGS=S3 P2_TAG=p2m4 run bench/run-r8.sh p2
  if [[ " ${M8LOADS:-W5} " == *" $ld "* ]]; then KV="wal.flush_bytes=8388608" run bench/run-r8.sh kv; P2_REPS=$r P2_LOADS=$ld P2_CFGS=S3 P2_TAG=p2m8 run bench/run-r8.sh p2; fi
done; done
