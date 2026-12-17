#!/bin/bash
# Lan do theo docs/TEST-PLAN.md qua TLS: 3 gateway sau HAProxy (https://haproxy:443) so voi 3 RGW tu phuc vu TLS
# (https://rgw1:443, rgw2, rgw3; client chia deu ket noi, khong HAProxy). Chay TUAN TU, khong song song hai he.
# Tai: W2 (200-267 KB), W5 (500-667 KB), W30 (3-4 MB), WMIX (ba co cung luc, moi co mot bucket, ti le so object 15:6:1).
# Cach dung: bench/run-tls-plan.sh [buoc...]     (mac dinh: check roi, voi tung tai trong LOADS, cal va sus)
#   check          kiem tra TLS, PUT/GET hai he, ket noi chia deu cho 3 RGW, HAProxy chia deu cho 3 gateway
#   cal:<tai>      hieu chuan: PUT vong kin CAL_C ket noi (256), CAL_D (60 s), CAL_N lan (1) -> object/s toi da moi he
#   sus:<tai>      P3 va P4: PUT nhip co dinh SUS_MIN phut (10) o SUS_PCTS (50 80) % cong suat toi da cua HE CHAM HON,
#                  CUNG MOT NHIP cho hai he; moi phut mot dong ket qua (s3bench -interval 1m)
#   diag:<tai>     chan doan thu tu va TLS: PUT nhip 50% DIAG_MIN phut (3) lan luot rgw, gw (https), gwhttp (HAProxy :8080 khong TLS), rgw, gw;
#                  loai tru thien lech "he chay truoc" va do chi phi TLS/HAProxy. Khong phai mot buoc cua plan.
#   purge          xoa du lieu o ca hai he (+ thu hoi dia neu may con < RECLAIM_BELOW GB)
#   reclaim        bench/prodlike-reclaim.sh
#   summary        python3 bench/tls-summary.py
# <tai> = W2 W5 W30 WMIX. Vi du: bench/run-tls-plan.sh cal:W2 sus:W2 ; LOADS="W5 WMIX" bench/run-tls-plan.sh
# Bien moi truong:
#   PREFIX (tls-baseline)   tien to file ket qua: bench/results/$PREFIX.jsonl (client), $PREFIX-osd.jsonl, $PREFIX-gw.jsonl,
#                           mau tho 5 s (iostat, docker stats, ...) o $RAW (mac dinh /var/tmp/go-rgw-$PREFIX-raw)
#   CAL_FROM               tien to file ket qua lay cong suat toi da cho "sus" (mac dinh $PREFIX); dung de chay lai voi nhip cua lan lay moc
#   SUS_RATE_<tai>_<pct>   ep nhip (object/s) cho mot o, bo qua cong suat do duoc
#   SYSTEMS (gw rgw)       he nao chay; SUS_MIN, SUS_PCTS, CAL_D, CAL_C, CAL_N, MINFREE (40 GB), RECLAIM_BELOW (100 GB)
# Gateway chay voi deploy/dev/packgw.yaml hien co (lanes 4, batch_bytes 4 MiB, max_blob_mib 16 o bucket clip-*-r3); script
# KHONG sua cau hinh gateway. Khoa S3 dev lay mac dinh cua s3bench (khong in ra log). Dung ngay (ma 2) khi HEALTH_ERR,
# OSD down hoac may con < MINFREE GB; khi do cung dung s3bench dang chay.
set -uo pipefail
PREFIX=${PREFIX:-tls-baseline}
RAW=${RAW:-/var/tmp/go-rgw-$PREFIX-raw}; MINFREE=${MINFREE:-40}; RECLAIM_BELOW=${RECLAIM_BELOW:-100}   # truoc khi source (lib dung ${RAW:-...})
source "$(dirname "$0")/prodlike-lib.sh"      # cd ve goc repo; measure, snap, sampler_*, check, dropcache, log
RES=bench/results/$PREFIX; CL=$RES.jsonl; OSDJ=$RES-osd.jsonl; GWJ=$RES-gw.jsonl
CAL_FROM=${CAL_FROM:-$PREFIX}
CA=/src/dev/tls/out/ca.crt
LOADS=${LOADS:-W2 W5 W30 WMIX}; SYSTEMS=${SYSTEMS:-gw rgw}
CAL_C=${CAL_C:-256}; CAL_D=${CAL_D:-60s}; CAL_N=${CAL_N:-1}
SUS_MIN=${SUS_MIN:-10}; SUS_PCTS=${SUS_PCTS:-50 80}; SUS_C=${SUS_C:-256}
declare -A EP=([gw]="https://haproxy:443" [rgw]="https://rgw1:443,https://rgw2:443,https://rgw3:443" [gwhttp]="http://haproxy:8080")   # gwhttp: chi cho diag (khong TLS)
declare -A BK=([gw-2s]=clip-2s-r3 [gw-5s]=clip-5s-r3 [gw-30s]=clip-30s-r3 [rgw-2s]=rgw-clip-2s-r3 [rgw-5s]=rgw-clip-5s-r3 [rgw-30s]=rgw-clip-30s-r3)
declare -A MIN=([2s]=200000 [5s]=500000 [30s]=3000000) MAX=([2s]=267000 [5s]=667000 [30s]=4000000) WT=([2s]=15 [5s]=6 [30s]=1)

