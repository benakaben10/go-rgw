#!/bin/bash
# Vong 3 (docs/REPORT-prodlike.md muc 15): cong suat toi da sach, nhip co dinh 80%, GET nguoi, het han.
#   bench/run-r3.sh p2     P2: vong kin 256 ket noi, 60 s, 3 lan, W2 W5 W30 WMIX x {RGW, G3, G0}, xen ke (RGW, G3, G0, RGW, ...)
#   bench/run-r3.sh p1     P1: 64 ket noi, 60 s, 1 lan moi o
#   bench/run-r3.sh rates  tinh nhip tu p2 -> bench/results/r3-rates.env
#   bench/run-r3.sh p4     nhip 80% cong suat toi da RGW (trung vi p2), 10 phut: G3+RGW 4 tai, G0 chi W2 va WMIX;
#                          roi o 80% cong suat G3 (neu cao hon RGW) cho G3 va RGW o W2 va WMIX, 5 phut
#   bench/run-r3.sh g1     GET nguoi 32 ket noi, 60 s, 2 lan, W2 W5 W30, G3 so voi RGW (nap du lieu truoc, xoa cache OSD moi lan)
#   bench/run-r3.sh lc     L1 (cum ranh) va L2 (cung PUT nhip 80%) cho W2 va WMIX, gateway (G3) va RGW
#   bench/run-r3.sh summary
# Moi o qua bench/run-tls-plan.sh (cong nhieu: loadavg 1 phut < 6 truoc moi o, toi da 30 phut; xem gate()).
# Gateway G3 = pack, pack_spill_bytes 1, lanes 16, replica_align 4096, dedupe check. G0 = pack, pack_spill_bytes 0, lanes 4.
set -uo pipefail
cd "$(dirname "$0")/.."
export RAW=${RAW:-/var/tmp/go-rgw-r3-raw}; mkdir -p "$RAW"
export MINFREE=${MINFREE:-40} RECLAIM_BELOW=${RECLAIM_BELOW:-70}
CE="sudo docker exec go-rgw-ceph-1"; DC="sudo docker compose"
RATES=bench/results/r3-rates.env
declare -A SPILL=([G0]=0 [G3]=1) LANES=([G0]=4 [G3]=16)
log() { echo "[$(date -u +%T)] $*"; }
setcfg() { # G0|G3: ghi tai cho (giu inode), tao lai 3 gateway neu cau hinh doi
  [ "$(cat $RAW/cfg 2>/dev/null)" = "$1" ] && return 0
  python3 -I - "pack" "${SPILL[$1]}" "${LANES[$1]}" <<'PY'
import re, sys
p = 'deploy/dev/packgw.yaml'; s = open(p).read()
s = re.sub(r'^  lane_policy: \S+', '  lane_policy: ' + sys.argv[1], s, flags=re.M)
s = re.sub(r'^  pack_spill_bytes: \d+', '  pack_spill_bytes: ' + sys.argv[2], s, flags=re.M)
s = re.sub(r'^  lanes: \d+', '  lanes: ' + sys.argv[3], s, flags=re.M)
s = re.sub(r'^  replica_align: \d+', '  replica_align: 4096', s, flags=re.M)
open(p, 'w').write(s)
PY
  $DC restart packgw >/dev/null 2>&1; sleep 25
  echo $1 > $RAW/cfg
  log "cau hinh $1: $(grep -E '^  (lane_policy|pack_spill_bytes|lanes|replica_align):' deploy/dev/packgw.yaml | tr -s ' ' | tr '\n' ' ')"
}
sysof() { [ $1 = RGW ] && echo rgw || echo gw; }
cell() { # $1 kind(ket qua r3-<kind>) $2 cfg(RGW|G3|G0) $3 tai $4 hau to tag $5 doi so s3bench [$6 CELL_PURGE] [$7 CELL_PRE]
  local kind=$1 cfg=$2 ld=$3 sfx=$4 args=$5
  [ $cfg = RGW ] || setcfg $cfg
  local tag="$kind-$cfg-$ld$sfx"
  PREFIX=r3-$kind SYSTEMS=$(sysof $cfg) CELL_TAG=$tag CELL_SYS=$(sysof $cfg) CELL_LOAD=$ld CELL_ARGS="$args" CELL_PURGE=${6:-1} CELL_PRE="${7:-}" \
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
    p2) for r in 1 2 3; do for ld in $LOADS; do for cfg in RGW G3 G0; do cell p2 $cfg $ld -r$r "-c 256 -d 60s"; done; done; done ;;
    p1) for ld in $LOADS; do for cfg in RGW G3 G0; do cell p1 $cfg $ld "" "-c 64 -d 60s"; done; done ;;
    rates)
      python3 -I - <<'PY'
