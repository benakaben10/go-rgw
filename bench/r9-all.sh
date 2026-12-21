#!/bin/bash
# Vong 9: o chan hoi quy cho ung vien release_smooth 4 s + max_pending 512 MiB (SC) so voi cau hinh vong 8 (S3) va RGW, xen ke cung phien.
#   bench/r9-all.sh p1|p2|p4|g2
cd "$(dirname "$0")/.."
for st in "$@"; do
  case $st in
    p1) P1_CFGS="RGW S3 SC" P1_REPS="1 2 3" P1_LOADS=W2 bench/run-r9.sh p1
        P1_CFGS="RGW S3 SC" P1_REPS="1 2" P1_LOADS="W5 WMIX" bench/run-r9.sh p1 ;;
    p2) P2_CFGS="S3 SC" P2_REPS="1 2 3" P2_LOADS=W2 bench/run-r9.sh p2
        P2_CFGS="S3 SC" P2_REPS="1 2" P2_LOADS=WMIX bench/run-r9.sh p2 ;;
    p4) P4_CFGS="S3 SC" P4_LOADS="W2 WMIX" bench/run-r9.sh p4 ;;
    g2) G2_CFGS="RGW S3 SC" G2_LOADS=W2 G2_REPS="1 2" bench/run-r9.sh g2 ;;
  esac
done
