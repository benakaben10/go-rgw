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
# Gateway chay voi deploy/dev/packgw.yaml hien co (lanes 4, batch_bytes 4 MiB, max_blob_mib 16 o bucket obj-*-r3); script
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
GWSFX=${GWSFX:-r3}   # r3: bucket ack hdd (obj-*-r3); ssd: bucket ack ssd (obj-*-ssd, vong 4)
declare -A BK=([gw-2s]=obj-w2-$GWSFX [gw-5s]=obj-w5-$GWSFX [gw-30s]=obj-w30-$GWSFX [rgw-2s]=rgw-obj-w2-r3 [rgw-5s]=rgw-obj-w5-r3 [rgw-30s]=rgw-obj-w30-r3)
declare -A MIN=([2s]=200000 [5s]=500000 [30s]=3000000) MAX=([2s]=267000 [5s]=667000 [30s]=4000000) WT=([2s]=15 [5s]=6 [30s]=1)

# loadargs <he> <tai>: doi so bucket/kich thuoc cua s3bench
loadargs() {
  local s=${1%http} obj      # gwhttp dung bucket cua gw
  case $2 in
    W2) obj=2s;; W5) obj=5s;; W30) obj=30s;;
    WMIX) local m=""; for obj in 2s 5s 30s; do m="$m,${BK[$s-$obj]}=${MIN[$obj]}-${MAX[$obj]}@${WT[$obj]}"; done; echo "-mix ${m#,}"; return;;
    *) echo "tai la gi: $2" >&2; return 1;;
  esac
  echo "-bucket ${BK[$s-$obj]} -size ${MIN[$obj]} -maxsize ${MAX[$obj]}"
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
  ( while :; do echo "$(date +%s.%N) $(cut -d' ' -f1 /proc/loadavg)"; sleep 5; done ) > "$RAW/$t.load" 2>/dev/null &
  P_LOAD=$!
  ( while :; do echo "T $(date +%s.%N)"; for id in $($DC ps -q packgw); do ip=$(sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id)
      echo "G ${id:0:12} $($DC exec -T dev curl -s -m 3 http://$ip:8080/_packgw/metrics | awk '/^packgw_wal_(pending_bytes|oldest_pending_seconds) /{printf "%s ", $2}')"; done
    echo "D $($CE ceph df -f json 2>/dev/null | python3 -I -c 'import json,sys; d=json.load(sys.stdin); print([p["stats"]["bytes_used"] for p in d["pools"] if p["name"]=="pack.wal"][0], d["stats_by_class"]["ssd"]["total_used_raw_bytes"])' 2>/dev/null)"; sleep 5; done ) > "$RAW/$t.wal" 2>/dev/null &
  P_WAL=$!
}
sample_stop() { pkill -P $P_IOSTAT 2>/dev/null; pkill -P $P_DSTAT 2>/dev/null; kill $P_IOSTAT $P_DSTAT ${P_LOAD:-} ${P_WAL:-} 2>/dev/null; wait $P_IOSTAT $P_DSTAT ${P_LOAD:-} ${P_WAL:-} 2>/dev/null || true; }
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
    echo "C $id"; $DC exec -T dev curl -s http://$ip:8080/_packgw/metrics | grep -E '^packgw_(requests_total|rados_op_seconds_count|blob_|put_register_|wal_|get_)'
  done > "$1"
}

