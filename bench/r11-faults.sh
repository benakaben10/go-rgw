#!/bin/bash
# Vong 11: ban sao r5-faults.sh (DUR, STOP_DUR ngan de giu host >= 65 GB). Thu loi vong 5 (ack: ssd, ap luc nguoc o vong kin 256 ket noi). Moi kich ban: ghi moi key da nhan 200 vao file, sau khi on dinh
# GET lai tat ca: yeu cau 0 mat, 0 sai, khong con object wal.* mo coi.
#   bench/r5-faults.sh kill <n>     SIGKILL mot gateway luc PUT bao hoa (256 ket noi, khong gioi han nhip), 20 s sau khi bat dau
#   bench/r5-faults.sh stop <n>     SIGSTOP mot gateway STOP_S (90) s (> lock_ttl 30 s) roi SIGCONT, giua luc ghi
#   bench/r5-faults.sh osd <n> <id> dung tien trinh OSD <id> (6-8 SSD, 0-5 HDD) luc ghi roi khoi dong lai, cho active+clean
# Chi dung/khoi dong lai tien trinh; khong doi cau hinh OSD, khong xoa/mkfs. Quy tac dia: truoc moi luot <90G thi xoa du lieu do + thu hoi; sau luot xoa ngay.
set -uo pipefail
cd "$(dirname "$0")/.."
mode=$1; n=$2; osd=${3:-6}
DC="sudo docker compose"; CE="sudo docker exec go-rgw-ceph-1"; WT="$DC exec -T dev /tmp/waltest"
C=${C:-256}; RATE=${RATE:-5000}; DUR=${DUR:-70}; STOP_S=${STOP_S:-90}
victim=${VICTIM:-go-rgw-packgw-$((1 + n % 3))}
tag=f-$mode$n; ok=/tmp/ok-$tag; log() { echo "[$(date -u +%T)] $*"; }
export RAW=${RAW:-/var/tmp/go-rgw-r11-raw}; mkdir -p $RAW
# watchdog 2 s: duoi 40 GB thi dung waltest cua minh (ten chinh xac)
( while :; do f=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); echo "$(date +%s) $f" >> $RAW/free.log; [ "${f:-99}" -lt 40 ] && { echo "$(date +%s) DUNG-SAN $f" >> $RAW/watchdog.log; $DC exec -T dev pkill -x waltest; echo disk > $RAW/ABORT; }; sleep 2; done ) 2>/dev/null & WDP=$!
trap 'kill $WDP 2>/dev/null' EXIT
free() { df -BG --output=avail / | tail -1 | tr -dc 0-9; }
cleanup() { GWSFX=ssd PREFIX=r11-faults RECLAIM_BELOW=${RECLAIM_BELOW:-90} bench/run-tls-plan.sh purge 2>&1 | tail -2; }
[ "$(free)" -ge ${NEEDFREE:-90} ] || { log "may con $(free)G < 90G: thu hoi truoc"; RECLAIM_BELOW=999 cleanup; }
log "free host: $(free)G"
$DC exec -T dev rm -f $ok
$DC exec -T dev sh -c 'cd /src && go build -o /tmp/waltest ./tools/waltest' || exit 1
vid=$(sudo docker inspect -f '{{.Id}}' $victim | cut -c1-12)
[ $mode = osd ] && dur=$DUR || dur=$DUR
[ $mode = stop ] && dur=${STOP_DUR:-$((STOP_S + 60))}
log "$tag: nan nhan $victim ($vid) osd=$osd; ghi $C ket noi, ${dur}s"
$WT put -ok $ok -prefix $tag -rate $RATE -d ${dur}s -c $C > $RAW/$tag.put 2>&1 &
pp=$!
sleep ${KILL_AT:-20}
case $mode in
  kill) sudo docker kill $victim >/dev/null; log "SIGKILL $victim";;
  stop) sudo docker kill -s SIGSTOP $victim >/dev/null; log "SIGSTOP $victim"; sleep $STOP_S; sudo docker kill -s SIGCONT $victim >/dev/null; log "SIGCONT $victim";;
  osd)  $CE pkill -f "^ceph-osd -i $osd\$"; log "da dung osd.$osd"; sleep 30; $CE ceph-osd -i $osd; log "da khoi dong lai osd.$osd";;
esac
wait $pp; cat $RAW/$tag.put | tail -3
[ $mode = kill ] && { log "cho 40 s roi khoi dong lai $victim"; sleep 40; sudo docker start $victim >/dev/null; sleep 20; }
for _ in $(seq 1 90); do
  h=$($CE ceph pg stat 2>/dev/null); st=$($CE ceph osd stat -f json | python3 -I -c 'import json,sys;d=json.load(sys.stdin);print(d["num_up_osds"],d["num_osds"])')
  echo "$h" | grep -q "active+clean" && ! echo "$h" | grep -qE "degraded|peering|recover|undersized|remapped|backfill" && [ "$st" = "9 9" ] && break; sleep 5
done
log "pg: $h; osd up/total: $st"
log "cho flush het (toi da 4 phut)"
for _ in $(seq 1 120); do w=$($CE rados -p pack.wal ls | wc -l); [ "$w" = 0 ] && break; sleep 2; done
log "object wal.* con lai: $w"
log "GET lai tat ca key 200"
$DC exec -T dev wc -l $ok | tail -1
$WT verify -ok $ok -c 32 > $RAW/$tag.verify 2>&1; tail -4 $RAW/$tag.verify
# WAL cua blob dang mo cua gateway song la binh thuong (xoa khi blob dong); mo coi = con lai sau khi tat em ca 3 gateway
log "wal.* truoc khi tat em gateway (blob dang mo): $($CE rados -p pack.wal ls | wc -l)"
$DC restart -t 60 packgw >/dev/null 2>&1; sleep 30
w=$($CE rados -p pack.wal ls | wc -l); log "wal.* MO COI sau khi tat em 3 gateway: $w"; [ "$w" = 0 ] || $CE rados -p pack.wal ls | head -5
cp $RAW/$tag.verify bench/results/r11-$tag.verify.txt 2>/dev/null
cleanup