# loadargs <he> <tai>: doi so bucket/kich thuoc cua s3bench
loadargs() {
  local s=${1%http} clip      # gwhttp dung bucket cua gw
  case $2 in
    W2) clip=2s;; W5) clip=5s;; W30) clip=30s;;
    WMIX) local m=""; for clip in 2s 5s 30s; do m="$m,${BK[$s-$clip]}=${MIN[$clip]}-${MAX[$clip]}@${WT[$clip]}"; done; echo "-mix ${m#,}"; return;;
    *) echo "tai la gi: $2" >&2; return 1;;
  esac
  echo "-bucket ${BK[$s-$clip]} -size ${MIN[$clip]} -maxsize ${MAX[$clip]}"
}

# ---- bo lay mau them (ngoai measure): iostat -x 5 s cho HDD va SSD gia lap, docker stats, CPU may chu, iocost cost.usage ----
sample_start() { # $1 tag
  local t=$1
  ( iostat -dxk 5 ${HDD[@]} ${FASTD[@]} | while IFS= read -r l; do case "$l" in Device*) echo "T $(date +%s.%N)";; esac; echo "$l"; done ) > "$RAW/$t.iostat" 2>/dev/null &
  P_IOSTAT=$!
  ( while :; do echo "T $(date +%s.%N)"; sudo docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' \
      $(sudo docker ps --format '{{.Names}}' | grep -E '^go-rgw-(packgw-[0-9]+|rgw[123]-1|haproxy-1|ceph-1|dev-1)$') 2>/dev/null
    echo "H $(head -1 /proc/stat)"; sleep 1; done ) > "$RAW/$t.dstats" 2>/dev/null &
  P_DSTAT=$!
}
sample_stop() { pkill -P $P_IOSTAT 2>/dev/null; pkill -P $P_DSTAT 2>/dev/null; kill $P_IOSTAT $P_DSTAT 2>/dev/null; wait $P_IOSTAT $P_DSTAT 2>/dev/null || true; }
cost_start() {
  local mm=() i; for i in 0 1 2 3 4 5; do mm+=($(lsblk -dno MAJ:MIN $(readlink -f /dev/gorgw-hdd$i) | tr -d ' ')); done
  local cg=/sys/fs/cgroup/system.slice/docker-$(sudo docker inspect go-rgw-ceph-1 --format '{{.Id}}').scope/io.stat
  ( while :; do line="$(date +%s.%N)"; for m in "${mm[@]}"; do u=$(grep "^$m " $cg | grep -o 'cost.usage=[0-9]*' | cut -d= -f2); line="$line ${u:-0}"; done; echo "$line"; sleep 5; done ) >> "$RAW/costusage.log" 2>/dev/null &
  P_COST=$!
}

