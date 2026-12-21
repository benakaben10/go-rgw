#!/bin/bash
# Vong 4 (docs/REPORT-prodlike.md muc 16): che do ack: ssd. S3 = G3 (pack, spill 1, 16 lane) + bucket obj-*-ssd (ack: ssd);
# S0 = G0 (pack, spill 0, 4 lane) + ack: ssd. Nhip lay tu bench/results/r4-rates.env (= r3-rates.env + o 50%).
#   bench/run-r4.sh p4     80% cong suat RGW 5 phut: S3 bon tai, RGW (do lai) W2 va WMIX; roi o 80% cong suat G3 cu (W2, WMIX) cho S3
#   bench/run-r4.sh p2     vong kin 256 ket noi, 60 s, 3 lan, bon tai x {RGW, S3, S0} xen ke
#   bench/run-r4.sh p3     50% cong suat RGW, W2 va WMIX, S3 va RGW
#   bench/run-r4.sh g1     GET nguoi W2 cho S3 sau khi flush xong (32 ket noi, 60 s, 2 lan)
#   bench/run-r4.sh getnow PUT roi GET ngay (doc tu WAL) bang tools/waltest, in do tre
#   bench/run-r4.sh summary
# Moi o qua bench/run-tls-plan.sh (cong nhieu loadavg < 6). Sau moi o S*: do thoi gian flush not (flush_wait).
set -uo pipefail
cd "$(dirname "$0")/.."
export RAW=${RAW:-/var/tmp/go-rgw-r4-raw}; mkdir -p "$RAW"
export MINFREE=${MINFREE:-40} RECLAIM_BELOW=${RECLAIM_BELOW:-70}
CE="sudo docker exec go-rgw-ceph-1"; DC="sudo docker compose"
RATES=bench/results/r4-rates.env
declare -A SPILL=([G0]=0 [G3]=1) LANES=([G0]=4 [G3]=16) YAML=([S3]=G3 [S0]=G0)
log() { echo "[$(date -u +%T)] $*"; }
setcfg() { # G0|G3
  [ "$(cat $RAW/cfg 2>/dev/null)" = "$1" ] && return 0
  python3 -I - "pack" "${SPILL[$1]}" "${LANES[$1]}" <<'PY'
import re, sys
p = 'deploy/dev/packgw.yaml'; s = open(p).read()
s = re.sub(r'^  lane_policy: \S+', '  lane_policy: ' + sys.argv[1], s, flags=re.M)
s = re.sub(r'^  pack_spill_bytes: \d+', '  pack_spill_bytes: ' + sys.argv[2], s, flags=re.M)
s = re.sub(r'^  lanes: \d+', '  lanes: ' + sys.argv[3], s, flags=re.M)
open(p, 'w').write(s)
PY
  $DC restart -t 40 packgw >/dev/null 2>&1; sleep 25
  echo $1 > $RAW/cfg
  log "cau hinh $1: $(grep -E '^  (lane_policy|pack_spill_bytes|lanes|replica_align):' deploy/dev/packgw.yaml | tr -s ' ' | tr '\n' ' ')"
}
sysof() { [ $1 = RGW ] && echo rgw || echo gw; }
cell() { # $1 kind $2 cfg(RGW|S3|S0) $3 tai $4 hau to tag $5 doi so s3bench [$6 CELL_PURGE] [$7 CELL_PRE]
  local kind=$1 cfg=$2 ld=$3 sfx=$4 args=$5 sf=r3
  [ $cfg = RGW ] || { setcfg ${YAML[$cfg]}; sf=ssd; }
  local tag="$kind-$cfg-$ld$sfx"
  GWSFX=$sf PREFIX=r4-$kind SYSTEMS=$(sysof $cfg) CELL_TAG=$tag CELL_SYS=$(sysof $cfg) CELL_LOAD=$ld CELL_ARGS="$args" CELL_PURGE=${6:-1} CELL_PRE="${7:-}" \
    bench/run-tls-plan.sh cell || { log "run-tls-plan dung ma $?"; exit 2; }
}
rate() { python3 -I -c 'import sys; d=dict(l.strip().split("=") for l in open(sys.argv[1]) if "=" in l); print(d[sys.argv[2]])' $RATES $1; }
SETFLAGS=0
$CE ceph osd dump | grep -q '^flags.*noscrub' || { $CE ceph osd set noscrub >/dev/null; $CE ceph osd set nodeep-scrub >/dev/null; SETFLAGS=1; }
trap '[ $SETFLAGS = 1 ] && { $CE ceph osd unset noscrub >/dev/null; $CE ceph osd unset nodeep-scrub >/dev/null; }; true' EXIT
LOADS="W2 W5 W30 WMIX"
for step in "$@"; do
  log "######## $step"
  case $step in
    p4)
      for ld in $LOADS; do
        cell p4 S3 $ld -80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80) -interval 60s"
        [ $ld = W2 ] || [ $ld = WMIX ] && cell p4 RGW $ld -80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80) -interval 60s"
      done
      for ld in W2 WMIX; do cell p4x S3 $ld -g80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80g3) -interval 60s"; done ;;
    smoke) cell smoke S3 W2 -t "-c 64 -d 20s -rate 100 -interval 10s" ;;
    p3)
      for ld in W2 WMIX; do for cfg in S3 RGW; do cell p3 $cfg $ld -50 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_50) -interval 60s"; done; done ;;
    p2) for r in 1 2 3; do for ld in $LOADS; do for cfg in RGW S3 S0; do cell p2 $cfg $ld -r$r "-c 256 -d 60s"; done; done; done ;;
    g1)
      N=20000; ld=W2
      setcfg G3
      GWSFX=ssd PREFIX=r4-g1 SYSTEMS=gw INGEST_TAG=g1-S3-$ld INGEST_SYS=gw INGEST_LOAD=$ld INGEST_N=$N bench/run-tls-plan.sh ingest
      for r in 1 2; do
        cell g1 S3 $ld -r$r "-mode get -once -maxkeys $N -c 32 -d 60s -keys /tmp/g1-S3-$ld.keys" 0 dropcache
      done
      GWSFX=ssd PREFIX=r4-g1 bench/run-tls-plan.sh purge ;;
    getnow)
      setcfg G3
      $DC exec -T dev rm -f /tmp/ok-getnow
      $DC exec -T dev /tmp/waltest put -ok /tmp/ok-getnow -prefix gn -getnow -rate ${GN_RATE:-100} -n ${GN_N:-3000} -c 32 | tee $RAW/getnow.out
      sleep 10; $DC exec -T dev /tmp/waltest verify -ok /tmp/ok-getnow | tail -1 | tee -a $RAW/getnow.out
      GWSFX=ssd PREFIX=r4-getnow bench/run-tls-plan.sh purge ;;
    summary) python3 -I bench/r4-summary.py ;;
    *) log "buoc khong biet: $step" ;;
  esac
done
log "xong: $*"
