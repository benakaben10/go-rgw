#!/bin/bash
# P2 W2 xen ke co so (flush_bytes 8 MiB) va ung vien (2 MiB), 60 s, N lan moi ben: bench/r7-p2alt.sh [N=3]
# Ket thuc o ung vien. Nhan p2eb-S3-W2-<i> (co so), p2ec-S3-W2-<i> (ung vien).
cd "$(dirname "$0")/.."
for i in $(seq 1 ${1:-3}); do
  for v in b c; do
    [ $v = b ] && fb=8388608 || fb=2097152
    KV="wal.flush_bytes=$fb" bench/run-r7.sh kv
    DIAG_TAG=p2e$v DIAG_LOADS=W2 DIAG_S=60 DIAG_C=256 DIAG_SFX=$i bench/run-r7.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-300
  done
done
echo fin > /var/tmp/r7-alt.done