import json, statistics, collections
v = collections.defaultdict(list)
rows = [json.loads(l) for l in open('bench/results/r3-p2.jsonl')]
labels = {d['label'] for d in rows}
for d in rows:
    lb = d['label']
    if lb + '-retry' in labels: continue          # o bi do lai vi nhieu: bo lan dau
    if lb.endswith('-retry'): lb = lb[:-6]
    p = lb.split('-')
    if p[0] == 'p2' and len(p) == 4 and not d.get('minute'): v[(p[1], p[2])].append(d['ops_per_s'])
with open('bench/results/r3-rates.env', 'w') as f:
    for (cfg, ld), x in sorted(v.items()): f.write(f'{ld}_{cfg}_cap={statistics.median(x):.2f}\n')
    for ld in ('W2', 'W5', 'W30', 'WMIX'):
        r, g = statistics.median(v[('RGW', ld)]), statistics.median(v[('G3', ld)])
        f.write(f'{ld}_80={0.8 * r:.2f}\n{ld}_80g3={0.8 * g:.2f}\n')
print(open('bench/results/r3-rates.env').read())
PY
      ;;
    p4)
      for ld in $LOADS; do
        for cfg in RGW G3 G0; do
          [ $cfg = G0 ] && [ $ld != W2 ] && [ $ld != WMIX ] && continue
          cell p4 $cfg $ld -80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80) -interval 60s"
        done
      done
      for ld in W2 WMIX; do
        if python3 -I -c 'import sys; sys.exit(0 if float(sys.argv[1]) > float(sys.argv[2]) else 1)' $(rate ${ld}_G3_cap) $(rate ${ld}_RGW_cap); then
          for cfg in G3 RGW; do cell p4x $cfg $ld -g80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80g3) -interval 60s"; done
        else log "G3 khong cao hon RGW o $ld: bo o 80% cua G3"; fi
      done ;;
    g1)
      declare -A N=([W2]=20000 [W5]=10000 [W30]=2000)
      for ld in W2 W5 W30; do
        for cfg in RGW G3; do
          [ $cfg = G3 ] && setcfg G3
          PREFIX=r3-g1 SYSTEMS=$(sysof $cfg) INGEST_TAG=g1-$cfg-$ld INGEST_SYS=$(sysof $cfg) INGEST_LOAD=$ld INGEST_N=${N[$ld]} bench/run-tls-plan.sh ingest
        done
        for r in 1 2; do for cfg in RGW G3; do
          cell g1 $cfg $ld -r$r "-mode get -once -maxkeys ${N[$ld]} -c 32 -d 60s -keys /tmp/g1-$cfg-$ld.keys" 0 dropcache
        done; done
        PREFIX=r3-g1 bench/run-tls-plan.sh purge
      done ;;
    lc)
      GIB=${LC_GIB:-6}
      for ld in W2 WMIX; do
        for cfg in RGW G3; do
          [ $cfg = G3 ] && setcfg G3
          PREFIX=r3-lc SYSTEMS=$(sysof $cfg) LC_TAG=L1-$cfg-$ld LC_SYS=$(sysof $cfg) LC_LOAD=$ld LC_MODE=L1 LC_GIB=$GIB bench/run-tls-plan.sh lc || exit 2
        done
      done
      for ld in W2 WMIX; do
        for cfg in RGW G3; do
          [ $cfg = G3 ] && setcfg G3
          # thoi luong L2 = 60 s truoc + (1,3 x thoi gian L1 cua he do, toi thieu 120 s) + 60 s sau, toi da 1800 s
          dur=$(python3 -I - $RAW L1-$cfg-$ld <<'PY'
import sys
raw, tag = sys.argv[1:3]
t = [float(x) for x in open(f'{raw}/{tag}.tdel').read().split()]
ret = [float(x) for x in open(f'{raw}/{tag}.ret').read().split() if x != '-']
span = max([t[-1] - t[0]] + ret)
print(int(min(1800, 60 + max(120, 1.3 * span) + 60)))
PY
)
          log "L2 $cfg $ld: thoi luong $dur s, nhip $(rate ${ld}_80)"
          PREFIX=r3-lc SYSTEMS=$(sysof $cfg) LC_TAG=L2-$cfg-$ld LC_SYS=$(sysof $cfg) LC_LOAD=$ld LC_MODE=L2 LC_GIB=$GIB LC_RATE=$(rate ${ld}_80) LC_DUR=$dur LC_PRE=60 bench/run-tls-plan.sh lc || exit 2
        done
      done ;;
    summary) python3 -I bench/r3-summary.py ;;
    *) log "buoc khong biet: $step" ;;
  esac
done
log "xong: $*"
