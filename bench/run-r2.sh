#!/bin/bash
# Vong 2 (nen SSD tren RAM, docs/REPORT-prodlike.md muc 14): moc moi va ma tran lane, dung bench/run-tls-plan.sh.
#   bench/run-r2.sh rgwcal          cal RGW (vong kin 256 ket noi, 60 s, 2 lan) cho W2 W5 W30 WMIX -> r2-rates.env (nhip 50% va 80%)
#   bench/run-r2.sh base            moc: G0 va RGW, W2 va W5 o 50% va 80%, W30 va WMIX o 80%, 3 phut moi o (PREFIX r2-base)
#   bench/run-r2.sh lanes           G0..G4 x {W2,W5} x {50,80}, xen ke thu tu (PREFIX r2-G0 .. r2-G4)
#   bench/run-r2.sh cells <prefix>:<G>:<tai>:<pct>...   do lai / bo sung tung o (vd r2-G0b:G0:W5:50)
#   bench/run-r2.sh cal <G..>...    cal gateway voi cac cau hinh, W2 W5 W30 WMIX, 2 lan (PREFIX r2-cal-<cfg>)
# Moi cau hinh: replica_align 4096, dedupe check (bucket clip-*-r3).
# G0 pack, pack_spill_bytes 0 (= batch_bytes), lanes 4.  G1 pack, 1, 4.  G2 pack, 1, 8.  G3 pack, 1, 16.  G4 pack, 262144, 8.
set -uo pipefail
cd "$(dirname "$0")/.."
declare -A POL=([G0]=pack [G1]=pack [G2]=pack [G3]=pack [G4]=pack)
declare -A SPILL=([G0]=0 [G1]=1 [G2]=1 [G3]=1 [G4]=262144)
declare -A LANES=([G0]=4 [G1]=4 [G2]=8 [G3]=16 [G4]=8)
RATES=bench/results/r2-rates.env
export SUS_MIN=${SUS_MIN:-3} CAL_FROM=r2-base
setcfg() { # $1 = G0..G4: ghi tai cho (giu inode vi file duoc bind-mount), tao lai 3 gateway
  python3 -I - "${POL[$1]}" "${SPILL[$1]}" "${LANES[$1]}" <<'PY'
import re, sys
p = 'deploy/dev/packgw.yaml'; s = open(p).read()
s = re.sub(r'^  lane_policy: \S+', '  lane_policy: ' + sys.argv[1], s, flags=re.M)
s = re.sub(r'^  pack_spill_bytes: \d+', '  pack_spill_bytes: ' + sys.argv[2], s, flags=re.M)
s = re.sub(r'^  lanes: \d+', '  lanes: ' + sys.argv[3], s, flags=re.M)
s = re.sub(r'^  replica_align: \d+', '  replica_align: 4096', s, flags=re.M)
open(p, 'w').write(s)
PY
  sudo docker compose restart packgw >/dev/null 2>&1; sleep 25
  echo "[$(date -u +%T)] cau hinh $1: $(grep -E '^  (lane_policy|pack_spill_bytes|lanes|replica_align):' deploy/dev/packgw.yaml | tr -s ' ' | tr '\n' ' ')"
}
rate() { # $1 tai_pct -> object/s
  python3 -I - "$RATES" "$1" <<'PY'
import sys
d = dict(l.strip().split('=') for l in open(sys.argv[1]) if '=' in l)
print(d[sys.argv[2]])
PY
}
cell() { # $1 prefix $2 he $3 tai $4 pct
  local v=SUS_RATE_$3_$4; export $v=$(rate $3_$4)
  PREFIX=$1 SYSTEMS=$2 SUS_PCTS=$4 bench/run-tls-plan.sh sus:$3
}
case ${1:-} in
  rgwcal)
    setcfg G0
    for ld in W2 W5 W30 WMIX; do PREFIX=r2-base SYSTEMS=rgw CAL_N=2 bench/run-tls-plan.sh cal:$ld; done
    python3 -I - <<'PY'
import json
v = {}
for l in open('bench/results/r2-base.jsonl'):
    d = json.loads(l); lb = d['label']
    if lb.startswith('cal-rgw-'):
        ld = lb.split('-')[2]; v[ld] = max(v.get(ld, 0), d['ops_per_s'])
with open('bench/results/r2-rates.env', 'w') as f:
    for ld, m in sorted(v.items()):
        f.write(f'{ld}_cap={m:.2f}\n{ld}_50={m*0.5:.2f}\n{ld}_80={m*0.8:.2f}\n')
print(open('bench/results/r2-rates.env').read())
PY
    ;;
  base)
    setcfg G0
    for ld in W2 W5; do for pct in 50 80; do for s in gw rgw; do cell r2-base $s $ld $pct; done; done; done
    for ld in W30 WMIX; do for s in gw rgw; do cell r2-base $s $ld 80; done; done ;;
  lanes)
    ORD=("G0 G1 G2 G3 G4" "G4 G3 G2 G1 G0" "G2 G4 G0 G3 G1" "G3 G0 G4 G1 G2")
    n=0
    for ld in W2 W5; do for pct in 50 80; do
      for c in ${ORD[$n]}; do setcfg $c; cell r2-$c gw $ld $pct; done; n=$((n+1))
    done; done ;;
  cells)   # cells <prefix>:<cfg>:<tai>:<pct> ... : do lai/bo sung tung o (gom theo cau hinh de bot lan khoi dong lai)
    shift; last=""
    for spec in "$@"; do IFS=: read -r pre c ld pct <<<"$spec"
      [ "$c" = "$last" ] || { setcfg $c; last=$c; }; cell $pre gw $ld $pct
    done ;;
  calx)    # calx <prefix> <cfg> <tai>... : do lai cal gateway cho mot so tai (khi lan truoc bi nhieu)
    pre=$2; c=$3; shift 3; setcfg $c
    for ld in "$@"; do PREFIX=$pre SYSTEMS=gw CAL_N=2 bench/run-tls-plan.sh cal:$ld; done ;;
  cal)
    shift
    for c in "$@"; do setcfg $c; for ld in W2 W5 W30 WMIX; do PREFIX=r2-cal-$c SYSTEMS=gw CAL_N=2 bench/run-tls-plan.sh cal:$ld; done; done ;;
  *) echo "dung: $0 rgwcal|base|lanes|cal <cfg>..."; exit 1;;
esac
