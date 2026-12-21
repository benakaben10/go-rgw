#!/bin/bash
# GET nguoi: xoa cache cua moi OSD truoc moi lan, cung so key cho gateway va RGW, moi key doc
# dung mot lan (giong doc lai object cu). Dung lai file key cua bench/run-m4.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
K=${K:-5000}; GC=${GC:-32}
OUT=bench/results/m4-get-cold.jsonl
DC="sudo docker compose"
$DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench'
for pair in "gw-ec:obj-45d" "rgw-ec:rgw-ec" "gw-r3:obj-45d-r3" "rgw-r3:rgw-r3"; do
  label=${pair%%:*}; b=${pair#*:}
  sudo docker exec go-rgw-ceph-1 sh -c 'for i in 0 1 2 3 4 5 6 7 8; do ceph tell osd.$i cache drop >/dev/null; done'
  sleep 5
  echo "== $label ($b): GET nguoi $K key, $GC dong thoi"
  $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 -json /src/$OUT -mode get -once -maxkeys "$K" -bucket "$b" -c "$GC" -d 10m -keys "/tmp/$label.keys" -label "$label-cold"
done
