#!/bin/bash
# Chan doan P2 ngan: bench/r5-diag.sh "<nhan>|<load>|<khoa=gia tri ...>" ...   (moi o: 256 ket noi, DIAG_S giay, S3 ack ssd)
# Cac khoa duoc ap dung tu cau hinh co so (BASE_KV) roi cua o; sau do tra lai.
cd "$(dirname "$0")/.."
BASE_KV=${BASE_KV:-"wal.max_pending_bytes=268435456 wal.flush_bytes=8388608 wal.flush_max_bytes=33554432 wal.flush_parallel=del wal.pending_wait=30s blob.no_prefetch=del"}
for spec in "$@"; do
  IFS='|' read -r label ld kvs <<<"$spec"
  bench/run-r5.sh kv >/dev/null 2>&1; KV="$BASE_KV $kvs" bench/run-r5.sh kv
  DIAG_TAG=$label DIAG_LOADS=$ld DIAG_S=${DIAG_S:-40} bench/run-r5.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | cut -c1-600
  python3 -I bench/r5-hist.py ${RAW:-/var/tmp/go-rgw-r5-raw} $label-S3-${ld:-W2}-x | sed "s/^/HIST $label /"
done
