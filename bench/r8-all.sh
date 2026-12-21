#!/bin/bash
# Vong 8: kiem hoi quy voi cau hinh vong 7 (tuan tu, khong chong). Log: /var/tmp/r8-all.log
cd "$(dirname "$0")/.."
run() { echo "[$(date -u +%T)] >>> $*"; "$@" 2>&1 | grep -E '^\{"label"|DUNG|ABORT|cau hinh|may con|CANH BAO|NHIEU|cong nhieu'| cut -c1-260; echo "[$(date -u +%T)] <<< rc=${PIPESTATUS[0]} df=$(df -BG --output=avail / | tail -1)"; }
export P4_S=300
case "${1:-all}" in
 all)
  P4_LOADS="W5 W30 WMIX" P4_CFGS=S3 run bench/run-r8.sh p4
  P4_S=180 P3_LOADS="W2 WMIX" P3_CFGS=S3 run bench/run-r8.sh p3
  P2_LOADS="W5 W30 WMIX W2" run bench/run-r8.sh p2
  P1_REPS="1 2" P1_LOADS="W2 WMIX" run bench/run-r8.sh p1
  run bench/run-r8.sh g1s
  run bench/run-r8.sh lcs
  run bench/run-r8.sh l2w
  ;;
esac
echo fin > /var/tmp/r8-all.done
