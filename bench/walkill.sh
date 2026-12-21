#!/bin/bash
# Thu ben vung ack: ssd tren stack that (docs/REPORT-prodlike.md muc 16).
#   bench/walkill.sh kill <lan> [container]   PUT nhip vua, SIGKILL mot gateway giua chung, GET lai moi key da 200
#   bench/walkill.sh term <lan> [container]   nhu tren nhung SIGTERM (docker stop -t 60, khoi dong lai binh thuong)
# Ket qua: so key 200, mat, sai; WAL mo coi sau thoi gian thu hoi (WAIT_RECOVER, mac dinh 100 s).
set -uo pipefail
cd "$(dirname "$0")/.."
mode=$1; n=$2; victim=${3:-go-rgw-packgw-$((3 + n % 3))}
RATE=${RATE:-100}; DUR=${DUR:-40s}; WAIT_RECOVER=${WAIT_RECOVER:-100}
DC="sudo docker compose"; CE="sudo docker exec go-rgw-ceph-1"; WT="$DC exec -T dev /tmp/waltest"
ok=/tmp/ok-$mode$n; log() { echo "[$(date -u +%T)] $*"; }
$DC exec -T dev rm -f $ok
vid=$(sudo docker inspect -f '{{.Id}}' $victim | cut -c1-12)   # hostname = 12 ky tu dau cua id, nam trong ten instance
log "$mode lan $n: nan nhan $victim ($vid)"
$WT put -ok $ok -prefix $mode$n -rate $RATE -d $DUR -c 64 > /tmp/put-$mode$n.out 2>&1 &
pp=$!
sleep 15
if [ $mode = kill ]; then sudo docker kill $victim >/dev/null; else sudo docker stop -t 60 $victim >/dev/null; fi
log "da $mode $victim; WAL cua no luc nay: $($CE rados -p pack.wal ls | grep -c "\.$vid" )"
wait $pp; cat /tmp/put-$mode$n.out
log "GET ngay (gateway nan nhan van tat)"; $WT verify -ok $ok -c 32 | tail -6
log "cho thu hoi ${WAIT_RECOVER}s"; sleep $WAIT_RECOVER
log "WAL mo coi cua $vid sau thu hoi: $($CE rados -p pack.wal ls | grep -c "\.$vid")"
sudo docker start $victim >/dev/null; sleep 25
log "GET sau khi khoi dong lai nan nhan"; $WT verify -ok $ok -c 32 | tail -6
log "WAL con lai (tat ca): $($CE rados -p pack.wal ls | wc -l); cua $vid: $($CE rados -p pack.wal ls | grep -c "\.$vid")"
