#!/bin/bash
# Vong 11: chuoi sau P2 (cho tien trinh run-r11.sh p2 xong): p1, p4, g2, l2, roi thu loi kill/stop. Moi buoc tu kiem tra dia (MARGIN 42 GB, san 40 GB).
cd "$(dirname "$0")/.."
export RAW=/var/tmp/go-rgw-r11-raw RECLAIM_BELOW=999 MINFREE=40
while pgrep -f 'bench/run-r11.sh p2' >/dev/null; do sleep 10; done
free() { df -BG --output=avail / | tail -1 | tr -dc 0-9; }
faultdur() { python3 -I -c 'import sys; f=float(sys.argv[1]); print(int(min(55,(f-42)*1024/400)))' $(free); }   # tai ~400 MB/s ghi vat ly
for st in "$@"; do
  echo "[$(date -u +%T)] ######## r11-all $st"
  [ -f $RAW/STOPLOW ] && { echo "dung: nen trong qua thap"; exit 3; }
  case $st in
    p1|p4|g2|l2) bench/run-r11.sh $st > bench/results/r11-log-$st.txt 2>&1 ;;
    kill|stop)
      D=$(faultdur); [ "$D" -lt 40 ] && { echo "BO O thu loi $st: may con $(free)G"; continue; }
      echo "thu loi $st: tai ${D}s, may con $(free)G"
      if [ $st = kill ]; then NEEDFREE=0 KILL_AT=15 DUR=$D bench/r11-faults.sh kill 1; else NEEDFREE=0 KILL_AT=15 DUR=$D STOP_DUR=$D STOP_S=90 bench/r11-faults.sh stop 1; fi > bench/results/r11-log-fault-$st.txt 2>&1
      f=$(free); [ "$f" -lt 55 ] && { echo "nen sau thu loi $f < 55: dung" > $RAW/STOPLOW; } ;;
  esac
done
echo "[$(date -u +%T)] r11-all xong: $*"
