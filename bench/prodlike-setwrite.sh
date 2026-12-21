#!/bin/bash
# Doi tre ghi cua dm-delay tren 6 HDD gia lap khi cum dang chay (suspend/reload/resume, khong mat du lieu).
# bench/prodlike-setwrite.sh <write_ms> [read_ms]  (mac dinh prodlike: 9 9)
set -euo pipefail
W=${1:?write_ms}; R=${2:-9}
for i in 0 1 2 3 4 5; do
  n=gorgw-hdd$i-lat; t=$(sudo dmsetup table $n); set -- $t   # 0 len delay dev off rms dev off wms
  sudo dmsetup suspend $n
  sudo dmsetup reload $n --table "0 $2 delay $4 $5 $R $7 $8 $W"
  sudo dmsetup resume $n
done
sudo dmsetup table | grep gorgw-hdd
