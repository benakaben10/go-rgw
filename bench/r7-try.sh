#!/bin/bash
# Thu GET p99 G2 (vong 7): bench/r7-try.sh "<nhan>|<tai>|<he: S3 RGW>|<khoa=gia tri ...>" ...
# Moi o: nap san, G2 (PUT nhip P4 + 10% GET) P4_S giay (180), lay mau 200 ms. Khoa ap len deploy/dev/packgw.yaml,
# cuoi cung checkout lai file (cau hinh da commit). Ket qua bench/results/r7-<nhan>.jsonl (nhan <nhan>-<he>-<tai>-r1).
cd "$(dirname "$0")/.."
P4_S=${P4_S:-180}; export P4_S GWSAMPLE=1 GWSAMPLE_S=$((P4_S+25))
for spec in "$@"; do
  IFS='|' read -r label ld cfg kvs <<<"$spec"
  [ -n "$kvs" ] && KV="$kvs" bench/run-r7.sh kv
  G2_TAG=$label G2_REPS=${REP:-1} G2_LOADS=${ld:-W2} G2_CFGS=${cfg:-S3} bench/run-r7.sh g2 2>&1 | grep -E '^\{"label"|DUNG|ABORT|ingest' | cut -c1-600
  [ "${cfg:-S3}" = S3 ] && python3 -I bench/r5-hist.py /var/tmp/go-rgw-r7-raw $label-${cfg:-S3}-${ld:-W2}-r${REP:-1} | grep -E "get_|flush_write|wal_write"
  [ "${cfg:-S3}" = S3 ] && python3 -I bench/r7-diag.py /var/tmp/go-rgw-r7-raw/$label-S3-${ld:-W2}-r${REP:-1}.gws
  [ -n "$kvs" ] && { git checkout deploy/dev/packgw.yaml; sudo docker compose restart -t 40 packgw >/dev/null 2>&1; sleep 25; echo reset > /var/tmp/go-rgw-r7-raw/cfg; }
done
