#!/bin/bash
# P2 W2 (256 ket noi, 60 s) cho mot cau hinh thu: bench/r7-p2.sh <nhan> "<khoa=gia tri ...>" [so lan (2)]
# Ap khoa len deploy/dev/packgw.yaml, do, roi checkout lai file va khoi dong lai gateway. Ket qua bench/results/r7-<nhan>.jsonl.
cd "$(dirname "$0")/.."
label=$1; kvs=$2; reps=${3:-2}
[ -n "$kvs" ] && KV="$kvs" bench/run-r7.sh kv
for r in $(seq 1 $reps); do
  DIAG_TAG=$label DIAG_LOADS=W2 DIAG_S=60 DIAG_C=256 DIAG_SFX=$r bench/run-r7.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-500
done
[ -n "$kvs" ] && { git checkout deploy/dev/packgw.yaml; sudo docker compose restart -t 40 packgw >/dev/null 2>&1; sleep 25; echo reset > /var/tmp/go-rgw-r7-raw/cfg; }