# ---- bo dem gateway (503, so request moi instance) ----
gwsnap() { # $1 file
  local id ip
  for id in $($DC ps -q packgw); do
    ip=$(sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id)
    echo "C $id"; $DC exec -T dev curl -s http://$ip:8080/_packgw/metrics | grep -E '^packgw_(requests_total|rados_op_seconds_count|blob_|put_register_)'
  done > "$1"
}

# ---- chay mot lan do: s3bench trong container dev + chup bo dem + lay mau ----
watchdog() { # $1 nhan s3bench: dung s3bench neu may con < MINFREE GB
  while sleep 15; do
    local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
    if [ "$free" -lt "$MINFREE" ]; then log "DUNG: may con ${free}G < ${MINFREE}G, dung s3bench $1"; echo disk > "$RAW/ABORT"; $DC exec -T dev pkill -f -- "-label $1( |\$)" ; return; fi
  done
}
body() { # $1 tag $2 he $3 tai $4... doi so s3bench them
  local tag=$1 s=$2 ld=$3; shift 3
  date +%s.%N > "$RAW/$tag.win"
  $DC exec -T dev /tmp/s3bench -endpoint "${EP[$s]}" -cacert $CA $(loadargs $s $ld) -json /src/$CL -label $tag "$@" > "$RAW/$tag.out" 2>&1
  date +%s.%N >> "$RAW/$tag.win"
  tail -1 "$RAW/$tag.out" | cut -c1-400
}
run1() { # $1 tag $2 he $3 tai $4... doi so s3bench them
  local tag=$1 s=$2
  [ ${s%http} = gw ] && gwsnap "$RAW/$tag.gw.pre"
  watchdog "$tag" & local wd=$!
  sample_start "$tag"
  measure "$tag" body "$@"
  sample_stop; kill $wd 2>/dev/null; wait $wd 2>/dev/null
  if [ ${s%http} = gw ]; then gwsnap "$RAW/$tag.gw.post"; python3 bench/prodlike-gwstat.py "$RAW" "$tag" >> $GWJ && tail -1 $GWJ | cut -c1-300; fi
  [ -f "$RAW/ABORT" ] && { log "DUNG: $(cat $RAW/ABORT)"; exit 2; }
}

# ---- xoa du lieu (CHI dev) ----
gw_wait() { # cho ca 3 gateway tra loi health
  local id ip n
  for _ in $(seq 1 60); do
    n=0; for id in $($DC ps -q packgw); do ip=$(sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id)
      [ "$($DC exec -T dev curl -s -o /dev/null -w '%{http_code}' http://$ip:8080/_packgw/health)" = 200 ] && n=$((n+1)); done
    [ $n -ge 3 ] && break; sleep 2
  done; sleep 8
}
purge_all() {
  local c b m
  $DC restart packgw >/dev/null 2>&1; sleep 10
  for c in 2s 5s 30s; do
    $CE sh -c "rados -p pack.data.rep3 ls | grep '^blob\.clip-$c-r3\.' | xargs -r -P 16 -n 200 rados -p pack.data.rep3 rm; rados -p pack.index ls | grep -E '^(idx|cams)\.clip-$c-r3\.|^manifest\.clip-$c-r3\$' | xargs -r -P 16 -n 200 rados -p pack.index rm"
  done
  local pat=""
  for c in 2s 5s 30s; do b=rgw-clip-$c-r3
    m=$($CE radosgw-admin bucket stats --bucket $b 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)["marker"])') && pat="$pat|^${m}_"
  done
  [ -n "$pat" ] && $CE sh -c "rados -p rgw.data.rep3 ls | grep -E '${pat#|}' | xargs -r -P 96 -n 100 rados -p rgw.data.rep3 rm"
  for c in 2s 5s 30s; do $CE radosgw-admin bucket rm --bucket rgw-clip-$c-r3 --purge-objects --bypass-gc >/dev/null 2>&1 || true; done
  $DC exec -T dev go run ./tools/devseed >/dev/null
  $DC restart packgw >/dev/null 2>&1; gw_wait
  log "da xoa du lieu cua 3 bucket gateway va 3 bucket RGW"
  local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
  [ "$free" -ge "$RECLAIM_BELOW" ] || { log "may con ${free}G < ${RECLAIM_BELOW}G: thu hoi dia"; bench/prodlike-reclaim.sh; }
  wait_idle; df -h / | tail -1
}
wait_idle() { # cho HDD ranh (<100 IO trong 10 s) va HEALTH khong ERR, toi da 10 phut
  local a b i
  for i in $(seq 1 60); do
    a=$(blkstat | awk '/^hdd/{s+=$2+$6} END{print s}'); sleep 10; b=$(blkstat | awk '/^hdd/{s+=$2+$6} END{print s}')
    [ $((b-a)) -lt 100 ] && { log "HDD ranh sau $((i*10)) s"; return; }
  done; log "CANH BAO: HDD chua ranh sau 10 phut"
}

