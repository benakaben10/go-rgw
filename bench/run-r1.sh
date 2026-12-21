#!/bin/bash
# Vong 1 (docs/DESIGN-rep3.md muc 8): tach thoi gian tung chang va A/B/C/D, dung bench/run-tls-plan.sh (cung cach do, cung nhip lay moc).
#   bench/run-r1.sh stage            W2 50% va 80%, 3 phut: gateway cau hinh A, roi RGW  (PREFIX r1-stage)
#   bench/run-r1.sh ab               A/B/C/D x {W2,W5} x {50,80}, thu tu xen ke           (PREFIX r1-A .. r1-D)
#   bench/run-r1.sh cal <A|B|C|D>... cal vong kin 256 ket noi, 60 s, W2 va W5 voi cac cau hinh (PREFIX r1-cal-<cfg>)
# A: spread/0   B: pack/0   C: pack/4096   D: pack/65536.  Nhip = 50% va 80% cong suat RGW cua tls-baseline (muc 12.4).
set -uo pipefail
cd "$(dirname "$0")/.."
declare -A POL=([A]=spread [B]=pack [C]=pack [D]=pack) ALN=([A]=0 [B]=0 [C]=4096 [D]=65536)
declare -A RATE=([W2_50]=108.27 [W2_80]=173.24 [W5_50]=53.80 [W5_80]=86.08)
export SUS_MIN=${SUS_MIN:-3} CAL_FROM=tls-baseline
setcfg() { # $1 = A|B|C|D: ghi tai cho (giu inode vi file duoc bind-mount), khoi dong lai 3 gateway
  python3 -I - "${POL[$1]}" "${ALN[$1]}" <<'PY'
import re, sys
p = 'deploy/dev/packgw.yaml'; s = open(p).read()
s = re.sub(r'^  lane_policy: \S+', '  lane_policy: ' + sys.argv[1], s, flags=re.M)
s = re.sub(r'^  replica_align: \d+', '  replica_align: ' + sys.argv[2], s, flags=re.M)
open(p, 'w').write(s)
PY
  sudo docker compose restart packgw >/dev/null 2>&1; sleep 25
  echo "[$(date -u +%T)] cau hinh $1: $(grep -E '^  (lane_policy|replica_align)' deploy/dev/packgw.yaml | tr -s ' ' | tr '\n' ' ')"
}
cell() { # $1 cfg $2 tai $3 pct: mot o 3 phut cua gateway voi cau hinh $1
  local v=SUS_RATE_$2_$3; export $v=${RATE[$2_$3]}
  PREFIX=r1-$1 SYSTEMS=gw SUS_PCTS=$3 bench/run-tls-plan.sh sus:$2
}
case ${1:-} in
  stage)
    setcfg A
    for ld in W2; do for pct in 50 80; do
      export SUS_RATE_${ld}_$pct=${RATE[${ld}_$pct]}
      PREFIX=r1-stage SYSTEMS=gw SUS_PCTS=$pct bench/run-tls-plan.sh sus:$ld
      PREFIX=r1-stage SYSTEMS=rgw SUS_PCTS=$pct bench/run-tls-plan.sh sus:$ld
    done; done ;;
  ab)
    ORD=("A B C D" "D C B A" "B A D C" "C D A B")
    n=0
    for ld in W2 W5; do for pct in 50 80; do
      for c in ${ORD[$n]}; do setcfg $c; cell $c $ld $pct; done; n=$((n+1))
    done; done ;;
  cal)
    shift
    for c in "$@"; do setcfg $c; for ld in W2 W5; do PREFIX=r1-cal-$c SYSTEMS=gw bench/run-tls-plan.sh cal:$ld; done; done ;;
  *) echo "dung: $0 stage|ab|cal <cfg>..."; exit 1;;
esac
