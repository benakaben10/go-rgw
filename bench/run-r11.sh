#!/bin/bash
# Vong 11 (docs/REPORT-prodlike.md muc 23): do tran cum (rados bench), P2/P1 trang thai ben, do lai P4/G2/L2, thu loi tai bao hoa dai hon.
# QUY TAC DIA: truoc moi o, (may con - uoc luong ghi vat ly) >= 42 GB, neu khong rut ngan o hoac bo o (ghi log "BO O"). San tuyet doi 40 GB: watchdog 2 s dung dung tien trinh
# s3bench/rados/waltest cua minh (trong container dev/ceph). Moi o xong -> purge + thu hoi (RECLAIM_BELOW=999) + cho HDD ranh roi moi do o ke. Neu nen trong sau thu hoi < 55 GB: dung do.
# Bien khung: ENSURE_GB=0 (khong de khung tu xoa du lieu o giua chung), MINFREE=40.
#   bench/run-r11.sh ceil | p2 | p1 | p4 | g2 | l2 | summary
set -uo pipefail
cd "$(dirname "$0")/.."
export RAW=${RAW:-/var/tmp/go-rgw-r11-raw}; mkdir -p "$RAW"
export MINFREE=40 RECLAIM_BELOW=999 ENSURE_GB=0
MARGIN=${MARGIN:-42}; STOPBELOW=${STOPBELOW:-55}
CE="sudo docker exec go-rgw-ceph-1"; DC="sudo docker compose"
RATES=bench/results/r6-rates.env
log() { echo "[$(date -u +%T)] $*"; }
free() { df -BG --output=avail / | tail -1 | tr -dc 0-9; }
rate() { python3 -I -c 'import sys; d=dict(l.strip().split("=") for l in open(sys.argv[1]) if "=" in l); print(d[sys.argv[2]])' $RATES $1; }
setcfg() { # cau hinh G3 = yaml da commit (16 lane, pack, spill 1); chi sua file neu khac
  python3 -I - <<'PY'
import re
p = 'deploy/dev/packgw.yaml'; s = open(p).read(); o = s
s = re.sub(r'^  lane_policy: \S+', '  lane_policy: pack', s, flags=re.M)
s = re.sub(r'^  pack_spill_bytes: \d+', '  pack_spill_bytes: 1', s, flags=re.M)
s = re.sub(r'^  lanes: \d+', '  lanes: 16', s, flags=re.M)
open(p, 'w').write(s)
print('doi' if s != o else 'giu')
PY
}
sysof() { [ $1 = RGW ] && echo rgw || echo gw; }
declare -A EST=([W2]=435 [W5]=450 [W30]=345 [WMIX]=415)   # MB/s ghi vat ly (3 ban, +15% pha nap) cua SC o bao hoa; RGW thap hon
declare -A SZ=([W2]=233500 [W5]=583500 [W30]=3500000 [WMIX]=477400)
fit() { # fit <tai> <toi_da_s> <toi_thieu_s>: do dai o sao cho (may con - ghi) >= MARGIN; 0 neu khong du toi thieu
  python3 -I -c 'import sys; f,e,mx,mn,mg=map(float,sys.argv[1:6]); m=int(min(mx,(f-mg)*1024/e)); print(m if m>=mn else 0)' $(free) ${EST[$1]} $2 $3 $MARGIN
}
fitrate() { # fitrate <obj/s> <kich_thuoc> <toi_da_s> <toi_thieu_s> [ghi_truoc_GB]: o nhip co dinh
  python3 -I -c 'import sys; f,r,sz,mx,mn,pre,mg=map(float,sys.argv[1:8]); w=r*sz*3*1.1/2**30; m=int(min(mx,(f-mg-pre)/w)); print(m if m>=mn else 0)' $(free) $1 $2 $3 $4 ${5:-0} $MARGIN
}
# watchdog 2 s: duoi 40 GB thi dung tien trinh do cua minh (ten chinh xac) trong dev/ceph
SETFLAGS=0
$CE ceph osd dump | grep -q '^flags.*noscrub' || { $CE ceph osd set noscrub >/dev/null; $CE ceph osd set nodeep-scrub >/dev/null; SETFLAGS=1; }
( while :; do f=$(free); echo "$(date +%s) $f" >> $RAW/free.log
    if [ "${f:-99}" -lt 40 ]; then echo "$(date +%s) DUNG-SAN $f" >> $RAW/watchdog.log
      $DC exec -T dev pkill -x s3bench; $DC exec -T dev pkill -x waltest; $CE pkill -x rados; echo disk > $RAW/ABORT; fi
    sleep 2; done ) 2>/dev/null & FREEP=$!
trap 'kill $FREEP 2>/dev/null; [ $SETFLAGS = 1 ] && { $CE ceph osd unset noscrub >/dev/null; $CE ceph osd unset nodeep-scrub >/dev/null; }; true' EXIT
minfree() { awk -v a=$1 '$1>=a{if(m==""||$2<m)m=$2} END{print m}' $RAW/free.log; }

