#!/bin/bash
# Thu pacing (vong 6): bench/r6-try.sh "<nhan>|<tai>|<ket noi>|<khoa=gia tri ...>" ...   moi o: S3 vong kin 60 s, lay mau 200 ms.
# Khoa duoc ap dung len cau hinh co so (BASE_KV), nhan ket qua o bench/results/r6-try.jsonl.
cd "$(dirname "$0")/.."
BASE_KV=${BASE_KV:-"wal.pace_soft_ratio=del wal.pace_max_delay=del"}
for spec in "$@"; do
  IFS='|' read -r label ld conns kvs <<<"$spec"
  KV="$BASE_KV $kvs" bench/run-r6.sh kv
  GWSAMPLE=1 GWSAMPLE_S=70 DIAG_TAG=$label DIAG_LOADS=$ld DIAG_S=60 DIAG_C=${conns:-64} bench/run-r6.sh diag 2>&1 | grep -E '^\{"label"|DUNG|ABORT' | python3 -I -c '
import sys,json
for l in sys.stdin:
    try: d=json.loads(l)
    except Exception: print(l.strip()); continue
    print(d["label"], "ops", round(d["ops_per_s"],1), "p50", round(d["p50_ms"]), "p99", round(d["p99_ms"]), "p999", round(d["p999_ms"]), "max", round(d["max_ms"]), "err", d["errors"], d["errors_503"])'
  python3 -I bench/r5-hist.py ${RAW:-/var/tmp/go-rgw-r6-raw} $label-S3-${ld:-W2}-x | grep -E "gate_wait|lane_wait" | sed "s/^/HIST $label /"
done
