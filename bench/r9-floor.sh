#!/bin/bash
# Vong 9, phan B: san do thu hoi dia cua `ceph df`. Ghi N object 4 MiB vao pack.data.rep3 (ten r9ctl.*), xoa bang rados rm,
# roi lay mau moi ~0,5 s: (a) rados ls dem object con lai, (b) bluestore allocated that cua 6 OSD HDD (perf dump, tuc thi),
# (c) used cua pool theo `ceph df`. In moc thoi gian (giay tu luc rados rm xong) khi moi chi so ve <= moc + 5% luong ghi.
#   bench/r9-floor.sh [N=400]
set -uo pipefail
N=${1:-400}; CE="sudo docker exec go-rgw-ceph-1"; POOL=pack.data.rep3; OSDS="0 1 2 3 4 5"
out=${OUT:-/var/tmp/go-rgw-r9-raw/floor-$(date +%H%M%S)}; mkdir -p $(dirname $out)
alloc() { local t=0 o v; for o in $OSDS; do v=$($CE ceph daemon osd.$o perf dump bluestore 2>/dev/null | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["bluestore"]["allocated"])') ; t=$((t+v)); done; echo $t; }
used() { $CE ceph df -f json | python3 -I -c 'import json,sys; d=json.load(sys.stdin); print([p["stats"]["bytes_used"] for p in d["pools"] if p["name"]==sys.argv[1]][0])' $POOL; }
cnt() { $CE sh -c "rados -p $POOL ls | grep -c '^r9ctl\\.'" ; }
$CE sh -c "head -c 4194304 /dev/urandom > /tmp/r9ctl.bin; seq 1 $N | xargs -P16 -I{} rados -p $POOL put r9ctl.{} /tmp/r9ctl.bin"
sleep 40
A0=$(alloc); U0=$(used); echo "ghi xong: allocated=$A0 used=$U0 count=$(cnt)"
tw0=$(date +%s.%N)
$CE sh -c "seq 1 $N | xargs -P16 -I{} rados -p $POOL rm r9ctl.{}"
trm=$(date +%s.%N); echo "rados rm xong sau $(python3 -I -c "print(round($trm-$tw0,2))") s"
echo "t_s count allocated used" > $out
for i in $(seq 1 60); do
  now=$(date +%s.%N); a=$(alloc); u=$(used); c=$(cnt)
  echo "$(python3 -I -c "print(round($now-$trm,2))") $c $a $u" >> $out
  sleep 0.3
done
python3 -I - $out $A0 $U0 <<'PY'
import sys
rows=[l.split() for l in open(sys.argv[1])][1:]
a0,u0=float(sys.argv[2]),float(sys.argv[3])
# moc truoc khi ghi khong co o day; dung gia tri cuoi cung lam day
a_end=float(rows[-1][2]); u_end=float(rows[-1][3]); wr_a=a0-a_end; wr_u=u0-u_end
def first(col,end,wr):
    for r in rows:
        if float(r[col])<=end+0.05*wr: return float(r[0])
print("count==0 luc:", next((float(r[0]) for r in rows if r[1]=="0"), None))
print("bluestore allocated ve day luc:", first(2,a_end,wr_a))
print("ceph df used ve day luc:", first(3,u_end,wr_u))
PY
$CE sh -c "rados -p $POOL ls | grep '^r9ctl\\.' | xargs -r -P16 -n 50 rados -p $POOL rm; rm -f /tmp/r9ctl.bin"