wait_idle() {
  local a b i
  for i in $(seq 1 60); do
    a=$(for k in 0 1 2 3 4 5; do cat /sys/block/$(basename $(readlink -f /dev/gorgw-hdd$k))/stat; done | awk '{s+=$2+$6} END{print s}'); sleep 10
    b=$(for k in 0 1 2 3 4 5; do cat /sys/block/$(basename $(readlink -f /dev/gorgw-hdd$k))/stat; done | awk '{s+=$2+$6} END{print s}')
    [ $((b-a)) -lt 100 ] && { log "HDD ranh sau $((i*10)) s"; return; }
  done; log "CANH BAO: HDD chua ranh sau 10 phut"
}
reclaim_gate() { # sau thu hoi: neu nen < STOPBELOW thi dung do
  local f=$(free); log "sau thu hoi: may con ${f}G"
  [ "$f" -lt $STOPBELOW ] && { log "DUNG DO: nen ${f}G < ${STOPBELOW}G sau thu hoi"; echo "stop-low $f" > $RAW/STOPLOW; exit 3; }
  true
}
cell() { # $1 loai $2 cfg(RGW|SC) $3 tai $4 hau to $5 doi so s3bench [$6 CELL_PURGE] [$7 CELL_PRE]
  local kind=$1 cfg=$2 ld=$3 sfx=$4 args=$5 sf=r3
  [ $cfg = RGW ] || { setcfg >/dev/null; sf=ssd; }
  local tag="$kind-$cfg-$ld$sfx" f0=$(free)
  log "O $tag: may con ${f0}G truoc o"
  GWSFX=$sf PREFIX=r11-$kind SYSTEMS=$(sysof $cfg) CELL_TAG=$tag CELL_SYS=$(sysof $cfg) CELL_LOAD=$ld CELL_ARGS="$args" CELL_PURGE=${6:-1} CELL_PRE="${7:-}" \
    bench/run-tls-plan.sh cell || { log "run-tls-plan dung ma $?"; exit 2; }
  log "O $tag xong: may con $(free)G; thap nhat $(minfree $(( $(date +%s) - 400 )))G (400 s qua)"
  [ "${6:-1}" = 1 ] && reclaim_gate
  true
}
RADOSB() { # ceil <kich_thuoc_B> <luong> <giay> <nhan>
  local bs=$1 t=$2 s=$3 name=$4 est f
  est=$(python3 -I -c "print(round(${EST_MBS:-500}*$s/1024+1,1))")
  f=$(free)
  python3 -I -c 'import sys; sys.exit(0 if float(sys.argv[1])-float(sys.argv[2])>=float(sys.argv[3]) else 1)' $f $est $MARGIN || { log "BO O $name: may con ${f}G, uoc luong ghi ${est}G"; return; }
  log "O $name: rados bench pack.data.rep3 bs=$bs t=$t ${s}s; may con ${f}G, uoc luong ghi ${est}G"
  # cong nhieu
  for _ in $(seq 1 120); do awk -v l=$(cut -d' ' -f1 /proc/loadavg) 'BEGIN{exit !(l<6)}' && break; sleep 10; done
  echo "load1 $(cut -d' ' -f1 /proc/loadavg)" > $RAW/$name.load
  ( iostat -dxk 5 $(for k in 0 1 2 3 4 5; do basename $(readlink -f /dev/gorgw-hdd$k); done) ) > $RAW/$name.iostat 2>/dev/null & local io=$!
  $CE rados -p pack.data.rep3 bench $s write -b $bs -t $t --no-cleanup --run-name $name > $RAW/$name.out 2>&1
  kill $io 2>/dev/null; wait $io 2>/dev/null
  log "O $name xong: may con $(free)G; thap nhat $(minfree $(( $(date +%s) - 120 )))G"
  cp $RAW/$name.out bench/results/r11-$name.rados.txt
  $CE rados -p pack.data.rep3 cleanup --run-name $name --prefix benchmark_data > $RAW/$name.cleanup 2>&1
  log "da rados cleanup $name; con $($CE rados -p pack.data.rep3 ls | grep -c benchmark_data) object benchmark_data"
  wait_idle; bench/prodlike-reclaim.sh > $RAW/$name.reclaim 2>&1; tail -3 $RAW/$name.reclaim; wait_idle; reclaim_gate
}
for step in "$@"; do
  log "######## $step"
  case $step in
    ceil)   # tran cum: rados bench 4 MiB va 16 MiB, 16 va 32 luong, 25 s
      for bs in 4194304 16777216; do for t in 16 32; do RADOSB $bs $t ${CEIL_S:-25} ceil-$((bs>>20))M-t$t; done; done ;;
    p2)     # P2 256 ket noi, warmup 20 s, tong P2_S (60) s; RGW roi SC cung phien
      for it in ${P2_PLAN:-W2:1 WMIX:1 W5:1 W30:1 W2:2 WMIX:2}; do
        ld=${it%%:*}; r=${it##*:}
        D=$(fit $ld ${P2_S:-60} ${P2_MIN:-50}); [ "$D" = 0 ] && { log "BO O P2 $ld lan $r: may con $(free)G khong du cho >= 50 s"; continue; }
        log "P2 $ld lan $r: o $D s, may con $(free)G"
        for cfg in RGW SC; do
          D2=$(fit $ld $D ${P2_MIN:-50}); [ "$D2" = 0 ] && { log "BO O P2 $cfg $ld lan $r"; continue; }
          cell p2 $cfg $ld -r$r "-c 256 -d ${D2}s -warmup 20s -interval 10s"
        done
      done ;;
    p1)     n=0; EST[W2]=${P1_EST:-360}   # P1 (SC W2 ~430-460 obj/s ghi ~370 MB/s; P2 do duoc 22 GB/60 s)  # P1 64 ket noi, warmup 20 s, o dai (toi da P1_MAX): W2 SC, RGW, SC
      for cfg in ${P1_ORDER:-SC RGW SC}; do
        D=$(fit W2 ${P1_MAX:-100} ${P1_MIN:-60}); [ "$D" = 0 ] && { log "BO O P1 $cfg W2: may con $(free)G"; continue; }
        n=$((n+1)); log "P1 $cfg W2 lan $n: o $D s"
        cell p1 $cfg W2 -r$n "-c 64 -d ${D}s -warmup 20s -interval 10s"
      done ;;
    p4)     # P4 80%: W2 va WMIX, SC va RGW, P4_S (120) s
      for ld in ${P4_LOADS:-W2 WMIX}; do for cfg in ${P4_CFGS:-SC RGW}; do
        D=$(fitrate $(rate ${ld}_80) ${SZ[$ld]} ${P4_S:-120} 60); [ "$D" = 0 ] && { log "BO O P4 $cfg $ld"; continue; }
        cell p4 $cfg $ld -80 "-c 256 -d ${D}s -rate $(rate ${ld}_80) -interval 30s"
      done; done ;;
    g2)     # G2 W2: nap 10000 object roi PUT 80% + GET 10% (nhip tong = nhip P4 / 0,9)
      ld=W2; N=10000
      for cfg in ${G2_CFGS:-SC RGW}; do
        pre=$(python3 -I -c "print(round($N*${SZ[$ld]}*3*1.1/2**30,1))")
        D=$(fitrate $(rate ${ld}_80) ${SZ[$ld]} ${G2_S:-120} 60 $pre); [ "$D" = 0 ] && { log "BO O G2 $cfg $ld"; continue; }
        sf=r3; [ $cfg != RGW ] && { setcfg >/dev/null; sf=ssd; }
        tot=$(python3 -I -c "print(round($(rate ${ld}_80)/0.9, 2))")
        GWSFX=$sf PREFIX=r11-g2 SYSTEMS=$(sysof $cfg) INGEST_TAG=g2-$cfg-$ld INGEST_SYS=$(sysof $cfg) INGEST_LOAD=$ld INGEST_N=$N bench/run-tls-plan.sh ingest
        cell g2 $cfg $ld -r1 "-c 256 -d ${D}s -rate $tot -interval 30s -getfrac 0.1 -getkeys /tmp/g2-$cfg-$ld.keys" 1 dropcache
      done ;;
    l2)     # L2 W2 SC: PUT nhip 80%, mot dot het han (LC_GIB nho)
      GIB=${LC_GIB:-1.5}; DUR=${LC_DUR:-100}
      est=$(python3 -I -c "print(round(($(rate W2_80)*${SZ[W2]}*3*1.1*$DUR + $GIB*2**30*3)/2**30,1))")
      f=$(free); python3 -I -c 'import sys; sys.exit(0 if float(sys.argv[1])-float(sys.argv[2])>=float(sys.argv[3]) else 1)' $f $est $MARGIN || { log "BO O L2: may con ${f}G, uoc luong ${est}G"; continue; }
      setcfg >/dev/null; log "L2 SC W2: ${DUR}s, ${GIB} GiB, uoc luong ${est}G, may con ${f}G"
      GWSFX=ssd PREFIX=r11-lc SYSTEMS=gw LC_TAG=L2-SC-W2 LC_SYS=gw LC_LOAD=W2 LC_MODE=L2 LC_GIB=$GIB LC_RATE=$(rate W2_80) LC_DUR=$DUR LC_PRE=${LC_PRE:-40} bench/run-tls-plan.sh lc || exit 2
      wait_idle; reclaim_gate ;;
    summary) python3 -I bench/r11-summary.py ;;
    *) log "buoc khong biet: $step" ;;
  esac
  [ -f $RAW/ABORT ] && { log "ABORT: $(cat $RAW/ABORT)"; exit 2; }
done
log "xong: $*"
