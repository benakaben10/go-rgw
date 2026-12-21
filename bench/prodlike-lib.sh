#!/bin/bash
# Ham dung chung cho bench/run-prodlike-*.sh (cum CLUSTER_PROFILE=prodlike). source file nay.
# Moi lan do: kiem tra an toan, chup bo dem truoc (perf dump osd.0-5, /sys/block cua HDD gia lap),
# lay mau "ceph osd perf" va /sys/block moi 5 s trong luc chay, nghi SETTLE s, chup lai, roi
# bench/prodlike-osd.py tinh delta va them mot dong vao bench/results/prodlike-osd.jsonl.
cd "$(dirname "${BASH_SOURCE[0]}")/.."
RAW=${RAW:-/var/tmp/go-rgw-prodlike-raw}; mkdir -p "$RAW"   # perf dump tho, khong commit
CE="sudo docker exec go-rgw-ceph-1"; CEPH="$CE ceph"; DC="sudo docker compose"
OSDJ=bench/results/prodlike-osd.jsonl
SETTLE=${SETTLE:-30}; MINFREE=${MINFREE:-25}
HDD=(); for i in 0 1 2 3 4 5; do HDD+=($(basename $(readlink -f /dev/gorgw-hdd$i))); done
FASTD=(); for i in 0 1 2; do FASTD+=($(basename $(readlink -f /dev/gorgw-nvme$i))); done
log() { echo "[$(date -u +%T)] $*"; }
# Cat log json docker cua cac container go-rgw-* khi > 200 MB (chi container go-rgw; log -debug cua gateway rat lon)
trunc_logs() {
  local n f
  for n in $(sudo docker ps --format '{{.Names}}' | grep '^go-rgw-'); do
    f=$(sudo docker inspect -f '{{.LogPath}}' $n 2>/dev/null) || continue
    [ -n "$f" ] && [ "$(sudo stat -c %s "$f" 2>/dev/null || echo 0)" -gt 209715200 ] && { sudo truncate -s 0 "$f"; echo "[$(date -u +%T)] cat log $n"; }
  done; true
}
check() {
  trunc_logs
  [ -f "$RAW/ABORT" ] && { log "ABORT (co file $RAW/ABORT)"; exit 2; }
  local h; h=$($CEPH health 2>&1); log "health: $h"
  case "$h" in HEALTH_ERR*) log "ABORT: HEALTH_ERR"; echo "$h" > "$RAW/ABORT"; exit 2;; esac
  local st; st=$($CEPH osd stat -f json)
  python3 -c "import json,sys;d=json.loads(sys.argv[1]);sys.exit(0 if d['num_up_osds']==d['num_osds'] else 1)" "$st" || { log "ABORT: OSD down: $st"; echo "OSD down" > "$RAW/ABORT"; exit 2; }
  local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); log "host free: ${free}G"
  [ "$free" -ge "$MINFREE" ] || { log "ABORT: host free < ${MINFREE}G"; echo "disk" > "$RAW/ABORT"; exit 2; }
}
blkstat() { for i in 0 1 2 3 4 5; do echo "hdd$i $(cat /sys/block/${HDD[$i]}/stat)"; done; for i in 0 1 2; do echo "fast$i $(cat /sys/block/${FASTD[$i]}/stat)"; done; }
snap() { # $1 tag
  for i in 0 1 2 3 4 5; do $CEPH tell osd.$i perf dump 2>/dev/null | python3 -c '
import json,sys; d=json.load(sys.stdin); b=d["bluestore"]; f=d["bluefs"]; o=d["osd"]
keep={k:b[k] for k in ("submitted_deferred_writes","submitted_deferred_write_bytes","write_big","write_big_bytes","write_big_deferred","write_small","write_small_bytes","txc_commit_lat","state_kv_commiting_lat","kv_sync_lat","kv_flush_lat") if k in b}
keep["bluefs_bytes_written_wal"]=f.get("bytes_written_wal",0); keep["bluefs_bytes_written_sst"]=f.get("bytes_written_sst",0)
keep["op_w_latency"]=o["op_w_latency"]; keep["op_r_latency"]=o["op_r_latency"]
print(json.dumps(keep))' > "$RAW/$1.osd$i.json"; done
  { echo "t $(date +%s.%N)"; blkstat; } > "$RAW/$1.blk"
}
sampler_start() { # $1 tag: osd perf + /sys/block moi 5 s
  ( while :; do echo "T $(date +%s.%N)"; blkstat; echo "P $($CEPH osd perf -f json 2>/dev/null | tr -d '\n')"; sleep 5; done ) > "$RAW/$1.samples" 2>/dev/null &
  SAMPLER=$!
}
sampler_stop() { kill $SAMPLER 2>/dev/null; wait $SAMPLER 2>/dev/null || true; }
# measure <tag> <lenh...>: chay lenh voi chup bo dem truoc/sau
measure() {
  local tag=$1; shift
  check
  snap "$tag.pre"; sampler_start "$tag"
  log "== $tag: $*"
  "$@" || log "lenh tra ma loi $?"
  sampler_stop
  log "-- nghi ${SETTLE}s"; sleep "$SETTLE"
  snap "$tag.post"
  python3 bench/prodlike-osd.py "$RAW" "$tag" >> $OSDJ && tail -1 $OSDJ
}
dropcache() { $CE sh -c 'for i in 0 1 2 3 4 5 6 7 8; do ceph tell osd.$i cache drop >/dev/null; done'; sleep 5; }
build_tools() {
  $DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench && go build -o /tmp/expirybench ./tools/expirybench && go build -o /tmp/indexsize ./tools/indexsize && go build -o /tmp/packbench ./tools/packbench'
  sudo docker cp ${RGWBENCH:-/home/ubuntu/Desktop/workspace/rgw-benchmark/bin/rgwbench} go-rgw-dev-1:/tmp/rgwbench
}
s3b() { $DC exec -T dev /tmp/s3bench -endpoint http://haproxy:8080 "$@"; }
# rgwbench trong container dev; key dev lay tu dev/cluster/start.sh (khong chep key ra file khac).
rgwb() {
  local ak sk; ak=$(grep -o 'access-key=DEVCAMOWNER[0-9A-Z]*' dev/cluster/start.sh | cut -d= -f2); sk=$(grep -o 'secret=devcamownersecret[0-9a-z]*' dev/cluster/start.sh | cut -d= -f2)
  $DC exec -T -e RGW_ACCESS_KEY="$ak" -e RGW_SECRET_KEY="$sk" -w /src dev /tmp/rgwbench "$@"
}