# ---- chay mot lan do: s3bench trong container dev + chup bo dem + lay mau ----
watchdog() { # $1 nhan s3bench: dung s3bench neu may con < MINFREE GB
  while sleep 15; do
    trunc_logs
    local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
    if [ "$free" -lt "$MINFREE" ]; then log "DUNG: may con ${free}G < ${MINFREE}G, dung s3bench $1"; echo disk > "$RAW/ABORT"; $DC exec -T dev pkill -f -- "-label $1( |\$)" ; return; fi
  done
}
body() { # $1 tag $2 he $3 tai $4... doi so s3bench them
  local tag=$1 s=$2 ld=$3; shift 3
  local gs=""
  if [ -n "${GWSAMPLE:-}" ] && [ ${s%http} = gw ]; then   # lay mau metric gateway moi 200 ms (chan doan vong 6)
    local ips; ips=$(for id in $($DC ps -q packgw); do sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id; done)
    python3 -I bench/r5-gwsample.py "$RAW/$tag.gws" ${GWSAMPLE_S:-75} $ips & gs=$!
  fi
  date +%s.%N > "$RAW/$tag.win"
  $DC exec -T dev /tmp/s3bench -endpoint "${EP[$s]}" -cacert $CA $(loadargs $s $ld) -json /src/$CL -label $tag "$@" > "$RAW/$tag.out" 2>&1
  date +%s.%N >> "$RAW/$tag.win"
  [ -n "$gs" ] && { kill $gs 2>/dev/null; wait $gs 2>/dev/null; }
  tail -1 "$RAW/$tag.out" | cut -c1-400
}
ensure_disk() { # quy tac dia: truoc moi luot ghi, may con < ENSURE_GB (90) thi xoa du lieu do + thu hoi dia
  local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
  [ "$free" -ge ${ENSURE_GB:-90} ] && return 0
  log "may con ${free}G < ${ENSURE_GB:-90}G: xoa du lieu do va thu hoi dia truoc khi ghi"
  RECLAIM_BELOW=999 purge_all
  free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
  [ "$free" -ge ${ENSURE_GB:-90} ] || { log "DUNG: sau thu hoi van con ${free}G"; echo disk > "$RAW/ABORT"; exit 2; }
}
run1() { # $1 tag $2 he $3 tai $4... doi so s3bench them
  local tag=$1 s=$2
  ensure_disk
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
  $DC restart -t 40 packgw >/dev/null 2>&1; sleep 10
  for c in 2s 5s 30s; do
    $CE sh -c "rados -p pack.wal ls | grep '^wal\.blob\.obj-$c-ssd\.' | xargs -r -P 16 -n 200 rados -p pack.wal rm; rados -p pack.data.rep3 ls | grep '^blob\.obj-$c-ssd\.' | xargs -r -P 16 -n 200 rados -p pack.data.rep3 rm; rados -p pack.index ls | grep -E '^(idx|sources)\.obj-$c-ssd\.|^manifest\.obj-$c-ssd\$' | xargs -r -P 16 -n 200 rados -p pack.index rm"
    $CE sh -c "rados -p pack.data.rep3 ls | grep '^blob\.obj-$c-r3\.' | xargs -r -P 16 -n 200 rados -p pack.data.rep3 rm; rados -p pack.index ls | grep -E '^(idx|sources)\.obj-$c-r3\.|^manifest\.obj-$c-r3\$' | xargs -r -P 16 -n 200 rados -p pack.index rm"
  done
  local pat=""
  for c in 2s 5s 30s; do b=rgw-obj-$c-r3
    m=$($CE radosgw-admin bucket stats --bucket $b 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)["marker"])') && pat="$pat|^${m}_"
  done
  [ -n "$pat" ] && $CE sh -c "rados -p rgw.data.rep3 ls | grep -E '${pat#|}' | xargs -r -P 96 -n 100 rados -p rgw.data.rep3 rm"
  for c in 2s 5s 30s; do $CE radosgw-admin bucket rm --bucket rgw-obj-$c-r3 --purge-objects --bypass-gc >/dev/null 2>&1 || true; done
  $DC exec -T dev go run ./tools/devseed >/dev/null
  $DC restart -t 40 packgw >/dev/null 2>&1; gw_wait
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


