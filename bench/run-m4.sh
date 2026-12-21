#!/bin/bash
# M4: PUT 100 KB va GET ngau nhien, gateway goi blob so voi RGW goc, tren cung cum (du lieu tren
# HDD gia lap, index tren NVMe), ca EC 4+2 va replica 3. Ca hai di qua cung HAProxy; 1 gateway
# so voi 1 RGW. Tai giu vua phai cho may dev: ~60 s moi lan PUT, 30 s moi lan GET.
set -euo pipefail
cd "$(dirname "$0")/.."
C=${C:-64}; GC=${GC:-32}; PD=${PD:-60s}; GD=${GD:-30s}; SIZE=${SIZE:-102400}
OUT=bench/results/m4.jsonl
DC="sudo docker compose"
$DC up -d --scale packgw=1 packgw haproxy >/dev/null
$DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench'
run() { $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 -json /src/$OUT "$@"; }
settle() { sleep 30; }
for pair in "gw-ec:obj-45d" "rgw-ec:rgw-ec" "gw-r3:obj-45d-r3" "rgw-r3:rgw-r3"; do
  label=${pair%%:*}; b=${pair#*:}
  echo "== $label ($b): PUT $SIZE byte, $C dong thoi, $PD"
  run -mode put -bucket "$b" -size "$SIZE" -c "$C" -d "$PD" -keys "/tmp/$label.keys" -label "$label"
  settle
  echo "== $label ($b): GET ngau nhien, $GC dong thoi, $GD"
  run -mode get -bucket "$b" -c "$GC" -d "$GD" -keys "/tmp/$label.keys" -label "$label"
  settle
done