# ---- cac buoc ----
get_cap() { # $1 he $2 tai: object/s lon nhat cua cal-<he>-<tai> trong file ket qua CAL_FROM
  python3 - bench/results/$CAL_FROM.jsonl "cal-$1-$2" <<'PY'
import json, sys
v = [json.loads(l)['ops_per_s'] for l in open(sys.argv[1]) if json.loads(l)['label'].startswith(sys.argv[2] + '-r')]
print(max(v) if v else 0)
PY
}
step_check() {
  log "== kiem tra TLS va chia ket noi"
  local h
  for h in haproxy rgw1 rgw2 rgw3; do
    echo -n "$h: "; $DC exec -T dev sh -c "echo | openssl s_client -connect $h:443 -CAfile $CA -tls1_3 2>&1 | grep -E 'Protocol|Cipher is|Server public key|Verif' | tr -s ' ' | tr '\n' ';'"; echo
  done
  local asok c; declare -A before
  for c in 1 2 3; do before[$c]=$(rgw_req $c); done
  gwsnap "$RAW/check.gw.pre"
  # PUT va GET qua TLS o ca hai he
  for s in gw rgw; do
    local lbl=check-$s
    $DC exec -T dev /tmp/s3bench -endpoint "${EP[$s]}" -cacert $CA $(loadargs $s W2) -c 30 -n 300 -d 60s -keys /tmp/check-$s.keys -label $lbl | tail -1 | python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print("PUT", d["label"], "ok", d["ok"], "loi", d["errors"], "endpoint_ops", d.get("endpoint_ops"))'
    $DC exec -T dev /tmp/s3bench -mode get -endpoint "${EP[$s]}" -cacert $CA $(loadargs $s W2 | cut -d' ' -f1-2) -c 30 -n 300 -d 60s -keys /tmp/check-$s.keys -label ${lbl}-get | tail -1 | python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print("GET", d["label"], "ok", d["ok"], "loi", d["errors"], "endpoint_ops", d.get("endpoint_ops"))'
  done
  gwsnap "$RAW/check.gw.post"
  for c in 1 2 3; do echo "rgw$c: so request phia RGW +$(( $(rgw_req $c) - ${before[$c]} ))"; done
  python3 - "$RAW/check.gw.pre" "$RAW/check.gw.post" <<'PY'
import re, sys
def load(p):
    out, cur = {}, None
    for l in open(p):
        f = l.split()
        if f[0] == 'C': cur = f[1][:12]; out[cur] = 0
        elif f[0].startswith('packgw_requests_total{') and 'op="put"' in f[0] and 'code="200"' in f[0]: out[cur] += float(f[1])
    return out
a, b = load(sys.argv[1]), load(sys.argv[2])
print("gateway: PUT 200 moi instance:", [int(b[k] - a.get(k, 0)) for k in sorted(b)])
PY
  purge_all
}
rgw_req() { sudo docker exec go-rgw-rgw$1-1 sh -c 'for f in $(ls -t /var/run/ceph/*.asok); do ceph daemon $f perf dump 2>/dev/null && break; done' | python3 -c 'import json,sys; print(int(json.load(sys.stdin)["rgw"]["req"]))'; }

