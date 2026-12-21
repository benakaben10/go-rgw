#!/bin/bash
# Vong 10 phan 3: lap cac o chua do voi cau hinh cuoi (SC = yaml da commit). Chay tuan tu; do dai o rut gon theo dia (host >= 65 GB sau o).
#   bench/r10-part3.sh [p3 p4 g1 l1b faults ...]
cd "$(dirname "$0")/.."
export RAW=/var/tmp/go-rgw-r10-raw
for st in "$@"; do
  echo "[$(date -u +%T)] ######## part3 $st"
  case $st in
    p3a) P4_S=180 P3_LOADS="W2 WMIX" P3_CFGS="SC RGW" bench/run-r10.sh p3 ;;
    p3b) P4_S=180 P3_LOADS="W5 W30" P3_CFGS="SC" bench/run-r10.sh p3 ;;
    p4b) P4_S=120 P4_LOADS="W5 W30" P4_CFGS="SC" bench/run-r10.sh p4 ;;
    g1)  G1_LOADS="${G1_LOADS:-W2 W5 W30}" bench/run-r10.sh g1all ;;
    l1b) LC_GIB=1.5 bench/run-r10.sh l1b; for t in RGW SC; do for l in W2 WMIX; do for r in 1 2; do python3 -I bench/r9-allocsum.py $RAW L1b-$t-$l-r$r; done; done; done > bench/results/r10-l1b-summary.txt 2>&1 ;;
    kill1) NEEDFREE=72 KILL_AT=15 DUR=22 bench/r10-faults.sh kill 1 ;;
    kill2) NEEDFREE=72 KILL_AT=15 DUR=22 bench/r10-faults.sh kill 2 ;;
    stop1) NEEDFREE=72 KILL_AT=15 DUR=22 STOP_DUR=22 bench/r10-faults.sh stop 1 ;;
    stop2) NEEDFREE=72 KILL_AT=15 DUR=22 STOP_DUR=22 bench/r10-faults.sh stop 2 ;;
    osdssd) NEEDFREE=72 KILL_AT=15 DUR=45 RATE=250 bench/r10-faults.sh osd 1 6 ;;
    osdhdd) NEEDFREE=72 KILL_AT=15 DUR=45 RATE=250 bench/r10-faults.sh osd 2 0 ;;
  esac
  [ -f $RAW/ABORT ] && { echo "ABORT: $(cat $RAW/ABORT)"; exit 2; }
done
echo "[$(date -u +%T)] part3 xong: $*"
