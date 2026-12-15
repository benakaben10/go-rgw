#!/bin/bash
# Usage: bench/run-deferred-threshold.sh, then python3 bench/deferred-threshold.py $RAW bench/results/deferred-threshold.jsonl
# Always restores the default (ceph config rm) on exit.
# Deferred-threshold benchmark: A (64 KiB default) vs B (1 MiB), gateway cam-45d vs RGW rgw-ec.
set -uo pipefail
cd "$(dirname "$0")/.."
RAW=${RAW:-/tmp/deferred-threshold-raw}; mkdir -p $RAW   # perf dumps + block stats, not committed
OUT=bench/results/deferred-threshold.jsonl
CEPH="sudo docker exec go-rgw-ceph-1 ceph"
DC="sudo docker compose"
HDD=(); DB=()
for i in 0 1 2 3 4 5; do HDD+=($(basename $(readlink -f /dev/gorgw-hdd$i))); DB+=($(basename $(readlink -f /dev/gorgw-db$i))); done
restore() {
  echo "== restore: ceph config rm osd bluestore_prefer_deferred_size_hdd"
  $CEPH config rm osd bluestore_prefer_deferred_size_hdd
  waitval 65536 && echo "restore OK" || echo "RESTORE NOT CONFIRMED"
}
waitval() { # wait up to ~60 s for osd.0-5 to report value $1 (config propagates asynchronously)
  for t in $(seq 1 30); do
    local all=1 line=""
    for i in 0 1 2 3 4 5; do v=$($CEPH config show osd.$i bluestore_prefer_deferred_size_hdd); line="$line osd.$i=$v"; [ "$v" = "$1" ] || all=0; done
    [ $all = 1 ] && { echo "applied after ${t} check(s):$line"; return 0; }
    sleep 2
  done
  echo "timeout:$line"; return 1
}
trap restore EXIT
check() {
  local h; h=$($CEPH health); echo "health: $h"
  case "$h" in HEALTH_ERR*) echo "ABORT: HEALTH_ERR"; exit 1;; esac
  local st; st=$($CEPH osd stat -f json); python3 -c "import json,sys;d=json.loads(sys.argv[1]);sys.exit(0 if d['num_up_osds']==d['num_osds'] else 1)" "$st" || { echo "ABORT: OSD down: $st"; exit 1; }
  local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); echo "free: ${free}G"
  [ "$free" -ge 30 ] || { echo "ABORT: disk < 30G"; exit 1; }
}
setmode() {
  if [ "$1" = B ]; then $CEPH config set osd bluestore_prefer_deferred_size_hdd 1048576; else $CEPH config rm osd bluestore_prefer_deferred_size_hdd; fi
  local want=65536; [ "$1" = B ] && want=1048576
  waitval $want || { echo "ABORT: not applied"; exit 1; }
}
snap() { # $1 = tag
  for i in 0 1 2 3 4 5; do $CEPH tell osd.$i perf dump > $RAW/$1.osd$i.json; done
  { for i in 0 1 2 3 4 5; do echo "hdd$i $(cat /sys/block/${HDD[$i]}/stat)"; echo "db$i $(cat /sys/block/${DB[$i]}/stat)"; done; } > $RAW/$1.blk
}
$DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench' || exit 1
check
for round in 1 2; do
  for mode in A B; do
    setmode $mode
    for pair in "gw-ec:cam-45d" "rgw-ec:rgw-ec"; do
      label=${pair%%:*}; b=${pair#*:}; tag="r$round-$mode-$label"
      echo "== $(date +%T) $tag ($b)"
      check
      snap $tag.pre
      ( while :; do echo "$(date +%s) $($CEPH osd perf -f json)"; sleep 5; done ) > $RAW/$tag.osdperf &
      sp=$!
      $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 -json /src/$OUT -mode put -bucket "$b" -size 102400 -c 64 -d 60s -keys "/tmp/dt-$tag.keys" -label "$tag"
      kill $sp; wait $sp 2>/dev/null
      echo "-- settle 30s"; sleep 30
      $CEPH -s | grep -E 'health|io:|client|recovery' || true
      snap $tag.post   # after settle so the deferred-queue drain to HDD is counted
    done
  done
done
echo "== done $(date +%T)"
