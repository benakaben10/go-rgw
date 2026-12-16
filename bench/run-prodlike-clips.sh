#!/bin/bash
# Clip camera 2 s / 5 s / 30 s tren replica 3: packgw (pack.data.rep3) so voi RGW (placement rep3).
# docs/REPORT-prodlike.md muc 11. Dung lai ham do cua bench/prodlike-lib.sh (measure, dropcache, ...).
# Cach dung: bench/run-prodlike-clips.sh [buoc...]
#   put:2s put:5s put:30s   PUT c=64 va c=256, 60 s, 3 gateway; ROUNDS lan. Moi lan: batch 1 MiB (gw + rgw),
#                           roi blob.batch_bytes 4 MiB (chi gw, clip 2 s va 5 s), clip 30 s them bucket blob 64 MiB.
#                           Sau lan 1: GET nguoi (3 lan xen ke) tren key vua ghi. Xoa du lieu sau moi lan.
#   onegw                   1 gateway, c=256: RSS va 503 cua bo dem PUT theo lop kich thuoc (clip 2 s, clip 30 s)
#   sus:2s sus:5s sus:30s   tai co dinh 10 phut (10 x 60 s) o 50% va 80% object/s toi da cua packgw rep3
#   lanes:2s lanes:5s       quet blob.lanes 4/8/16 x batch_bytes 1/4 MiB, c=64 va 256, 1 va 3 gateway (LANE_GWS, LANE_CS, LANE_LANES, LANE_BATCH)
#   expimpact               PUT clip 2 s trong luc job het han xoa ~235 blob 64 MiB
#   reclaim                 tra dia trong cho may (bench/prodlike-reclaim.sh)
# Bien: ROUNDS (2), SUS_BATCH_<clip> (byte), SUS_LANES, SUS_GWS, SUS_SUFFIX (hau to nhan) cho tai co dinh, SUS_TARGETS ("gw", them "rgw" neu can),
#   SUS_MAX_<gw|rgw>_<clip> (object/s toi da; mac dinh lay tu ket qua put).
# Ket qua: bench/results/prodlike-clips.jsonl (client), prodlike-clips-osd.jsonl (HDD/OSD), prodlike-clips-gw.jsonl
#   (503, so lan append, RSS cua packgw). Bang: python3 bench/prodlike-clips-summary.py
# Dung ngay (ma 2) khi HEALTH_ERR, OSD down hoac may con < 40 GB.
set -uo pipefail
MINFREE=${MINFREE:-40}
source "$(dirname "$0")/prodlike-lib.sh"
RES=${RES:-bench/results/prodlike-clips}
OSDJ=$RES-osd.jsonl; CL=$RES.jsonl; GWJ=$RES-gw.jsonl
ROUNDS=${ROUNDS:-2}
CFG=deploy/dev/packgw.yaml
declare -A MIN=([2s]=130000 [5s]=330000 [30s]=2000000) MAX=([2s]=270000 [5s]=670000 [30s]=4000000)
declare -A COLDKEYS=([2s]=5000 [5s]=3000 [30s]=1000) SUSC=([2s]=256 [5s]=256 [30s]=64)
eval "$(sed -n '/^gw_purge()/,/^}/p' bench/run-prodlike-all.sh)"
rgw_purge() { # $1 bucket (CHI dev): "bucket rm --purge-objects" chi xoa ~20 object/s tren HDD, nen xoa thang object RADOS
  local m; m=$($CE radosgw-admin bucket stats --bucket $1 | python3 -c 'import json,sys; print(json.load(sys.stdin)["marker"])') || return   # song song truoc
  $CE sh -c "rados -p rgw.data.rep3 ls | grep '^${m}_' | xargs -r -P 96 -n 100 rados -p rgw.data.rep3 rm"
  $CE radosgw-admin bucket rm --bucket $1 --purge-objects --bypass-gc >/dev/null 2>&1 || true
  $DC exec -T dev go run ./tools/devseed >/dev/null; log "da xoa va tao lai $1"
}