step_cal() { # $1 tai
  local ld=$1 s r
  for r in $(seq 1 $CAL_N); do for s in $SYSTEMS; do
    run1 cal-$s-$ld-r$r $s $ld -c $CAL_C -d $CAL_D
    purge_all
  done; done
}
step_sus() { # $1 tai
  local ld=$1 pct s cg cr slow rate v
  cg=$(get_cap gw $ld); cr=$(get_cap rgw $ld)
  slow=$(python3 -c "print(min($cg,$cr) if min($cg,$cr)>0 else max($cg,$cr))")
  log "cong suat toi da $ld: gateway $cg, RGW $cr object/s; he cham hon: $slow"
  for pct in $SUS_PCTS; do
    v=SUS_RATE_${ld}_$pct; rate=${!v:-$(python3 -c "print(round($slow*$pct/100, 2))")}
    for s in $SYSTEMS; do
      log "P$([ $pct = 50 ] && echo 3 || echo 4) $s $ld $pct%: $rate object/s, $SUS_MIN phut"
      run1 sus-$s-$ld-$pct $s $ld -c $SUS_C -d $((SUS_MIN*60))s -rate $rate -interval 60s
      purge_all
    done
  done
}

step_diag() { # $1 tai
  local ld=$1 s dn cg cr slow rate
  cg=$(get_cap gw $ld); cr=$(get_cap rgw $ld)
  slow=$(python3 -c "print(min($cg,$cr))"); rate=$(python3 -c "print(round($slow*0.5, 2))")
  dn=0   # khong dung i: snap/blkstat cua prodlike-lib.sh ghi de i toan cuc
  for s in rgw gw gwhttp rgw gw; do
    dn=$((dn+1))
    log "diag $dn: $s $ld $rate object/s, ${DIAG_MIN:-3} phut"
    run1 diag-$s-$ld-$dn $s $ld -c $SUS_C -d $(( ${DIAG_MIN:-3}*60 ))s -rate $rate -interval 60s
    purge_all
  done
}

# ---- khoi dong ----
$DC exec -T dev sh -c 'cd /src && nice -n 10 go build -o /tmp/s3bench ./tools/s3bench' || { echo "khong build duoc s3bench"; exit 1; }
rm -f "$RAW/ABORT"
SET_SCRUB=0
$CEPH osd dump | grep -q '^flags.*noscrub' || { $CEPH osd set noscrub >/dev/null; $CEPH osd set nodeep-scrub >/dev/null; SET_SCRUB=1; }
cost_start
cleanup() { kill $P_COST 2>/dev/null; [ $SET_SCRUB = 1 ] && { $CEPH osd unset noscrub >/dev/null; $CEPH osd unset nodeep-scrub >/dev/null; }; true; }
trap cleanup EXIT
STEPS=${*:-check}
[ -z "${*:-}" ] && { STEPS="check"; for l in $LOADS; do STEPS="$STEPS cal:$l sus:$l"; done; }
for s in $STEPS; do
  log "######## buoc $s"
  case ${s%%:*} in
    check) step_check;; diag) step_diag ${s#*:};; cal) step_cal ${s#*:};; sus) step_sus ${s#*:};;
    purge) purge_all;; reclaim) bench/prodlike-reclaim.sh;;
    summary) python3 bench/tls-summary.py;;
    *) log "buoc khong biet: $s";;
  esac
  [ -f "$RAW/ABORT" ] && { log "DUNG: $(cat $RAW/ABORT)"; exit 2; }
done
log "xong: $STEPS"
