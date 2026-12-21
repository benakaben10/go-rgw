#!/bin/bash
# Anh huong cua job het han len GET cua client: ghi N object cu (khong tai), roi GET nguoi lien tuc
# 2 lan 40 s: lan 1 khong co job, lan 2 job het han bat dau sau 5 s. So p50/p99.
set -euo pipefail
cd "$(dirname "$0")/.."
N=${N:-50000}
DC="sudo docker compose"; OUT=bench/results/expiry-impact.jsonl
rm -f $OUT
$DC exec -T dev sh -c 'go build -o /tmp/expirybench ./tools/expirybench && go build -o /tmp/s3bench ./tools/s3bench; rm -f /tmp/go-expire'
$DC exec -T dev /tmp/expirybench -n "$N" -wait /tmp/go-expire > bench/results/expiry-impact.txt 2>&1 &
EB=$!
until grep -q "ghi xong" bench/results/expiry-impact.txt; do sleep 2; done
sleep 20
get() { $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 -json /src/$OUT -mode get -once -bucket obj-45d -c 32 -d 40s -keys /tmp/gw-ec.keys -label "$1"; }
sudo docker exec go-rgw-ceph-1 sh -c 'for i in 0 1 2 3 4 5 6 7 8; do ceph tell osd.$i cache drop >/dev/null; done'
get get-khong-job >/dev/null
sudo docker exec go-rgw-ceph-1 sh -c 'for i in 0 1 2 3 4 5 6 7 8; do ceph tell osd.$i cache drop >/dev/null; done'
( sleep 5; $DC exec -T dev touch /tmp/go-expire ) &
get get-trong-luc-job >/dev/null
wait $EB
cat bench/results/expiry-impact.txt
python3 bench/summary.py $OUT
