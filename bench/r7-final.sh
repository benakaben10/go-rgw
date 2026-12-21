#!/bin/bash
# Kiem nghiem cau hinh giu (vong 7), yaml da co wal.flush_bytes moi. Cac o chay tuan tu:
#  g2w2   G2 W2 5 phut x2, S3 va RGW xen ke       g2mix  G2 WMIX 5 phut x2 (S3)
#  p4w2   P4 W2 80% 5 phut, S3 va RGW (HDD IO/object, %ban)       p2w2  P2 W2 256 ket noi 60 s x2 (S3)
cd "$(dirname "$0")/.."
export GWSAMPLE=1 GWSAMPLE_S=330 P4_S=300
for step in "$@"; do
  case $step in
    g2w2)  G2_REPS="1 2" G2_LOADS=W2 G2_CFGS="S3 RGW" bench/run-r7.sh g2 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-300 ;;
    g2mix) G2_REPS="1 2" G2_LOADS=WMIX G2_CFGS="S3" bench/run-r7.sh g2 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-300 ;;
    p4w2)  bench/run-r7.sh base 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-300 ;;
    p2w2)  for r in 1 2; do DIAG_TAG=p2c DIAG_LOADS=W2 DIAG_S=60 DIAG_C=256 DIAG_SFX=$r bench/run-r7.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-300; done ;;
  esac
done
echo fin > /var/tmp/r7-final.done
