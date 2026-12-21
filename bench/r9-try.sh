#!/bin/bash
# Vong 9: thu cau hinh WAL o mot o P1 (S3, 64 ket noi vong kin, 60 s, lay mau metric 200 ms).
#   bench/r9-try.sh "<nhan>|<tai>|<ket noi>|<khoa=gia tri ...>" ...
# Khoa ap dung tren cau hinh co so BASE_KV (mac dinh: dua ve cau hinh khuyen nghi vong 8), ket qua o bench/results/r9-diag.jsonl.
cd "$(dirname "$0")/.."
BASE_KV=${BASE_KV:-"wal.release_smooth=del wal.flush_parallel=del wal.flush_max_bytes=33554432 wal.max_pending_bytes=268435456 wal.flush_bytes=2097152"}
for spec in "$@"; do
  IFS='|' read -r label ld conns kvs <<<"$spec"
  KV="$BASE_KV $kvs" bench/run-r9.sh kv
  GWSAMPLE=1 GWSAMPLE_S=70 DIAG_TAG=$label DIAG_LOADS=$ld DIAG_S=60 DIAG_X="-interval 10s" DIAG_C=${conns:-64} bench/run-r9.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | python3 -I -c '
import sys,json
for l in sys.stdin:
    try: d=json.loads(l)
    except Exception: print(l.strip()); continue
    print(d["label"], "ops", round(d["ops_per_s"],1), "p50", round(d["p50_ms"]), "p99", round(d["p99_ms"]), "p999", round(d["p999_ms"]), "max", round(d["max_ms"]), "err", d["errors"], d["errors_503"])'
  python3 -I bench/r5-hist.py ${RAW:-/var/tmp/go-rgw-r9-raw} $label-S3-${ld:-W2}-x | grep -E "gate_wait|flush_write"| sed "s/^/HIST $label /"
done