# set_gw <so instance> <batch_bytes> [lanes=4]: sua blob.batch_bytes va blob.lanes (ghi tai cho, giu inode cua bind mount)
# roi khoi dong lai packgw
CUR=""
set_gw() {
  local lanes=${3:-4}
  [ "$CUR" = "$1:$2:$lanes" ] && return
  python3 - "$CFG" "$2" "$lanes" <<'PY'
import re, sys
p, v, l = sys.argv[1:4]; s = open(p).read()
s, n = re.subn(r'(?m)^(  batch_bytes: )\d+', r'\g<1>' + v, s); assert n == 1
s, n = re.subn(r'(?m)^(  lanes: )\d+', r'\g<1>' + l, s); assert n == 1
open(p, 'w').write(s)
PY
  $DC up -d --scale packgw=$1 packgw >/dev/null 2>&1; $DC restart packgw >/dev/null 2>&1; sleep 20
  CUR="$1:$2:$lanes"; log "packgw x$1, batch_bytes=$2, lanes=$lanes"
}
gwsnap() { # $1 file: RSS (/proc tren may chu) + metric cua tung instance packgw
  local id pid ip
  for id in $($DC ps -q packgw); do
    pid=$(sudo docker inspect -f '{{.State.Pid}}' $id); ip=$(sudo docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $id)
    echo "C $id"; sudo grep -E '^Vm(RSS|HWM):' /proc/$pid/status
    $DC exec -T dev curl -s http://$ip:8080/_packgw/metrics | grep -E '^packgw_(requests_total|rados_op_seconds_count)'
  done > "$1"
}
rss_start() { # $1 tag: VmRSS (kB) cua tung instance moi 2 s
  local pids=""; for id in $($DC ps -q packgw); do pids="$pids $(sudo docker inspect -f '{{.State.Pid}}' $id)"; done
  ( while :; do l="$(date +%s)"; for p in $pids; do l="$l $(awk '/^VmRSS:/{print $2}' /proc/$p/status 2>/dev/null)"; done; echo "$l"; sleep 2; done ) > "$RAW/$1.rss" 2>/dev/null &
  RSSP=$!
}
# cmeasure <tag> <lenh...>: measure + bo dem packgw (503, append, RSS)
cmeasure() {
  local tag=$1; shift
  gwsnap "$RAW/$tag.gw.pre"; rss_start "$tag"
  measure "$tag" "$@"
  kill $RSSP 2>/dev/null; wait $RSSP 2>/dev/null || true
  gwsnap "$RAW/$tag.gw.post"
  python3 bench/prodlike-gwstat.py "$RAW" "$tag" >> $GWJ && tail -1 $GWJ
}
put() { # $1 tag $2 bucket $3 clip $4 c [$5 file key]
  cmeasure $1 s3b -json /src/$CL -mode put -bucket $2 -size ${MIN[$3]} -maxsize ${MAX[$3]} -c $4 -d ${PUTDUR:-60s} ${5:+-keys $5} -label $1
}
# Xoa du lieu cua mot co clip (CHI dev). BlueStore khong ghi lai vao vung vua giai phong nen anh dia (sparse) cu lon them:
# khi may con < RECLAIM_BELOW GB thi tra dia bang bench/prodlike-reclaim.sh (khoi dong lai tung OSD, ~vai phut).
purge_clip() {
  local clip=$1
  gw_purge clip-$clip-r3 pack.data.rep3; [ $clip = 30s ] && gw_purge clip-30s-r3b64 pack.data.rep3
  rgw_purge rgw-clip-$clip-r3
  sleep 20
  local free; free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9)
  [ "$free" -ge ${RECLAIM_BELOW:-100} ] || { bench/prodlike-reclaim.sh; sleep 30; }
  df -h / | tail -1
}
step_put() { # $1 clip
  local clip=$1 r c
  for r in $(seq 1 $ROUNDS); do
    set_gw 3 1048576
    for c in 64 256; do
      put put-gw-$clip-c$c-b1-r$r clip-$clip-r3 $clip $c /tmp/clip-gw-$clip-c$c.keys
      put put-rgw-$clip-c$c-r$r rgw-clip-$clip-r3 $clip $c /tmp/clip-rgw-$clip-c$c.keys
      [ $clip = 30s ] && put put-gw-$clip-c$c-B64-r$r clip-30s-r3b64 $clip $c /tmp/clip-gwB64-$clip-c$c.keys
    done
    if [ $clip != 30s ] || [ -n "${BATCH4_30S:-}" ]; then
      set_gw 3 4194304
      for c in 64 256; do put put-gw-$clip-c$c-b4-r$r clip-$clip-r3 $clip $c; done
      set_gw 3 1048576
    fi
    [ $r = 1 ] && step_cold $clip
    purge_clip $clip
  done
}
step_cold() { # GET nguoi: drop cache, moi key mot lan, 32 dong thoi, 3 gateway; 3 lan xen ke
  local clip=$1 rep t l b
  local T="gw:clip-$clip-r3 rgw:rgw-clip-$clip-r3"; [ $clip = 30s ] && T="$T gwB64:clip-30s-r3b64"
  $DC exec -T dev sh -c "for l in gw rgw gwB64; do cat /tmp/clip-\$l-$clip-c*.keys > /tmp/clip-\$l-$clip.keys 2>/dev/null; wc -l /tmp/clip-\$l-$clip.keys; done"
  for rep in 1 2 3; do for t in $T; do l=${t%%:*}; b=${t#*:}
    dropcache
    cmeasure cold-$l-$clip-$rep s3b -json /src/$CL -mode get -once -maxkeys ${COLDKEYS[$clip]} -bucket $b -c 32 -d 10m -keys /tmp/clip-$l-$clip.keys -label cold-$l-$clip-$rep
  done; done
}
step_onegw() { # 1 gateway nhan ca 256 ket noi: RSS so voi 256 x 8 MiB (bo dem cu) va 503 do het ngan sach
  set_gw 1 1048576
  put one-gw-2s-c256-b1 clip-2s-r3 2s 256
  put one-gw-2s-c64-b1 clip-2s-r3 2s 64
  put one-gw-30s-c256-b1 clip-30s-r3 30s 256     # 256 x 4 MiB = dung bang ngan sach 1 GiB
  set_gw 1 4194304
  put one-gw-2s-c256-b4 clip-2s-r3 2s 256
  set_gw 3 1048576
  purge_clip 2s; purge_clip 30s
}
maxops() { python3 - $CL "$1" <<'PY'
import json, sys
print(max([json.loads(l)['ops_per_s'] for l in open(sys.argv[1]) if json.loads(l)['label'].startswith(sys.argv[2])] or [0]))
PY
}
sus_loop() { # $1 nhan $2 bucket $3 clip $4 rate: 10 phut, moi phut mot dong ket qua
  local i free
  for i in 1 2 3 4 5 6 7 8 9 10; do
    free=$(df -BG --output=avail / | tail -1 | tr -dc 0-9); [ "$free" -ge "$MINFREE" ] || { log "DUNG: may con ${free}G"; return 1; }
    s3b -json /src/$CL -mode put -bucket $2 -size ${MIN[$3]} -maxsize ${MAX[$3]} -c ${SUSC[$3]} -d 60s -rate $4 -label $1-m$i
  done
}
step_sus() { # $1 clip: 50% va 80% object/s toi da (lay tu cac lan put cung cau hinh)
  local clip=$1 t pct max rate b ref v
  v=SUS_BATCH_$clip; local batch=${!v:-1048576} lanes=${SUS_LANES:-4} sfx=${SUS_SUFFIX:-}
  set_gw ${SUS_GWS:-3} $batch $lanes
  for t in ${SUS_TARGETS:-gw}; do
    if [ $t = gw ]; then b=clip-$clip-r3; ref=put-gw-$clip-c; else b=rgw-clip-$clip-r3; ref=put-rgw-$clip-c; fi
    v=SUS_MAX_${t}_$clip; max=${!v:-$(maxops $ref)}
    for pct in ${SUS_PCTS:-50 80}; do
      rate=$(python3 -c "print(round($max*$pct/100, 2))")
      log "sustained $t $clip $pct%: max $max object/s -> $rate object/s (batch_bytes $batch, lanes $lanes)"
      cmeasure sus-$t-$clip-$pct$sfx sus_loop sus-$t-$clip-$pct$sfx $b $clip $rate
      purge_clip $clip
    done
  done
}
step_lanes() { # $1 clip: quet blob.lanes x batch_bytes (sau khi co pickLane: chon lan it viec nhat), 1 va 3 gateway
  local clip=$1 g c l bm
  for g in ${LANE_GWS:-1 3}; do for c in ${LANE_CS:-64 256}; do
    put lane-rgw-$clip-c$c-g$g rgw-clip-$clip-r3 $clip $c
    for l in ${LANE_LANES:-4 8 16}; do for bm in ${LANE_BATCH:-1 4}; do
      set_gw $g $((bm << 20)) $l
      put lane-${g}gw-$clip-c$c-l$l-b$bm clip-$clip-r3 $clip $c
    done; done
    set_gw 3 1048576 4; purge_clip $clip
  done; done
}
step_expimpact() { # PUT clip 2 s (c=64, 20 s) khi khong co va khi co job het han dang xoa ~235 blob 64 MiB (5.000 x 3 MB, rep3)
  local v=SUS_BATCH_2s; set_gw 3 ${!v:-1048576} ${SUS_LANES:-4}
  $DC exec -T dev sh -c 'go build -o /tmp/expirybench ./tools/expirybench; rm -f /tmp/go-expire'
  ( $DC exec -T dev /tmp/expirybench -pool pack.data.rep3 -n ${EXPN:-5000} -size 3000000 -c 64 -wait /tmp/go-expire > $RAW/clips-expimpact.txt 2>&1 ) &
  local eb=$!
  until grep -q "ghi xong" $RAW/clips-expimpact.txt 2>/dev/null || ! kill -0 $eb 2>/dev/null; do sleep 2; done; sleep 30
  PUTDUR=20s put exp-put-2s-khong-job clip-2s-r3 2s 64
  ( sleep ${EXPDELAY:-12}; $DC exec -T dev touch /tmp/go-expire ) &   # measure chup bo dem ~7 s truoc khi s3bench chay
  PUTDUR=20s put exp-put-2s-trong-luc-job clip-2s-r3 2s 64
  wait $eb; cat $RAW/clips-expimpact.txt | tee -a $RES-expiry.txt
  purge_clip 2s
}
step_reclaim() { bench/prodlike-reclaim.sh; }
$DC exec -T dev sh -c 'go build -o /tmp/s3bench ./tools/s3bench'
pgrep -f prodlike-costsampler.sh >/dev/null || { nohup bench/prodlike-costsampler.sh >/dev/null 2>&1 & }
rm -f "$RAW/ABORT"
for s in ${*:-put:2s put:5s put:30s onegw sus:2s sus:5s sus:30s reclaim}; do
  log "######## buoc $s"; step_${s%%:*} $(echo "$s" | grep -o ':.*' | tr -d :) || log "buoc $s tra ma loi"
  [ -f "$RAW/ABORT" ] && { log "DUNG: $(cat $RAW/ABORT)"; exit 2; }
done
log "xong: $*"
