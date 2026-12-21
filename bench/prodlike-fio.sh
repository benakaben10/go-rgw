#!/bin/bash
# Kiem tra HDD gia lap (CLUSTER_PROFILE=prodlike) bang fio CHI DOC, giong phep do tren HDD prod.
# Chay tren host truoc khi bat cum (o chua co OSD) hoac khi cum dung yen. Khong chay tu cgroup goc
# (iocost khong gioi han cgroup goc): shell nguoi dung binh thuong la duoc.
set -euo pipefail
cd "$(dirname "$0")/.."
DEV=${DEV:-/dev/gorgw-hdd0}; RT=${RT:-30}
OUT=${OUT:-bench/results/prodlike-fio.txt}
run() { # name rw bs iodepth
  sudo fio --name="$1" --filename="$DEV" --readonly --direct=1 --ioengine=libaio --rw="$2" --bs="$3" --iodepth="$4" \
    --runtime="$RT" --time_based --group_reporting --output-format=json > /tmp/fio-$1.json
  python3 - "$1" /tmp/fio-$1.json <<'PY'
import json, sys
j = json.load(open(sys.argv[2]))['jobs'][0]['read']
cl = j['clat_ns']['percentile']
print(f"{sys.argv[1]:16} iops={j['iops']:7.1f} bw={j['bw']/1024:7.1f} MiB/s p50={cl['50.000000']/1e6:6.1f} ms p99={cl['99.000000']/1e6:6.1f} ms")
PY
}
{
  echo "== $(date -u +%FT%TZ) fio read-only tren $DEV -> $(readlink -f $DEV), ${RT}s moi phep"
  run randread4k-qd1 randread 4k 1
  run randread4k-qd16 randread 4k 16
  run randread64k-qd4 randread 64k 4
  run seqread1m-qd4 read 1m 4
} | tee -a "$OUT"