# ---- vong 3: cong nhieu (loadavg 1 phut < GATE_LOAD truoc moi o) ----
GATE_LOAD=${GATE_LOAD:-6}; GATE_MAX=${GATE_MAX:-1800}; GATE_MAX_SHORT=${GATE_MAX_SHORT:-300}; EXT_RETRY=${EXT_RETRY:-6}
gate() { # $1 tag: cho >= 60 s sau o truoc va loadavg < GATE_LOAD; toi da GATE_MAX (GATE_MAX_SHORT neu 2 o truoc deu het gio). Dat GATE_NOISY, GATE_LOAD0, GATE_WAIT
  local t0 now l last=0 max=$GATE_MAX streak=0
  [ -f "$RAW/last_end" ] && last=$(cat "$RAW/last_end"); [ -f "$RAW/gate_streak" ] && streak=$(cat "$RAW/gate_streak")
  [ "$streak" -ge 2 ] && max=$GATE_MAX_SHORT
  t0=$(date +%s); GATE_NOISY=0
  while :; do
    now=$(date +%s); l=$(cut -d' ' -f1 /proc/loadavg)
    echo "$now $l" >> "$RAW/gate.log"
    if [ $((now-last)) -ge 60 ] && awk -v l=$l -v m=$GATE_LOAD 'BEGIN{exit !(l<m)}'; then break; fi
    [ $((now-t0)) -ge $max ] && { GATE_NOISY=1; break; }
    sleep 10
  done
  GATE_LOAD0=$l; GATE_WAIT=$((now-t0))
  if [ $GATE_NOISY = 1 ]; then echo $((streak+1)) > "$RAW/gate_streak"; else echo 0 > "$RAW/gate_streak"; fi
  log "cong nhieu $1: load1=$l cho ${GATE_WAIT}s noisy=$GATE_NOISY"
}
flush_wait() { # $1 tag: dem giay cho den khi pending_bytes cua ca 3 gateway = 0 (toi da 300 s), ghi $RAW/$1.fw; dem object wal.* con lai
  local t0=$(date +%s) id ip p n
  while :; do
    p=0; for id in $($DC ps -q packgw); do ip=$(sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id)
      p=$((p + $($DC exec -T dev curl -s http://$ip:8080/_packgw/metrics | awk '/^packgw_wal_pending_bytes /{printf "%d", $2}'))); done
    [ "$p" = 0 ] && break; [ $(( $(date +%s) - t0 )) -ge 300 ] && break; sleep 1
  done
  n=$($CE rados -p pack.wal ls | wc -l)
  echo "$(( $(date +%s) - t0 )) $p $n" > "$RAW/$1.fw"; log "flush not $1: $(cat $RAW/$1.fw) (giay, pending byte con, so object wal.*)"
}
# step_cell: bien CELL_TAG CELL_SYS (gw|rgw) CELL_LOAD CELL_ARGS (doi so s3bench) CELL_PURGE (1) CELL_PRE (lenh chay sau cong, truoc khi do)
# Do lai mot lan (nhan <tag>-retry) neu cong da yen luc dau ma CPU ngoai (host tru container cua cum) > EXT_RETRY nhan
step_cell() {
  local tag=$CELL_TAG try t
  for try in 1 2; do
    t=$tag; [ $try = 2 ] && t=$tag-retry
    gate "$t"
    [ -n "${CELL_PRE:-}" ] && eval "$CELL_PRE"
    run1 "$t" $CELL_SYS $CELL_LOAD $CELL_ARGS
    [ "$CELL_SYS" = gw ] && [ "$GWSFX" = ssd ] && flush_wait "$t"
    python3 -I bench/r3-noise.py "$RAW" "$t" $GATE_NOISY $GATE_LOAD0 $GATE_WAIT $EXT_RETRY >> $RES-noise.jsonl; local rc=$?
    tail -1 $RES-noise.jsonl | cut -c1-300
    [ "${CELL_PURGE:-1}" = 1 ] && purge_all
    date +%s > "$RAW/last_end"
    [ $rc = 3 ] && [ $try = 1 ] || break
    log "NHIEU giua o $t: do lai"
  done
}
# step_ingest: bien INGEST_TAG INGEST_SYS INGEST_LOAD INGEST_N: nap N object (vong kin 256 ket noi), luu key o /tmp/$INGEST_TAG.keys trong dev; khong do, khong xoa
step_ingest() {
  log "nap $INGEST_N object $INGEST_LOAD vao $INGEST_SYS (key: $INGEST_TAG)"
  $DC exec -T dev /tmp/s3bench -endpoint "${EP[$INGEST_SYS]}" -cacert $CA $(loadargs $INGEST_SYS $INGEST_LOAD) -c 256 -d 30m -n $INGEST_N -keys /tmp/$INGEST_TAG.keys -label ingest-$INGEST_TAG 2>&1 | tail -1 | cut -c1-300
  wait_idle
}


# ---- L1/L2 (het han): bien LC_TAG LC_SYS (gw|rgw) LC_LOAD (W2|WMIX) LC_MODE (L1|L2) LC_GIB (6) LC_RATE (L2: object/s) LC_DUR (L2: giay) ----
# Gateway: tools/expirybench ghi vao pack.data.rep3 (dong ho gia, tham so blob = G3), job het han cua gateway xoa.
# RGW: s3bench ghi vao rgw-lcx-*-r3 (rep3), lifecycle 1 ngay + --rgw-lc-debug-interval=10, "lc process --bucket" song song moi bucket,
# kem "gc process" moi 30 s (rgw_gc_obj_min_wait 300 s cua prod). Thu hoi = used cua pool (ceph df) / raw HDD (ceph df stats_by_class) tro ve moc.
G3PARAMS="-lanes 16 -batch 4194304 -maxblob 16777216 -policy pack -spill 1 -align 4096"
pool_used() { $CEPH df -f json | python3 -I -c 'import json,sys; d=json.load(sys.stdin); n=sys.argv[1]; print([p["stats"]["bytes_used"] for p in d["pools"] if p["name"]==n][0], d["stats_by_class"]["hdd"]["total_used_raw_bytes"])' "$1"; }
lc_n() { python3 -I -c 'import sys; g=float(sys.argv[2])*2**30; print(int(g/(233500 if sys.argv[1]=="W2" else 477400)))' "$1" "$2"; }
lc_mixarg() { # cac doi so ghi cua s3bench cho RGW
  if [ $1 = W2 ]; then echo "-bucket rgw-lcx-2s-r3 -size 200000 -maxsize 267000"
  else echo "-mix rgw-lcx-2s-r3=200000-267000@15,rgw-lcx-5s-r3=500000-667000@6,rgw-lcx-30s-r3=3000000-4000000@1"; fi
}
lc_buckets() { [ $1 = W2 ] && echo rgw-lcx-2s-r3 || echo "rgw-lcx-2s-r3 rgw-lcx-5s-r3 rgw-lcx-30s-r3"; }
lc_poll() { # $1 tag $2 pool $3 B0 (pool) $4 R0 (raw) $5 Bw $6 Rw $7 t0: ghi $RAW/$1.space (epoch pool raw) toi khi ca hai tro ve moc, toi da 2400 s; in "return_pool return_raw" (giay tu t0, - neu khong)
  local tp=- tr=- now u p r
  while :; do
    now=$(date +%s.%N); read -r p r < <(pool_used $2); echo "$now $p $r" >> "$RAW/$1.space"
    [ $tp = - ] && python3 -I -c 'import sys; b0,bw,p=map(float,sys.argv[1:4]); sys.exit(0 if p<=b0+0.05*(bw-b0) else 1)' $3 $5 $p && tp=$(python3 -I -c "print(round($now-$7,1))")
    [ $tr = - ] && python3 -I -c 'import sys; b0,bw,p=map(float,sys.argv[1:4]); sys.exit(0 if p<=b0+0.05*(bw-b0) else 1)' $4 $6 $r && tr=$(python3 -I -c "print(round($now-$7,1))")
    [ $tp != - ] && [ $tr != - ] && break
    [ $(python3 -I -c "print(int($now-$7))") -ge 2400 ] && break
    sleep 3
  done
  echo "$tp $tr"
}
rgw_gcloop() { while :; do $CE radosgw-admin gc process >/dev/null 2>&1; sleep 30; done; }
rgw_remaining() { local b n=0; for b in $(lc_buckets $1); do n=$((n + $($CE radosgw-admin bucket stats --bucket $b | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["usage"].get("rgw.main",{}).get("num_objects",0))'))); done; echo $n; }
rgw_gc_pending() { $CE radosgw-admin gc list --include-all 2>/dev/null | python3 -I -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo -1; }
lc_write() { # ghi du lieu het han; dat LC_N, LC_BYTES
  local ld=$LC_LOAD tag=$LC_TAG
  LC_N=$(lc_n $ld $LC_GIB)
  if [ $LC_SYS = gw ]; then
    local mix="200000-267000@1"; [ $ld = WMIX ] && mix="200000-267000@15,500000-667000@6,3000000-4000000@1"
    $DC exec -T dev rm -f /tmp/go-expire-$tag
    $DC exec -T dev /tmp/expirybench -pool pack.data.rep3 -n $LC_N -mix $mix -c 256 $G3PARAMS ${LC_WAVES:+-waves $LC_WAVES -wavegap ${LC_WAVEGAP:-40s}} -wait /tmp/go-expire-$tag > "$RAW/$tag.eb" 2>&1 &
    LC_BG=$!
    for _ in $(seq 1 900); do grep -q 'ghi xong' "$RAW/$tag.eb" && break; sleep 2; done
    grep 'ghi ' "$RAW/$tag.eb" | head -1 | cut -c1-300
  else
    local ep=${EP[rgw]}
    $DC exec -T dev /tmp/s3bench -endpoint "$ep" -cacert $CA $(lc_mixarg $ld) -c 256 -d 40m -n $LC_N -label lcwrite-$tag 2>&1 | tail -1 | cut -c1-250
    local b; for b in $(lc_buckets $ld); do $DC exec -T dev /tmp/s3bench -endpoint https://rgw1:443 -cacert $CA -mode lc1 -bucket $b >/dev/null; done
  fi
}
lc_start() { # khong chan: gateway = chay job (touch file); RGW = "lc process" lap lai + gc process moi 30 s
  local tag=$LC_TAG ld=$LC_LOAD
  if [ $LC_SYS = gw ]; then
    $DC exec -T dev touch /tmp/go-expire-$tag
  else
    rgw_gcloop & LC_GCP=$!
    ( local b pids n r=0
      while :; do
        r=$((r+1)); pids=()
        for b in $(lc_buckets $ld); do $CE radosgw-admin lc process --bucket $b --rgw-lc-debug-interval=10 >/dev/null 2>&1 & pids+=($!); done
        wait "${pids[@]}"
        n=$(rgw_remaining $ld); [ "$n" = 0 ] && break; [ $r -ge 12 ] && break
      done
      echo "LC_END $(date +%s.%N) runs=$r remaining=$n" > "$RAW/$tag.del" ) &
    LC_LCP=$!
  fi
}
lc_finish() { # cho job / LC xong
  if [ $LC_SYS = gw ]; then wait $LC_BG; grep -E 'JOB_|job het han|RESULT' "$RAW/$LC_TAG.eb" > "$RAW/$LC_TAG.del"; else wait $LC_LCP; fi
}
lc_gc_wait() { # RGW: cho hang doi GC rong (toi da 40 phut tu luc goi), ghi GC_EMPTY vao .del
  local tag=$LC_TAG t=$(date +%s) n
  for _ in $(seq 1 240); do n=$(rgw_gc_pending); [ "$n" = 0 ] && break; sleep 10; done
  echo "GC_EMPTY $(date +%s.%N) pending=$n" >> "$RAW/$tag.del"
  kill $LC_GCP 2>/dev/null; wait $LC_GCP 2>/dev/null
}
lcbody() { # trong measure
  local tag=$LC_TAG pool=pack.data.rep3 t0 ret td sb
  [ $LC_SYS = rgw ] && pool=rgw.data.rep3
  date +%s.%N > "$RAW/$tag.win"; t0=$(date +%s.%N)
  if [ $LC_MODE = L2 ]; then
    $DC exec -T dev /tmp/s3bench -endpoint "${EP[$LC_SYS]}" -cacert $CA $(loadargs $LC_SYS $LC_LOAD) -c 256 -d ${LC_DUR}s -rate $LC_RATE -interval 30s -json /src/$CL -label $tag > "$RAW/$tag.out" 2>&1 &
    sb=$!
    sleep ${LC_PRE:-120}
    td=$(date +%s.%N); echo "$td" > "$RAW/$tag.tdel"
    lc_start; lc_finish
    echo "$(date +%s.%N)" >> "$RAW/$tag.tdel"       # het job / LC
    [ $LC_SYS = rgw ] && lc_gc_wait
    echo "$(date +%s.%N)" >> "$RAW/$tag.tdel"       # GC rong (RGW) / nhu tren
    wait $sb
    ret="- -"
  else
    td=$t0; echo "$td" > "$RAW/$tag.tdel"
    lc_start
    ret=$(lc_poll $tag $pool $LC_B0 $LC_R0 $LC_BW $LC_RW $td)
    lc_finish
    echo "$(date +%s.%N)" >> "$RAW/$tag.tdel"
    [ $LC_SYS = rgw ] && lc_gc_wait
  fi
  echo "$ret" > "$RAW/$tag.ret"
  date +%s.%N >> "$RAW/$tag.win"
}
step_lc() {
  local tag=$LC_TAG pool=pack.data.rep3 free
  [ $LC_SYS = rgw ] && pool=rgw.data.rep3
  free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); log "== $tag ($LC_SYS $LC_LOAD $LC_MODE ${LC_GIB} GiB), may con ${free}G"
  [ "$free" -ge ${ENSURE_GB:-90} ] || { log "may con ${free}G < ${ENSURE_GB:-90}G: xoa du lieu do + thu hoi dia truoc"; RECLAIM_BELOW=999 purge_all; }
  gate "$tag"
  read -r LC_B0 LC_R0 < <(pool_used $pool)
  lc_write
  wait_idle; sleep 20
  read -r LC_BW LC_RW < <(pool_used $pool)
  log "pool $pool: $LC_B0 -> $LC_BW byte; raw HDD $LC_R0 -> $LC_RW"
  echo "$LC_B0 $LC_BW $LC_R0 $LC_RW $LC_N" > "$RAW/$tag.base"
  [ $LC_MODE = L1 ] && { sleep 30; }          # cum that ranh truoc khi xoa
  gate "$tag-del"; local gn=$GATE_NOISY gl=$GATE_LOAD0 gw=$GATE_WAIT
  sample_start "$tag"; measure "$tag" lcbody; sample_stop
  python3 -I bench/r3-noise.py "$RAW" "$tag" $gn $gl $gw 99 >> $RES-noise.jsonl; tail -1 $RES-noise.jsonl | cut -c1-300
  echo "$tag $(cat $RAW/$tag.ret) | $(cat $RAW/$tag.del | tr '\n' ' ')" | cut -c1-400
  # don: gateway het sach (job), RGW: bucket rong; xoa du lieu cua cac o do chen
  [ $LC_MODE = L2 ] && purge_all
  date +%s > "$RAW/last_end"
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
    check) step_check;; cell) step_cell;; lc) step_lc;; ingest) step_ingest;; diag) step_diag ${s#*:};; cal) step_cal ${s#*:};; sus) step_sus ${s#*:};;
    purge) purge_all;; reclaim) bench/prodlike-reclaim.sh;;
    summary) python3 bench/tls-summary.py;;
    *) log "buoc khong biet: $s";;
  esac
  [ -f "$RAW/ABORT" ] && { log "DUNG: $(cat $RAW/ABORT)"; exit 2; }
done
log "xong: $STEPS"
