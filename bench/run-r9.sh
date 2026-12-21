#!/bin/bash
# Vong 7 (docs/REPORT-prodlike.md muc 19), ban sao cua run-r9.sh: che do ack: ssd. S3 = G3 (pack, spill 1, 16 lane) + bucket obj-*-ssd (ack: ssd);
# S0 = G0 (pack, spill 0, 4 lane) + ack: ssd. Nhip lay tu bench/results/r4-rates.env (= r3-rates.env + o 50%).
#   bench/run-r9.sh p4     80% cong suat RGW 5 phut: S3 bon tai, RGW (do lai) W2 va WMIX; roi o 80% cong suat G3 cu (W2, WMIX) cho S3
#   bench/run-r9.sh p2     vong kin 256 ket noi, 60 s, 3 lan, bon tai x {RGW, S3, S0} xen ke
#   bench/run-r9.sh p3     50% cong suat RGW, W2 va WMIX, S3 va RGW
#   bench/run-r9.sh g1     GET nguoi W2 cho S3 sau khi flush xong (32 ket noi, 60 s, 2 lan)
#   bench/run-r9.sh getnow PUT roi GET ngay (doc tu WAL) bang tools/waltest, in do tre
#   bench/run-r9.sh summary
# Moi o qua bench/run-tls-plan.sh (cong nhieu loadavg < 6). Sau moi o S*: do thoi gian flush not (flush_wait).
set -uo pipefail
cd "$(dirname "$0")/.."
export RAW=${RAW:-/var/tmp/go-rgw-r9-raw}; mkdir -p "$RAW"
export MINFREE=${MINFREE:-60} RECLAIM_BELOW=${RECLAIM_BELOW:-90}
CE="sudo docker exec go-rgw-ceph-1"; DC="sudo docker compose"
RATES=bench/results/r6-rates.env
declare -A SPILL=([G0]=0 [G3]=1) LANES=([G0]=4 [G3]=16) YAML=([S3]=G3 [S0]=G0 [SC]=G3)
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
kv() { # kv wal.key=val ...: doi deploy/dev/packgw.yaml, khoi dong lai gateway neu doi
  [ "$(python3 -I bench/r5-setcfg.py "$@")" = changed ] || return 0
  $DC restart -t 40 packgw >/dev/null 2>&1; sleep 25
  log "cau hinh: $*"
}
# S3 = cau hinh khuyen nghi vong 8 (gate nha ngay, 256 MiB); SC = ung vien vong 9 (CAND_KV, mac dinh release_smooth 4 s + 512 MiB)
variant() {
  case $1 in
    S3) kv wal.release_smooth=del wal.max_pending_bytes=268435456 ;;
    SC) kv ${CAND_KV:-wal.release_smooth=4s wal.max_pending_bytes=536870912} ;;
  esac
}
sysof() { [ $1 = RGW ] && echo rgw || echo gw; }
cell() { # $1 kind $2 cfg(RGW|S3|S0|SC) $3 tai $4 hau to tag $5 doi so s3bench [$6 CELL_PURGE] [$7 CELL_PRE]
  local kind=$1 cfg=$2 ld=$3 sfx=$4 args=$5 sf=r3
  [ $cfg = RGW ] || { setcfg ${YAML[$cfg]}; sf=ssd; variant $cfg; }
  local tag="$kind-$cfg-$ld$sfx"
  GWSFX=$sf PREFIX=r9-$kind SYSTEMS=$(sysof $cfg) CELL_TAG=$tag CELL_SYS=$(sysof $cfg) CELL_LOAD=$ld CELL_ARGS="$args" CELL_PURGE=${6:-1} CELL_PRE="${7:-}" \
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
      for ld in ${P4_LOADS:-$LOADS}; do for cfg in ${P4_CFGS:-S3 RGW}; do
        cell ${P4_TAG:-p4} $cfg $ld -80 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_80) -interval 60s"
      done; done ;;
    base)   # Viec 0: o moc P4 W2 80%, 3 phut, S3 va RGW
      cell base S3 W2 -80 "-c 256 -d ${P4_S:-180}s -rate $(rate W2_80) -interval 60s"
      cell base RGW W2 -80 "-c 256 -d ${P4_S:-180}s -rate $(rate W2_80) -interval 60s" ;;
    kv) kv $KV ;;
    diag)   # chan doan ngan P2: DIAG_TAG, DIAG_LOADS (W2), DIAG_CFG (S3), DIAG_S (40)
      for ld in ${DIAG_LOADS:-W2}; do cell ${DIAG_TAG:-diag} ${DIAG_CFG:-S3} $ld "-${DIAG_SFX:-x}" "-c ${DIAG_C:-256} -d ${DIAG_S:-40}s ${DIAG_X:-}"; done ;;
    smoke) cell smoke S3 W2 -t "-c 64 -d 20s -rate 100 -interval 10s" ;;
    p2b) for r in 1 2 3; do for ld in ${P2B_LOADS:-W30 WMIX}; do cell p2b S3 $ld -r$r "-c 256 -d 60s"; done; done ;;   # lap lai S3 sau khi bo Stat HDD o blob dau
    p1) # P1 64 ket noi vong kin, xen ke RGW/S3; P1_REPS ("1"), P1_LOADS ($LOADS), P1_TAG (p1)
      for r in ${P1_REPS:-1}; do for ld in ${P1_LOADS:-$LOADS}; do for cfg in ${P1_CFGS:-RGW S3}; do cell ${P1_TAG:-p1} $cfg $ld -r$r "-c 64 -d 60s"; done; done; done ;;
    g1all)
      declare -A N=([W2]=20000 [W5]=10000 [W30]=2000)
      for ld in ${G1_LOADS:-W2 W5 W30}; do
        for cfg in RGW S3; do
          sf=r3; [ $cfg = S3 ] && sf=ssd
          GWSFX=$sf PREFIX=r9-g1 SYSTEMS=$(sysof $cfg) INGEST_TAG=g1-$cfg-$ld INGEST_SYS=$(sysof $cfg) INGEST_LOAD=$ld INGEST_N=${N[$ld]} bench/run-tls-plan.sh ingest
        done
        for r in 1 2; do for cfg in RGW S3; do
          cell ${G1_TAG:-g1} $cfg $ld -r$r "-mode get -once -maxkeys ${N[$ld]} -c 32 -d 60s -keys /tmp/g1-$cfg-$ld.keys" 0 dropcache
        done; done
        GWSFX=ssd PREFIX=r9-g1 bench/run-tls-plan.sh purge
      done ;;
    lc)
      GIB=${LC_GIB:-6}
      for ld in W2 WMIX; do for cfg in RGW S3; do
        sf=r3; [ $cfg = S3 ] && sf=ssd
        GWSFX=$sf PREFIX=r9-lc SYSTEMS=$(sysof $cfg) LC_TAG=L1-$cfg-$ld LC_SYS=$(sysof $cfg) LC_LOAD=$ld LC_MODE=L1 LC_GIB=$GIB bench/run-tls-plan.sh lc || exit 2
      done; done
      for ld in W2 WMIX; do for cfg in RGW S3; do
        sf=r3; [ $cfg = S3 ] && sf=ssd
        dur=$(python3 -I - $RAW L1-$cfg-$ld <<'PY2'
import sys
raw, tag = sys.argv[1:3]
t = [float(x) for x in open(f'{raw}/{tag}.tdel').read().split()]
ret = [float(x) for x in open(f'{raw}/{tag}.ret').read().split() if x != '-']
span = max([t[-1] - t[0]] + ret)
print(int(min(1800, 60 + max(120, 1.3 * span) + 60)))
PY2
)
        log "L2 $cfg $ld: thoi luong $dur s, nhip $(rate ${ld}_80)"
        GWSFX=$sf PREFIX=r9-lc SYSTEMS=$(sysof $cfg) LC_TAG=L2-$cfg-$ld LC_SYS=$(sysof $cfg) LC_LOAD=$ld LC_MODE=L2 LC_GIB=$GIB LC_RATE=$(rate ${ld}_80) LC_DUR=$dur LC_PRE=60 bench/run-tls-plan.sh lc || exit 2
      done; done ;;
    l2w)   # L2 cho S3 W2 voi 3 dot het han noi tiep (>= 3 khoang 30 s "trong"): LC_GIB (6) chia 3 bucket, nghi 40 s giua cac dot
      GWSFX=ssd PREFIX=r9-lc SYSTEMS=gw LC_TAG=L2-S3-W2-w3 LC_SYS=gw LC_LOAD=W2 LC_MODE=L2 LC_GIB=${LC_GIB:-6} LC_WAVES=3 LC_WAVEGAP=${LC_WAVEGAP:-40s} \
        LC_RATE=$(rate W2_80) LC_DUR=${LC_DUR:-330} LC_PRE=60 bench/run-tls-plan.sh lc || exit 2 ;;
    p3)
      for ld in ${P3_LOADS:-$LOADS}; do for cfg in ${P3_CFGS:-S3 RGW}; do cell ${P3_TAG:-p3} $cfg $ld -50 "-c 256 -d ${P4_S:-300}s -rate $(rate ${ld}_50) -interval 60s"; done; done ;;
    g2)   # G2: PUT nhip P4 (80% RGW) + GET 10% tong request tren key cu; nhip tong = nhip P4 / 0,9. G2_REPS (1 2), G2_LOADS (W2 WMIX)
      declare -A GN=([W2]=10000 [WMIX]=4000)
      export MINFREE=60 ENSURE_GB=60
      for r in ${G2_REPS:-1 2}; do for ld in ${G2_LOADS:-W2 WMIX}; do for cfg in ${G2_CFGS:-S3 RGW}; do
        sf=r3; [ $cfg != RGW ] && { setcfg G3; variant $cfg; sf=ssd; }
        GWSFX=$sf PREFIX=r9-g2 SYSTEMS=$(sysof $cfg) INGEST_TAG=g2-$cfg-$ld INGEST_SYS=$(sysof $cfg) INGEST_LOAD=$ld INGEST_N=${GN[$ld]} bench/run-tls-plan.sh ingest
        tot=$(python3 -I -c "print(round($(rate ${ld}_80)/0.9, 2))")
        cell ${G2_TAG:-g2} $cfg $ld -r$r "-c 256 -d ${P4_S:-300}s -rate $tot -interval 60s -getfrac 0.1 -getkeys /tmp/g2-$cfg-$ld.keys" 1 dropcache
      done; done; done ;;
    p2) for r in ${P2_REPS:-1 2 3}; do for ld in ${P2_LOADS:-$LOADS}; do for cfg in ${P2_CFGS:-RGW S3}; do cell ${P2_TAG:-p2} $cfg $ld -r$r "-c 256 -d 60s"; done; done; done ;;
    g1)
      N=20000; ld=W2
      setcfg G3
      GWSFX=ssd PREFIX=r9-g1 SYSTEMS=gw INGEST_TAG=g1-S3-$ld INGEST_SYS=gw INGEST_LOAD=$ld INGEST_N=$N bench/run-tls-plan.sh ingest
      for r in 1 2; do
        cell g1 S3 $ld -r$r "-mode get -once -maxkeys $N -c 32 -d 60s -keys /tmp/g1-S3-$ld.keys" 0 dropcache
      done
      GWSFX=ssd PREFIX=r9-g1 bench/run-tls-plan.sh purge ;;
    g1s)   # G1 chi cho S3 (RGW dung so r5): nap, 2 lan GET nguoi, xoa. ENSURE_GB thap hon de khong xoa du lieu nap
      declare -A N=([W2]=20000 [W5]=10000 [W30]=2000)
      export ENSURE_GB=60
      for ld in ${G1_LOADS:-W2 W5 W30}; do
        setcfg G3
        GWSFX=ssd PREFIX=r9-g1 SYSTEMS=gw INGEST_TAG=g1-S3-$ld INGEST_SYS=gw INGEST_LOAD=$ld INGEST_N=${N[$ld]} bench/run-tls-plan.sh ingest
        for r in 1 2; do
          cell g1 S3 $ld -r$r "-mode get -once -maxkeys ${N[$ld]} -c 32 -d 60s -keys /tmp/g1-S3-$ld.keys" 0 dropcache
        done
        GWSFX=ssd PREFIX=r9-g1 bench/run-tls-plan.sh purge
      done ;;
    l1b)   # L1 (W2, WMIX) cho S3 va RGW kem lay mau bluestore.allocated that (khong qua ceph df): phan B vong 9
      GIB=${LC_GIB:-6}
      for ld in W2 WMIX; do for cfg in S3 RGW; do
        sf=r3; [ $cfg = S3 ] && { setcfg G3; sf=ssd; }
        tag=L1b-$cfg-$ld; rm -f $RAW/$tag.ret
        python3 -I bench/r9-alloc.py $RAW/$tag.alloc $RAW/$tag.ret 3000 & ap=$!
        GWSFX=$sf PREFIX=r9-lc SYSTEMS=$(sysof $cfg) LC_TAG=$tag LC_SYS=$(sysof $cfg) LC_LOAD=$ld LC_MODE=L1 LC_GIB=$GIB bench/run-tls-plan.sh lc || { kill $ap; exit 2; }
        wait $ap
      done; done ;;
    lcs)   # L1 va L2 chi cho S3 (W2, WMIX); L2 thoi luong theo L1; sau do L2 W2 3 dot
      GIB=${LC_GIB:-6}
      for ld in W2 WMIX; do
        GWSFX=ssd PREFIX=r9-lc SYSTEMS=gw LC_TAG=L1-S3-$ld LC_SYS=gw LC_LOAD=$ld LC_MODE=L1 LC_GIB=$GIB bench/run-tls-plan.sh lc || exit 2
      done
      for ld in W2 WMIX; do
        dur=$(python3 -I - $RAW L1-S3-$ld <<'PY2'
import sys
raw, tag = sys.argv[1:3]
t = [float(x) for x in open(f'{raw}/{tag}.tdel').read().split()]
ret = [float(x) for x in open(f'{raw}/{tag}.ret').read().split() if x != '-']
span = max([t[-1] - t[0]] + ret)
print(int(min(1800, 60 + max(120, 1.3 * span) + 60)))
PY2
)
        log "L2 S3 $ld: thoi luong $dur s, nhip $(rate ${ld}_80)"
        GWSFX=ssd PREFIX=r9-lc SYSTEMS=gw LC_TAG=L2-S3-$ld LC_SYS=gw LC_LOAD=$ld LC_MODE=L2 LC_GIB=$GIB LC_RATE=$(rate ${ld}_80) LC_DUR=$dur LC_PRE=60 bench/run-tls-plan.sh lc || exit 2
      done ;;
    getnow)
      setcfg G3
      $DC exec -T dev rm -f /tmp/ok-getnow
      $DC exec -T dev /tmp/waltest put -ok /tmp/ok-getnow -prefix gn -getnow -rate ${GN_RATE:-100} -n ${GN_N:-3000} -c 32 | tee $RAW/getnow.out
      sleep 10; $DC exec -T dev /tmp/waltest verify -ok /tmp/ok-getnow | tail -1 | tee -a $RAW/getnow.out
      GWSFX=ssd PREFIX=r9-getnow bench/run-tls-plan.sh purge ;;
    summary) python3 -I bench/r8-summary.py ;;
    *) log "buoc khong biet: $step" ;;
  esac
done
log "xong: $*"
