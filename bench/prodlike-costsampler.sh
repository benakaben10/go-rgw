#!/bin/bash
# Lay mau cost.usage cua iocost (thoi gian thiet bi theo mo hinh, micro giay) cua cgroup container ceph
# tren 6 HDD gia lap moi 5 s: "<epoch> <usage hdd0> ... <usage hdd5>". bench/prodlike-osd.py dung file nay
# de tinh "iocost busy %" = phan ngan sach thiet bi da dung (100% = HDD gia lap bao hoa).
OUT=${1:-/var/tmp/go-rgw-prodlike-raw/costusage.log}
mm=(); for i in 0 1 2 3 4 5; do mm+=($(lsblk -dno MAJ:MIN $(readlink -f /dev/gorgw-hdd$i) | tr -d ' ')); done
cg=/sys/fs/cgroup/system.slice/docker-$(sudo docker inspect go-rgw-ceph-1 --format '{{.Id}}').scope/io.stat
while :; do
  line="$(date +%s.%N)"
  for m in "${mm[@]}"; do u=$(grep "^$m " $cg | grep -o 'cost.usage=[0-9]*' | cut -d= -f2); line="$line ${u:-0}"; done
  echo "$line"; sleep 5
done >> "$OUT"
