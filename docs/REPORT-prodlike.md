# Báo cáo: benchmark packgw và RGW trên cụm dev giả lập cụm prod

Ngày đo: 2026-12-15. Cụm: dev 1 máy, `CLUSTER_PROFILE=prodlike` (`dev/cluster/disks.sh`, `dev/cluster/start.sh`).
Số liệu thô: `bench/results/prodlike-*`, bảng tổng hợp sinh tự động: `bench/results/prodlike-summary.txt` (`python3 bench/prodlike-summary.py`).
Chạy lại toàn bộ: `bench/run-prodlike-all.sh` (từng bước: `bench/run-prodlike-all.sh m4put getcold ...`).
Bổ sung 2026-12-16: object 200-267 KB, 5 s, 30 s trên replica 3 (mục 11); sau quyết định chỉ dùng replica 3 (`docs/DESIGN-rep3.md`), mục 11 thay cho các khuyến nghị EC ở mục 9.

## 1. Mục tiêu

Các số đo trước đây (`docs/RESULTS.md`) dùng cụm dev với HDD giả lập "nhanh" (trễ đọc 4 ms, ghi 1 ms), DB/WAL của OSD HDD trên NVMe riêng,
failure domain `osd` và cấu hình RGW mặc định. Cụm prod khác ở những điểm ảnh hưởng trực tiếp tới kết quả: DB/WAL nằm ngay trên HDD,
failure domain `host`, pool dữ liệu RGW là replica 3, và RGW chạy cấu hình riêng (257 shard index, ...). Mục tiêu:

1. Dựng lại cụm dev cho giống prod nhất có thể trên một máy, có thể tái lập bằng script.
2. Chạy lại mọi kịch bản (PUT, GET nguội, tải trộn 90/10, hết hạn, số object/omap) để so packgw với RGW trên cụm giống prod.
3. Thêm kịch bản tải nguá»n ghi thực tế: object 2–4 MB, mỗi nguá»n ghi một object mỗi 30 s.
4. Đưa ra khuyến nghị cấu hình cho prod và các bước đo tiếp trên prod.

## 2. Cấu hình prod và cách giả lập

### 2.1 Bảng so sánh

| Hạng mục | Prod (người dùng đo) | Cụm dev cũ (`docs/RESULTS.md`) | Cụm dev giả lập prod (mới) |
| --- | --- | --- | --- |
| Ceph | 19.2.7 | 19.2.7 | 19.2.7 |
| Máy / OSD HDD | 6 host × 60 HDD WD Ultrastar WUH722020BL5204 20 TB SAS 7200 vòng (360 OSD) | 1 máy, 6 OSD HDD giả lập | 1 máy, 6 OSD HDD giả lập, **mỗi OSD là một host ảo** `gorgw-h0..h5` |
| OSD nhanh (index/meta) | 2 SSD mỗi host (12 OSD), class `ssd` | 3 "NVMe" class `nvme` | 3 OSD class **`ssd`** ở 3 host ảo khác nhau (`gorgw-h0..h2`) |
| DB/WAL của OSD HDD | **nằm ngay trên HDD** (`bluefs_dedicated_db=0`) | NVMe riêng (`/dev/gorgw-db*`) | **nằm trên HDD giả lập** (`bluefs_dedicated_db=0`, đã kiểm `ceph osd metadata`) |
| BlueStore | mặc định (prefer_deferred 64K, min_alloc 4K, max_blob 64K) | mặc định | mặc định (không đổi) |
| Failure domain | `host` | `osd` | **`host`** (EC 4+2 cần đúng 6 host) |
| Pool dữ liệu RGW | replica 3 trên class hdd | EC 4+2 (placement mặc định) + replica 3 (placement `rep3`) | như cũ: EC 4+2 (stripe 4 KiB mặc định) và replica 3; **so sánh chính dùng replica 3 như prod** |
| Pool packgw | (chưa có) | `pack.data.ec42su64`, `pack.data.rep3`, index trên NVMe | `pack.data.ec42su64` (EC 4+2 stripe_unit 64 KiB), `pack.data.rep3` (blob 16 MiB), `pack.index` trên ssd |
| Cấu hình RGW | `rgw_obj_stripe_size` 8 MiB, `rgw_override_bucket_index_max_shards` 257, `rgw_lc_max_worker` 6, `rgw_lc_max_wp_worker` 64, `rgw_lc_max_objs` 10240, `rgw_lifecycle_work_time` 14:00-23:59, `rgw_gc_max_concurrent_io` 64, `rgw_gc_max_objs` 1024, `rgw_gc_obj_min_wait` 300, `rgw_gc_processor_period` 1200, `rgw_bucket_index_max_aio` 512, `rgw_thread_pool_size` 4096, `objecter_inflight_ops` 8192, `objecter_inflight_op_bytes` 2 GiB, `rgw_max_concurrent_requests` 20480 | mặc định (`rgw_thread_pool_size` 128, index 11 shard) | **giống prod** (các `rgw_*` ở `[client]` để cả `radosgw-admin lc process` dùng cùng giá trị; thread/objecter ở `[client.rgw.gw]`) |
| Cấu hình OSD | `osd_max_backfills` 6, `osd_recovery_max_active` 4, `osd_max_scrubs` 12 | mặc định | giống prod |
| Số RGW | 12 | 1 | 1 |
| packgw | – | 1 (PUT) / 3 (GET) sau HAProxy | 1 (PUT như cũ) và 3 sau HAProxy |

Trong lúc đo: `noscrub`, `nodeep-scrub` và `noautoscale` được bật để số liệu lặp lại được (prod có scrub chạy nền nên tải thật cao hơn). Sau khi đo đã bỏ `noscrub`/`nodeep-scrub`; `noautoscale` giữ nguyên (do `start.sh` đặt).

### 2.2 HDD giả lập

Mỗi HDD: file → loop (direct-io) → dm-delay (trễ cố định mỗi IO) → loop trên cùng có bộ điều khiển iocost của kernel (mô hình tuyến tính: chi phí IO ngẫu nhiên, IO tuần tự, băng thông).

| Tham số | Dev cũ | Giả lập prod (người dùng duyệt) |
| --- | --- | --- |
| Trễ đọc / ghi (dm-delay) | 4 ms / 1 ms | **9 ms / 9 ms** (giả định **tắt write cache** của ổ: bảo thủ) |
| IOPS ngẫu nhiên (iocost) | 150 | **165** |
| IOPS tuần tự (iocost) | 4000 | 4000 |
| Băng thông (iocost) | 180 MiB/s | **266 MiB/s** |
| `max_sectors_kb` (loop trên cùng) | 128 (mặc định của loop) | **1024** (xem dưới) |
| Scheduler | mq-deadline | mq-deadline |

`max_sectors_kb`: prod dùng 128, nhưng iocost tính chi phí "IO tuần tự" (1/4000 s) cho **mỗi request**, nên với 128 KiB một lần đọc tuần tự 1 MiB bị tính 8 lần và chỉ đạt 177 MiB/s. Đặt 1024 để mô hình cho ra băng thông tuần tự gần prod; đây là tham số của mô hình, không phải của ổ thật.

### 2.3 Kiểm tra bằng fio (chỉ đọc) và osd bench

fio `--readonly --direct=1 --ioengine=libaio`, 30 s mỗi phép, trên `/dev/gorgw-hdd0` trước khi tạo OSD (`bench/prodlike-fio.sh`, `bench/results/prodlike-fio.txt`):

| Phép đo | Prod | Giả lập | Lệch |
| --- | --- | --- | --- |
| randread 4K qd1 | 76 IOPS, p50 12,8 ms, p99 24 ms | 85 IOPS, p50 9,2 ms, p99 10,3 ms | nhanh hơn 12% IOPS; p99 thấp hơn nhiều (không có biến thiên vị trí đầu đọc) |
| randread 4K qd16 | 168 IOPS | 165 IOPS | −2% |
| randread 64K qd4 | 118 IOPS (7,4 MiB/s) | 159 IOPS (10,0 MiB/s) | nhanh hơn 35% (mô hình không có chi phí truyền 64K đủ lớn và coi qd4 như qd16) |
| seq read 1M qd4 | 266 MiB/s | 236 MiB/s | −11% |
| `ceph tell osd.N bench` (ghi 4 MiB) | 165 MiB/s | **54 MiB/s** (osd.0 và osd.3) | **chậm hơn 3 lần** |

Đọc khớp khá tốt ở qd16 và tuần tự; ở độ sâu hàng đợi thấp giả lập lạc quan hơn 10–35%.
**Ghi lớn chậm hơn prod ~3 lần.** Thử giảm trễ ghi xuống 4 ms và 1 ms (đổi bảng dm-delay khi đang chạy, `bench/prodlike-setwrite.sh`, rồi đặt lại 9 ms): osd bench chỉ lên 67 và 74 MiB/s (`bench/results/prodlike-osdbench.txt`).
Trễ ghi không phải nút thắt chính của phép đo này; nhiều khả năng là mô hình iocost tính mỗi lần ghi WAL/RocksDB xen giữa dữ liệu tuần tự như một IO ngẫu nhiên (1/165 s) cộng với chuỗi commit nối tiếp của OSD, trong khi ổ thật (NCQ, có thể bật write cache) ghi các khối này rẻ hơn nhiều (chưa tách riêng được từng phần).
Kết quả 165 MiB/s ở prod cũng gợi ý write cache của ổ prod **có thể đang bật**. Hệ quả: các số đo ghi ở đây (đặc biệt object 2–4 MB) là **cận dưới bi quan** so với prod.

## 3. Phương pháp

- Dựng lại: `sudo dev/cluster/disks.sh down`, xoá ảnh đĩa cũ, `sudo dev/cluster/disks.sh up` (mặc định `CLUSTER_PROFILE=prodlike`), `make cluster-up`,
  `docker compose up -d packgw haproxy`, `go run ./tools/devseed` (bucket + user dev). `tools/m5check` qua HAProxy: 10/10 đạt.
  Cụm cũ vẫn dựng lại được bằng `CLUSTER_PROFILE=legacy` cho cả hai script.
- Client: `tools/s3bench` (giống `bench/run-m4.sh`, `bench/run-m4-get-cold.sh`) và `rgwbench` (`rgw-benchmark`) cho tải trộn, object 2–4 MB và tải cố định; đều chạy trong container `dev`, qua HAProxy. Không vượt 64 request đồng thời mỗi target.
- Mỗi lần đo (`measure` trong `bench/prodlike-lib.sh`): kiểm `ceph health` (dừng nếu `HEALTH_ERR`), mọi OSD up, máy còn ≥ 25 GB; chụp `perf dump` của osd.0–5 và `/sys/block/*/stat` của 6 HDD giả lập trước, lấy mẫu `ceph osd perf` + `/sys/block` mỗi 5 s trong lúc chạy, nghỉ 30 s (để hàng đợi deferred xả xuống HDD) rồi chụp lại. `bench/prodlike-osd.py` tính delta: byte/IO ghi và đọc HDD, `submitted_deferred_writes/_bytes`, `bluefs bytes_written_wal`, `txc_commit_lat`, `op_w_latency`, `commit_latency_ms` (`ceph osd perf`), %util HDD (io_ticks).
- **iocost busy %**: `cost.usage` của cgroup container ceph trên từng HDD (`bench/prodlike-costsampler.sh`) chia thời gian chạy: phần ngân sách thiết bị của mô hình đã dùng (100% = HDD giả lập bão hoà). %util (io_ticks) không dùng được làm độ bão hoà ở đây vì dm-delay giữ mỗi IO 9 ms nên đĩa "bận" gần 100% chỉ vì có IO đang chờ. iocost busy chỉ có từ lần GET nguội đầu tiên trở đi (bộ lấy mẫu thêm sau khi PUT 100 KB đã chạy); PUT 100 KB được đo thêm một lần thứ ba có số này.
- PUT 100 KB: 1 gateway (như `run-m4.sh`), 64 đồng thời, 60 s, mỗi ô 2 lần xen kẽ 4 target, thêm lần thứ 3 sau đó (có iocost busy); thêm 2 lần với 3 gateway trên EC su64 xen kẽ với RGW EC.
- GET nguội: xoá cache mọi OSD trước mỗi lần, 5.000 key ngẫu nhiên trong số key đã PUT, mỗi key một lần, 32 đồng thời, 3 gateway; 3 lần xen kẽ 4 target, lấy trung bình.
- Trộn 90/10: `rgwbench`, preload 1.000 object, warmup 10 s, 120 s, 64 đồng thời, 3 gateway; 2 lần mỗi target.
- Hết hạn: `tools/expirybench` (job hết hạn của gateway, đồng hồ giả) và lifecycle RGW (`radosgw-admin lc process --rgw-lc-debug-interval=10`, worker/threads theo prod qua `[client]`), như `bench/run-expiry.sh`, nhưng RGW dùng **replica 3 như prod** và PUT 64 đồng thời (trước 256).
- Object 2–4 MB: `rgwbench`, kích thước phân bố đều 2.000.000–4.000.000 byte (trung bình 3 MB), PUT 90 s, 16 và 64 đồng thời, 3 gateway; mỗi ô 1 lần (đĩa hạn chế), xoá dữ liệu sau mỗi lần.
- Tải cố định: `rgwbench` giới hạn op/s = 50% và 80% MB/s lớn nhất đo ở 64 đồng thời (chia 3 MB), 64 luồng, 10 phase 60 s liên tiếp (mỗi phút một dòng kết quả riêng) = 10 phút mỗi mức.
- Chỗ trống trên máy: loop trên cùng không chuyển discard nên ảnh đĩa không nhỏ lại khi xoá dữ liệu. `bench/prodlike-reclaim.sh` (lần lượt từng OSD, `noout`: dừng OSD, `ceph-bluestore-tool free-dump`, đục lỗ các vùng trống trên file ảnh, bật lại) được chạy giữa các kịch bản ghi nặng. Tổng vùng trống của free-dump khớp `ceph osd df` từng OSD. Vì vậy một số lần đo bắt đầu sau khi OSD vừa khởi động lại (cache nguội).
- Đọc lại số liệu: `python3 bench/prodlike-summary.py`.

## 4. Kết quả từng kịch bản (object 100 KB)

Bảng đầy đủ từng lần chạy (kèm deferred, WAL BlueFS, `txc_commit`): `bench/results/prodlike-summary.txt`. Mọi lần chạy: **0 lỗi**.

### 4.1 PUT 100 KB, 64 đồng thời, 60 s

1 gateway (như `bench/run-m4.sh`), trung bình các lần (từng lần trong ngoặc). Lần 1–2 chạy xen kẽ 4 target; lần 3 chạy sau (có số iocost busy); RGW EC lần 4–5 xen kẽ với phép thử 11 shard dưới.

| Target | object/s | p50 | p99 | max | KiB ghi HDD / object | IO ghi HDD / object | Deferred mỗi lần | WAL BlueFS mỗi lần | iocost busy | commit `ceph osd perf` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway, EC 4+2 su64 | **218** (219, 217, 220) | 299 ms | **412 ms** | 658 ms | **181** | **2,5** | 0 | 85–91 MiB | 28% | 114–125 ms |
| RGW, EC 4+2 | 200 (208, 195, 212, 184, 203) | 310 ms | 593 ms (435–1.045) | 1.253 ms | 357 | 7,6 | ~2.000 MiB | ~2.200 MiB | 25–27% | 138–148 ms |
| Gateway, replica 3 (blob 16 MiB) | 208 (208, 208, 209) | 309 ms | 452 ms | 657 ms | 310 | **2,5** | 16 MiB | 89 MiB | 28% | 113–120 ms |
| RGW, replica 3 | **235** (236, 229, 241) | 270 ms | **376 ms** | 461 ms | 309 | 7,4 | 0 | 108–123 MiB | 34% | 144–150 ms |

3 gateway sau HAProxy trên EC su64, xen kẽ với RGW EC (2 lần):

| Target | object/s | p50 | p99 | max | KiB ghi HDD / object | IO ghi HDD / object | commit `ceph osd perf` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 3 gateway, EC 4+2 su64 | 190 (191, 188) | 340 ms | **460 ms** | 553 ms | 247 | 5,5 | 129–132 ms |
| RGW, EC 4+2 (cùng đợt) | 189 (185, 192) | 325 ms | 716 ms | 1.031 ms | 366 | 7,7 | 145–155 ms |

Hai phép thử bổ sung (`bench/run-prodlike-extra.sh`):

| Target | Lần | object/s | p50 | p99 | KiB ghi HDD / object | IO ghi HDD / object |
| --- | --- | --- | --- | --- | --- | --- |
| RGW, EC 4+2, bucket **11 shard** index (mặc định RGW 19.x, như cụm cũ) | 2 | **119** (120, 119) | 541 ms | 863 ms | 362 | 9,0 |
| Gateway, EC 4+2 **stripe 4 KiB** (`pack.data.ec42`, bucket `obj-45d-trust`) | 1 | 223 | 289 ms | 399 ms | 160 | 2,5 |

RGW với 11 shard chỉ đạt 119 object/s, gần đúng số của cụm cũ (112): **chênh lệch RGW giữa cụm cũ và mới chủ yếu do 257 shard index của prod.**

### 4.2 GET nguội (xem lại object cũ)

Xoá cache OSD trước mỗi lần, 5.000 key trong số key đã PUT ở 4.1, mỗi key một lần, 32 đồng thời, 3 gateway; trung bình 3 lần xen kẽ.

| Target | object/s | p50 | p90 | p99 (từng lần) | max | IO đọc HDD / GET | KiB đọc HDD / GET |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway, EC 4+2 su64 | 172 | 71 ms | 700 ms | **1.155 ms** (1.157, 1.202, 1.106) | 1.601 ms | 4,96 | **317** |
| RGW, EC 4+2 | **227** | 71 ms | 384 ms | **673 ms** (630, 761, 628) | 919 ms | 4,00 | 112 |
| Gateway, replica 3 (blob 16 MiB) | **482** | 47 ms | 145 ms | **222 ms** (234, 221, 210) | 323 ms | 1,69 | 104 |
| RGW, replica 3 | 325 | 40 ms | 264 ms | 344 ms (344, 353, 336) | 425 ms | 2,00 | 100 |
| Gateway, EC 4+2 stripe 4 KiB (phép thử bổ sung) | 153 | 81 ms | 669 ms | 998 ms (976, 1.022, 996) | 1.564 ms | 5,51 | 113 |

Replica 3: gateway p99 **−35%**, thông lượng **+48%** so với RGW. EC 4+2 su64: gateway p99 **+72%**, thông lượng −24%.

### 4.3 Tải trộn 90% PUT / 10% GET (rgwbench, 64 đồng thời, 120 s, 100 KB)

3 gateway. GET đọc ngẫu nhiên trong các object đã ghi trong lần chạy (phần lớn vừa ghi, còn trong cache OSD). 2 lần mỗi target.

| Target | PUT object/s | PUT p50 | PUT p99 | GET object/s | GET p50 | GET p99 | commit `ceph osd perf` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway, EC 4+2 su64 | 179 (179, 179) | 357 ms | **491 ms** (486, 496) | 20 | 34 ms | 224 ms (217, 231) | 139 ms |
| RGW, replica 3 | **224** (223, 225) | 283 ms | **397 ms** (403, 391) | 24 | 30 ms | **78 ms** (74, 81) | 156 ms |
| RGW, EC 4+2 | 183 (185, 180) | 335 ms | 691 ms (643, 739) | 21 | 36 ms | 103 ms (99, 107) | 154 ms |

Ở c=64 cả ba đều bị giới hạn bởi HDD; gateway EC ngang RGW EC về PUT/s và p99 PUT thấp hơn 29%, nhưng thấp hơn RGW replica 3 (prod) 20% về PUT/s.
GET trong tải trộn của gateway chậm hơn (đọc EC nguyên stripe, xem 7).

### 4.4 Hết hạn một ngày: 50.000 × 100 KB

| | Gateway (job hết hạn), EC 4+2 su64 | RGW lifecycle, replica 3 (như prod) | RGW lifecycle, EC 4+2 |
| --- | --- | --- | --- |
| Object RADOS phải xoá | 290 (90 blob 64 MiB + 200 object index) | 50.063 (+ 50.063 entry index trên 257 shard) | 50.063 |
| Thời gian | **0,97 s** (2,25 s khi đang có tải GET nguội) | **632 s** (10,5 phút, ~79 object/s, một lần `lc process`, 64 worker) | **624 s** (~80 object/s) |
| IO HDD trong lúc xoá | không đáng kể | 171.556 IO ghi, 23.378 IO đọc (1,1 GiB đọc: metadata trên HDD) | 231.881 IO ghi, 7.513 IO đọc (42 MiB) |
| GET nguội trong lúc xoá (p99, object/s) | 1.186 → 1.191 ms, 170 → 171 (không đổi) | 338 → **400 ms (+18%)**, 327 → 290 (−11%) | (không đo) |

Gateway nhanh hơn ~650 lần. Lifecycle RGW trên EC 4+2 mất gần như cùng thời gian với replica 3 (624 s so với 632 s): giới hạn là số thao tác mỗi object, không phải kiểu pool. So với cụm cũ (1.954 s, EC, cấu hình LC mặc định) nhanh hơn ~3 lần nhờ `rgw_lc_max_wp_worker` 64 của prod.

### 4.5 Số object RADOS và omap index (quy ra 1 triệu object)

Đo trực tiếp rồi quy tuyến tính ra 1 triệu object 100 KB (không ghi đủ 1 triệu vì giới hạn đĩa máy chủ):

| | Gateway, EC 4+2 su64 | RGW (replica 3 hoặc EC 4+2) |
| --- | --- | --- |
| Đã đo trên | bucket `obj-45d-su`: 248.397 object (200.000 bằng `tools/packbench` + phần còn lại từ bài trộn) | `rgw-r3`: 27.978 object; `rgw-ec`: 47.554 object |
| Object RADOS dữ liệu | 473 blob (≤ 64 MiB) | 1 object RADOS cho mỗi object S3 (≤ 4 MiB head) |
| Object RADOS index | 1.000 (số cố định, không tăng theo số object) | 257 shard |
| omap index (một bản sao, logic) | 22,8 MiB, **96 B/entry** | **330 B/entry** (khoá 40 B) |
| **Quy ra 1 triệu object** | ~1.900 blob + 1.000 index ≈ **2.900 object RADOS**; omap **~92 MiB** | **1.000.000 object RADOS** + 257 shard; omap **~315 MiB** |
| Quy ra 10 triệu object | ~20.000 object RADOS; omap ~0,9 GiB | 10 triệu object RADOS; omap ~3,1 GiB (~39.000 entry mỗi shard) |

- Số blob quy ra dùng tỉ lệ đo được: byte blob / byte dữ liệu = 1,147 (căn lề 256 KiB trên su64, `packbench` quét 353 blob, CRC sai 0).
- Lần ghi 200.000 object của `packbench` (1 tiến trình, 64 đồng thời): 220 object/s, p99 399 ms; 2,49 IO ghi HDD và ~180 KiB ghi HDD mỗi object (khớp 4.1).
- Số omap là logic (một bản sao); pool index replica 3 nên dung lượng thực ×3, cộng chi phí RocksDB.

## 5. Tải nguá»n ghi thực tế (2–4 MB / 30 s)

Người dùng cho biết mỗi nguá»n ghi ghi **một object 2–4 MB mỗi 30 giây** (~0,1 MB/s mỗi nguá»n ghi), không phải 100 KB. Các kịch bản 100 KB ở trên giữ lại để so sánh.

### 5.1 Giới hạn kích thước object của packgw

`limits.max_object_size` mặc định là 4 MiB (4.194.304 byte); PUT lớn hơn bị trả **400 `EntityTooLarge`** (đã thử: object 9 MB bị từ chối, 5 MB được nhận sau khi nâng).
Object nguá»n ghi tới 4 MB (4.000.000 byte) vừa lọt dưới 4 MiB nhưng không có dư; đã nâng lên **8 MiB** trong `deploy/dev/packgw.yaml` và `deploy/test/packgw.yaml`,
giữ `max_inflight_puts: 64` → bộ nhớ đệm PUT tối đa ~512 MiB mỗi instance. Object 3 MB lớn hơn lô 1 MiB của gateway nên mỗi object là một lần append riêng (không gom lô).

### 5.2 PUT object 2–4 MB, 90 s, 3 gateway

| Target | Đồng thời | object/s | **MB/s** | p50 | p99 | max | MiB ghi HDD / object | IO ghi HDD / object | commit `ceph osd perf` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway, EC 4+2 su64 | 16 | 37,9 | **114** | 415 ms | 618 ms | 919 ms | 4,57 | 19,3 | 176 ms |
| RGW, EC 4+2 | 16 | 40,4 | **121** | 391 ms | 559 ms | 667 ms | 4,34 | 18,8 | 183 ms |
| Gateway, replica 3 (blob 16 MiB) | 16 | 18,1 | 55 | 849 ms | 1.755 ms | 2.279 ms | 8,70 | 34,8 | 247 ms |
| RGW, replica 3 | 16 | 17,7 | 53 | 866 ms | 1.863 ms | 2.482 ms | 8,62 | 32,1 | 268 ms |
| Gateway, EC 4+2 su64 | 64 | 42,5 | **128** | 1.542 ms | **2.229 ms** | 2.580 ms | 4,56 | 18,1 | 192 ms |
| RGW, EC 4+2 | 64 | 49,7 | **149** | 832 ms | 5.404 ms | 9.622 ms | 4,37 | 17,6 | 203 ms |
| Gateway, replica 3 (blob 16 MiB) | 64 | 19,4 | 58 | 3.158 ms | 8.046 ms | 8.993 ms | 8,71 | 34,8 | 255 ms |
| RGW, replica 3 | 64 | 18,5 | 55 | 1.227 ms | **13.498 ms** | 14.374 ms | 8,56 | 31,8 | 268 ms |

- Với object lớn **gateway ≈ RGW**: cùng số byte ghi HDD mỗi object (EC ~1,5×, replica 3 ~3× cộng metadata), cùng số IO. Gom lô không còn tác dụng.
- **EC 4+2 ghi được gấp 2,1–2,7 lần replica 3** trên cùng 6 HDD (114–149 so với 53–58 MB/s).
- Ở 64 đồng thời cả hai đã quá tải (p99 vài giây); RGW EC đạt MB/s cao hơn gateway 17% nhưng đuôi dài hơn (p99 5,4 s so với 2,2 s); replica 3 thì RGW có đuôi dài nhất (13,5 s).
- iocost busy chỉ 28–58%: trên mô hình này ghi bị giới hạn bởi trễ 9 ms mỗi IO (write cache tắt) và chuỗi commit của OSD, không phải băng thông đĩa. `osd bench` thấp hơn prod 3 lần (2.3), nên **MB/s tuyệt đối ở đây là cận dưới**.

### 5.3 Tải cố định 10 phút: có theo kịp không?

Tốc độ = 50% và 80% MB/s lớn nhất đo ở 64 đồng thời (gateway EC su64: 127,5 MB/s; RGW replica 3: 55,0 MB/s), object trung bình 3 MB, 64 luồng.
Mỗi phút là một phase riêng của `rgwbench` (p99 tính riêng cho từng phút); %util và iocost busy lấy mẫu mỗi 5 s.

Tóm tắt (đầy đủ từng phút: `bench/results/prodlike-summary.txt`):

| Target, mức | Tốc độ đặt | Đạt (10 phút) | p50 | p99 từng phút (min–max) | Phút 1 → phút 10 (p99) | HDD ghi | iocost busy | commit `ceph osd perf` (TB / p95 / max) | Lỗi |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway EC su64, 50% | 21,25 op/s (63,8 MB/s) | 20,9 op/s, 62,4–63,4 MB/s | 268–305 ms | 372–436 ms | 436 → 375 ms | ~100 MB/s | 33–34% | 144 / 155 / 195 ms | 0 |
| Gateway EC su64, 80% | 34,0 op/s (102 MB/s) | 33,9 op/s, 101–102 MB/s | 333–372 ms | 482–548 ms | 548 → 482 ms | ~162 MB/s | 33–34% | 179 / 195 / 226 ms | 0 |
| RGW replica 3, 50% | 9,16 op/s (27,5 MB/s) | 9,0 op/s, 26,5–27,3 MB/s | 187–197 ms | 260–858 ms | 477 → 858 ms | ~81 MB/s | 13–14% | 126 / 141 / 257 ms | 0 |
| RGW replica 3, 80% | 14,65 op/s (44 MB/s) | 13,9–14,0 op/s, 41,3–42,3 MB/s | 245–262 ms | 383–1.558 ms | 445 → 682 ms | ~126 MB/s | 20–21% | 149 / 173 / 327 ms | 0 |

- **Không có backlog tăng dần** ở cả bốn lần: op/s đạt đúng mức đặt suốt 10 phút, p50 và HDD ghi MB/s phẳng, commit OSD ổn định.
- Gateway EC: p99 phẳng (thậm chí giảm nhẹ khi cache ấm), dao động hẹp ±8%.
- RGW replica 3: trung bình theo kịp nhưng p99 có đỉnh rời rạc (858 ms ở 50%, 1.558 ms ở 80%), không tăng dần theo thời gian.
- RGW 80% chỉ đạt 13,9–14,0 so với 14,65 op/s đặt (95%): `rgwbench` không bù request trễ (vòng kín), nên đây là dấu hiệu sát giới hạn chứ chưa phải backlog.

Quy đổi thô (tuyến tính, write cache tắt, chưa tính mạng/RGW/scrub): 6 HDD giả lập chịu được ~102 MB/s ≈ **1.000 nguá»n ghi** (0,1 MB/s) trên gateway EC 4+2,
~42 MB/s ≈ **420 nguá»n ghi** trên RGW replica 3 (pool của prod). 360 HDD ở prod là ×60 nếu tải trải đều; đây chỉ là ước lượng bậc độ lớn, phải đo lại trên prod (10).

### 5.4 Hết hạn với object 3 MB

Số lượng nhỏ cho vừa đĩa: gateway 5.000 × 3 MB (EC 4+2 su64, `tools/expirybench`), RGW 5.063 × 3 MB (replica 3, lifecycle prod).

| | Gateway (job hết hạn) | RGW lifecycle, replica 3 |
| --- | --- | --- |
| Object RADOS phải xoá | 440 (240 blob 64 MiB + 200 object index) | 5.063 (object 3 MB nằm trọn trong head 4 MiB) |
| Thời gian | **1,74 s** | **86 s** (~59 object/s, ~176 MB/s dữ liệu) |
| IO ghi HDD trong lúc xoá | (gộp với lúc ghi, không tách được) | 12.704 |

Với object lớn khoảng cách nhỏ lại (~50 lần thay vì ~650 lần) vì RGW chỉ phải xoá 1 object RADOS cho mỗi 3 MB. Quy ra một ngày nguá»n ghi:
mỗi nguá»n ghi 2.880 object/ngày (1 object/30 s). Với 1.000 nguá»n ghi = 2,88 triệu object/ngày; ở tốc độ đo được (~60–80 object/s cho một bucket),
lifecycle RGW cần **10–13 giờ mỗi ngày** cho riêng việc xoá (prod chạy LC trong cửa sổ `14:00–23:59`, 10 giờ), còn gateway xoá ~130.000 blob
(8,6 TB / 64 MiB) với tốc độ đo được (~140 blob/s) trong **~15 phút**. Tốc độ lifecycle ở prod có thể khác (12 RGW, nhiều bucket song song, 360 HDD) nên cần đo lại (10).

## 6. So sánh với kết quả dev cũ (`docs/RESULTS.md`, 2026-12-12/13)

| Chỉ số | Dev cũ: gateway | Dev cũ: RGW | Giả lập prod: gateway | Giả lập prod: RGW | Thay đổi kết luận |
| --- | --- | --- | --- | --- | --- |
| PUT 100 KB, EC 4+2, 1 gateway (object/s, p99) | 364–389, 281 ms | 112, 1.128 ms | 218, 412 ms | 200, 593 ms | gấp 3,5 lần → **ngang** (+9%), p99 vẫn thấp hơn 31% |
| PUT 100 KB, replica 3 (object/s, p99) | 313, 324 ms | 130, 886 ms | 208, 452 ms | **235, 376 ms** | gấp 2,4 lần → **thấp hơn RGW 12%** |
| IO ghi HDD mỗi object, EC | 3,99 | 5,99 | 2,5 | 7,6 | gateway vẫn ít hơn ~3 lần |
| GET nguội p99, EC 4+2 su64 | 876 ms | 976 ms | 1.155 ms | **673 ms** | thấp hơn 10% → **cao hơn 72%** |
| GET nguội p99, replica 3 blob 16 MiB | 282 ms | 378 ms | **222 ms** | 344 ms | −25% → **−35%** (giữ nguyên, tốt hơn) |
| GET nguội object/s, EC / replica 3 | 150 / 417 | 200 / 245 | 172 / 482 | 227 / 325 | như cũ |
| Hết hạn 50.000 × 100 KB | 0,8 s | 1.954 s (EC, LC mặc định) | 0,97 s | 632 s (replica 3, LC prod) / 624 s (EC, LC prod) | ~2.400 lần → ~650 lần; vẫn vượt xa ngưỡng 10 lần |
| GET khi đang xoá | không đổi | (không đo) | không đổi | p99 +18%, −11% object/s | mới đo phía RGW |
| Trộn 90/10 | c=16: PUT 105 op/s, p99 242 ms | c=16: 100 op/s, p99 333 ms | c=64: 179 op/s, p99 491 ms | c=64: replica 3 224 / 397 ms; EC 183 / 691 ms | khác concurrency, chỉ so tương đối |

Tóm tắt: trên cụm giống prod, **ưu thế PUT của gateway với object nhỏ gần như không còn**, **GET nguội trên EC su64 đổi chiều (gateway chậm hơn)**,
còn **replica 3 GET**, **hết hạn** và **số object/omap** vẫn nghiêng hẳn về gateway. Với tải nguá»n ghi thật (2–4 MB) gateway và RGW ghi ngang nhau.

## 7. Phân tích: tại sao kết quả khác cụm dev cũ

**PUT object nhỏ: lợi thế thông lượng của gateway gần như mất, nhưng gateway vẫn tốn ít đĩa hơn nhiều.**

1. *RGW nhanh lên (112 → ~200 object/s trên EC, 130 → ~230 trên replica 3) dù HDD chậm hơn.* Thay đổi lớn nhất phía RGW là cấu hình prod,
   đặc biệt `rgw_override_bucket_index_max_shards` 257 (cụm cũ: 11 shard mặc định). Mỗi PUT ghi 2 lần vào một shard index (prepare + complete);
   64 PUT đồng thời trên 11 object shard xếp hàng theo từng object trong OSD, với 257 shard thì gần như không tranh chấp. Đã kiểm: cùng cụm mới, bucket 11 shard chỉ đạt 119 object/s (p99 863 ms) so với ~200 object/s của bucket 257 shard (4.1).
2. *Gateway chậm đi (364–389 → ~218 object/s trên EC, 313 → ~208 trên replica 3).* Mỗi lần append của gateway (lô ~1 MB, mỗi mảnh EC ~256 KiB)
   là "big write" của BlueStore (≥ `bluestore_prefer_deferred_size_hdd` 64 KiB): dữ liệu phải ghi xuống HDD xong rồi mới commit giao dịch RocksDB,
   mà WAL RocksDB giờ **cũng nằm trên chính HDD đó** (trước: trên NVMe). Một lần append = ít nhất 2 lần ghi HDD nối tiếp, mỗi lần 9 ms + hàng đợi
   (commit trung bình ~120–130 ms so với 67 ms ở cụm cũ). Mỗi instance có 4 làn blob ghi nối tiếp, nên thông lượng 1 instance ≈ 4 × (object mỗi lô) / (thời gian một lần append).
   Mảnh EC 25 KiB của RGW thì đi deferred: một lần ghi WAL (tuần tự, rẻ) rồi trả lời, xả xuống chỗ thật sau.
3. *Thêm gateway không giúp* (3 instance: ~190 object/s): 12 làn chia 64 PUT nên mỗi lô nhỏ đi (5,5 IO HDD/object so với 2,5) mà mỗi lần append vẫn chờ cùng chuỗi commit.
   Ở mọi lần PUT 100 KB, iocost busy chỉ 25–34%: theo mô hình, HDD **chưa hết ngân sách IO**; giới hạn là **độ trễ** (9 ms mỗi lần ghi, write cache tắt, WAL chung đĩa)
   nhân với số thao tác nối tiếp, cho cả gateway lẫn RGW. Nếu ổ prod bật write cache, cả hai sẽ nhanh hơn và khi đó số IO mỗi object (điểm 4) mới quyết định.
4. *Nhưng chi phí đĩa mỗi object của gateway thấp hơn hẳn*: trên EC, gateway ghi ~181 KiB và 2,5 IO HDD mỗi object, RGW ~357 KiB và 7,6 IO
   (deferred ghi mỗi byte hai lần: WAL rồi chỗ thật). Trên replica 3: 2,5 IO so với 7,4. Ở cụm prod, khi HDD là tài nguyên chung với GET, scrub, recovery,
   gateway để lại nhiều IO hơn cho các việc đó; khi đĩa bão hoà thật (360 HDD với tải lớn), số IO/object mới là giới hạn, không phải độ trễ commit.

**GET nguội: replica 3 tốt hơn RGW, EC `stripe_unit` 64 KiB tệ hơn RGW.**

- Replica 3 (blob 16 MiB, đọc cân bằng): gateway 1,69 IO/GET, p99 222 ms so với RGW 2,00 IO/GET, p99 344 ms (−35%), thông lượng +48%.
- EC 4+2 su64: EC cổ điển của Ceph 19 đọc **nguyên stripe** (4 × 64 KiB = 256 KiB) chứa đoạn cần đọc. Object 100 KB ở offset bất kỳ trong blob
  nằm trong 1–2 stripe nên mỗi GET đọc trung bình **317 KiB** từ HDD (RGW: 112 KiB, object nằm ở đầu object RADOS, stripe 16 KiB) và 4,96 IO.
  Với trễ đọc 9 ms (cũ: 4 ms) phần đọc thừa và hàng đợi trên ổ nóng làm p99 lên 1.155 ms so với 673 ms của RGW. Ở cụm cũ su64 thắng RGW (−10%) vì RGW
  khi đó chậm hơn (976 ms) và trễ đọc nhỏ hơn. Phép thử bổ sung với pool EC stripe 4 KiB (`pack.data.ec42`): chỉ đọc 113 KiB/GET nhưng 5,51 IO/GET
  (đoạn đọc vắt qua ranh giới khối 64 KiB của BlueStore, như đã thấy ở cụm cũ), p99 998 ms: tốt hơn su64 14% nhưng vẫn cao hơn RGW 48%.
  Trên EC, mọi cách đặt object 100 KB ở offset bất kỳ trong blob đều tốn IO hơn object RGW nằm ở offset 0; với trễ đọc 9 ms điều đó lộ rõ ở p99.

**Hết hạn: vẫn khác biệt vài trăm lần.** Gateway xoá 90 blob 64 MiB + 200 object index trong ~1 s (2,3 s khi có tải GET); RGW lifecycle với cấu hình
prod (`rgw_lc_max_wp_worker` 64) xoá 50.000 object replica 3 trong 632 s (~79 object/s): nhanh hơn nhiều so với cụm cũ (1.954 s, EC, 3 worker mặc định),
nhưng mỗi object vẫn là một lần đọc metadata + xoá trên 3 HDD + 2 thao tác index: 171.556 IO ghi và 1,1 GiB đọc HDD cho 50.000 object.
Trong lúc lifecycle chạy, GET nguội của RGW chậm đi: p99 338 → 400 ms (+18%), thông lượng −11%. Job của gateway không làm GET chậm đi (p99 1.186 → 1.191 ms).
Quy ra prod: mỗi ngày nguá»n ghi tạo N object, lifecycle RGW phải làm N lần xoá như vậy mỗi ngày, cùng lúc với tải ghi.

**Object lớn 2–4 MB: gateway ≈ RGW.** Mỗi object đã đủ lớn cho một lần ghi nên gom lô không còn tác dụng; byte ghi HDD mỗi object như nhau
(EC ~1,5×, replica 3 ~3×). Gateway chỉ còn lợi thế ở số object RADOS/omap và hết hạn.

## 8. Giới hạn và giả định

1. **Quy mô**: 6 OSD HDD (+3 SSD) trên 1 máy so với 360 OSD HDD + 12 SSD trên 6 host ở prod; 1 RGW so với 12; 3 packgw. Mọi số tuyệt đối (object/s, MB/s) là của cụm nhỏ này. Tỉ lệ gateway/RGW đáng tin hơn số tuyệt đối, nhưng cũng có thể khác khi tải trải trên 60 lần nhiều đĩa (ví dụ số lane blob của gateway so với số PG).
2. **"Host" là ảo**: 6 host ảo trên cùng một máy, cùng mạng loopback; không có độ trễ mạng giữa host, không có giới hạn băng thông NIC.
3. **HDD giả lập**: trễ cố định 9 ms + mô hình iocost tuyến tính. Không có vị trí đầu đọc, vùng trong/ngoài đĩa, NCQ, cache của ổ. Đọc khớp prod ở qd16/tuần tự, lạc quan 10–35% ở qd thấp; p99 của fio thấp hơn prod nhiều (10 ms so với 24 ms) nên đuôi độ trễ thật sẽ dài hơn.
4. **Write cache giả định tắt** (trễ ghi 9 ms như đọc) theo yêu cầu: bảo thủ. `osd bench` chỉ đạt 54 MiB/s so với 165 MiB/s ở prod, nên **thông lượng ghi đo ở đây là cận dưới**; nếu ổ prod bật write cache, cả gateway và RGW sẽ ghi nhanh hơn. Ghi lớn (2–4 MB) bị ảnh hưởng nhiều nhất.
5. DB/WAL chung HDD đúng như prod, nhưng RocksDB trên cụm mới chỉ có vài GB dữ liệu; trên prod RocksDB mỗi OSD lớn hơn nhiều (nhiều mức compaction hơn, đọc metadata trượt cache nhiều hơn), điều này bất lợi cho RGW (mỗi object một onode + một entry index) hơn là cho gateway (ít object lớn).
6. Trong lúc đo tắt scrub/deep-scrub và autoscale PG; prod có scrub nền (`osd_max_scrubs` 12) cạnh tranh IO với client.
7. Cache: GET nguội xoá cache BlueStore của OSD trước mỗi lần; loop direct-io nên không có page cache của máy chủ.
8. Pool index SSD của prod đã có ~470 PG/OSD; ở đây mỗi OSD SSD chỉ ~120 PG. Không đo ảnh hưởng của số PG lớn lên độ trễ omap.

## 9. Khuyến nghị cấu hình cho prod

1. **Pool dữ liệu của packgw cho tải nguá»n ghi thật (2–4 MB/object): EC 4+2, `stripe_unit` 64 KiB.** Với object lớn, EC 4+2 ghi được gấp ~2,2 lần replica 3
   trên cùng số đĩa (127 so với 58 MB/s ở 64 đồng thời) vì chỉ ghi 1,5× thay vì 3× dữ liệu, và chứa gấp đôi. Phần đọc thừa nguyên stripe (≤ 256 KiB
   ở mỗi đầu object) chỉ là ~10–15% của object 3 MB. Lưu ý độ bền: 6 host và EC 4+2 failure domain host nghĩa là **không có host dự phòng**: mất 1 host
   thì PG chạy degraded (5/6 mảnh, vẫn ghi được với `min_size` 5) và không tự phục hồi sang host khác; mất 2 host cùng lúc thì PG EC dừng I/O cho tới khi host trở lại
   (replica 3 với `min_size` 2 cũng dừng các PG mất 2 bản). Nếu cần tự phục hồi khi mất host thì cân nhắc thêm host hoặc EC 3+2/replica 3.
2. **Nếu vẫn có bucket object nhỏ (~100 KB) cần GET nguội nhanh:** replica 3 với blob 16 MiB (`max_blob_mib: 16`, `balance_reads`) cho p99 GET thấp hơn RGW 35%.
   Không dùng EC su64 cho object nhỏ khi độ trễ GET quan trọng (p99 cao hơn RGW 72% trên cụm giả lập prod). Pool EC stripe 4 KiB đỡ hơn (p99 998 ms) nhưng vẫn kém RGW 48%.
3. **Pool index `pack.index`: replica 3, rule class `ssd`, failure domain host, ít PG.** Index ~92 MiB mỗi triệu object mỗi bản sao (đo: 96 B/entry trên 248.397 object);
   với SSD prod đã ~470 PG/OSD, dùng **32 PG** (32 × 3 / 12 OSD SSD = 8 PG thêm mỗi OSD), tắt autoscale cho pool này hoặc đặt `pg_num_min`.
   Đã đổi mặc định trong `deploy/test/ceph-setup.sh` (`INDEX_CLASS=ssd`, `PG_INDEX=32`).
4. **Không đổi thông số BlueStore** (theo yêu cầu): mọi số đo ở đây dùng mặc định (`bluestore_prefer_deferred_size_hdd` 64K, `min_alloc` 4K, `max_blob` 64K).
5. **packgw**: `limits.max_object_size: 8388608` (8 MiB). Mặc định 4 MiB (4.194.304 B) sẽ trả 400 `EntityTooLarge` cho object > 4 MiB, tức nguá»n ghi ghi 4–4,2 MB bị từ chối;
   đã đổi trong `deploy/dev/packgw.yaml` và `deploy/test/packgw.yaml`. Giữ `max_inflight_puts: 64`: bộ nhớ đệm PUT tối đa ~64 × 8 MiB = 512 MiB mỗi instance
   (HAProxy `maxconn 64` mỗi server khớp với giá trị này). Số instance không phải nút thắt trên cụm này (thông lượng do HDD quyết định).
6. **RGW**: cấu hình prod (257 shard index, `rgw_lc_max_wp_worker` 64) làm RGW tốt hơn đáng kể so với mặc định; giữ nguyên.

## 10. Bước tiếp theo: đo trên prod bằng pool riêng

1. Kiểm trạng thái write cache của HDD prod (`sdparm --get=WCE /dev/sdX` hoặc `smartctl -g wcache`): quyết định số ghi ở đây là cận dưới hay gần đúng.
2. Tạo pool riêng bằng `deploy/test/ceph-setup.sh` (EC 4+2 su64 trên hdd, index 32 PG trên ssd), chạy một packgw thử sau HAProxy (`docs/DEPLOY.md`), bucket thử riêng cho RGW (placement replica 3 như prod).
3. Chạy tải thấp rồi tăng dần, theo dõi `ceph -s`, `ceph osd perf`: `rgwbench` object 2–4 MB, rate cố định theo số nguá»n ghi thật (mỗi nguá»n ghi 1 object/30 s), 10–30 phút; so p99 và commit latency với các bảng trên.
4. Đo hết hạn trên prod bằng bucket thử nhỏ (vài nghìn object) với lifecycle thật của RGW và job của packgw (`retention_days` nhỏ trong `deploy/test/packgw.yaml`).
5. Không chạy benchmark ghi vào pool/bucket đang phục vụ; xoá dữ liệu thử khi xong.

## 11. object 200-267 KB, 5 s, 30 s trên replica 3

Ngày đo: 2026-12-16. Người dùng đã chốt **chỉ dùng replica 3** (`docs/DESIGN-rep3.md`) và muốn tối ưu cho nguá»n ghi cắt object 200-267 KB, 5 s và 30 s.
Cùng bitrate (~0,1 MB/s mỗi nguá»n ghi) nên kích thước object là 130–270 KB (2 s), 330–670 KB (5 s), 2–4 MB (30 s). Mục này chỉ đo replica 3, không đo EC.
Số thô: `bench/results/prodlike-objects*.jsonl`, bảng đầy đủ từng lần chạy: `bench/results/prodlike-objects-summary.txt`
(`python3 bench/prodlike-objects-summary.py`). Chạy lại: `bench/run-prodlike-objects.sh` (các bước và biến ghi ở đầu script).

### 11.1 Phương pháp

- Cụm như mục 2 (không đổi BlueStore/OSD, không dựng lại cụm). Bucket packgw mới trên `pack.data.rep3`: `obj-w2-r3`, `obj-w5-r3`, `obj-w30-r3` (blob 16 MiB),
  `obj-w30-r3b64` (blob 64 MiB); bucket RGW placement `rep3`: `rgw-obj-w2-r3`, `rgw-obj-w5-r3`, `rgw-obj-w30-r3` (257 shard index như prod).
- Gateway: image build lại từ code có bộ đệm PUT theo lớp kích thước (`c57aab4`); `limits.max_inflight_puts: 1024`, `max_inflight_bytes: 1 GiB`;
  HAProxy dev `maxconn 1024` mỗi server (trước: 64) để 256 kết nối tới được gateway. Mặc định 3 gateway sau HAProxy.
- Client: `tools/s3bench` (thêm `-maxsize`: kích thước ngẫu nhiên đều trong khoảng; `-rate`: nhịp cố định; đếm riêng lỗi 503). Mỗi lần PUT 60 s.
  Số 503 lấy ở cả hai phía: client và `packgw_requests_total{code="503"}` của từng instance. RSS lấy mẫu `VmRSS` của từng tiến trình packgw mỗi 2 s.
- Các cột HDD/OSD như mục 3 (`measure` của `bench/prodlike-lib.sh`). "Object/append" = số PUT thành công chia số lần append RADOS của gateway (cỡ lô thực tế).
- GET nguội: xoá cache mọi OSD, mỗi key đọc một lần, 32 đồng thời, 3 gateway; 5.000 key (2 s), 3.000 key (5 s), 1.000 key (30 s); 3 lần xen kẽ.
- Tải cố định: `s3bench -rate`, 10 lần 60 s liên tiếp (mỗi phút một dòng kết quả). Mỗi request có một ô thời gian `bắt đầu + i/rate`; chậm hơn lịch thì gửi ngay,
  tối đa 256 request cùng lúc (64 với object 3-4 MB). Khi chưa chạm trần này thì đây là tải mở (nhịp không phụ thuộc độ trễ). Độ trễ tính từ lúc gửi.
- Thứ tự đo và phiên bản code: 11.2, 11.3, 11.6 đo **trước** khi merge `write-lc-opt` (làn ghi chọn xoay vòng); 11.4, 11.5, 11.7 đo **sau** khi merge (`c31c8a3`: chọn làn ít việc nhất, job hết hạn mỗi giờ).
- Dữ liệu được xoá sau mỗi nhóm lần chạy; khi máy còn dưới ngưỡng thì chạy `bench/prodlike-reclaim.sh` (khởi động lại lần lượt 6 OSD HDD), nên một số lần đo bắt đầu với cache OSD nguội.

### 11.2 PUT, 60 s, 3 gateway (trước khi merge `write-lc-opt`, 4 làn)

Mỗi ô là trung bình 2 lần (từng lần trong ngoặc). Mọi lần chạy: **0 lỗi, 0 lần 503**. "batch" = `blob.batch_bytes`.

| object | c | Target | object/s | MB/s | p50 | p99 | IO ghi HDD / object | Object/append |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 s | 64 | packgw, batch 1 MiB | 170 (161, 179) | 34,0 | 373 ms | 570 ms (616, 524) | 4,76 | 2,7 |
| 2 s | 64 | packgw, batch 4 MiB | 166 (157, 175) | 33,3 | 380 ms | 575 ms (606, 545) | 4,80 | 2,7 |
| 2 s | 64 | RGW rep3 | **201** (183, 220) | 40,2 | 314 ms | **478 ms** (532, 424) | 4,54 | – |
| 2 s | 256 | packgw, batch 1 MiB | 262 (228, 296) | 52,3 | 894 ms | 2.218 ms (2.872, 1.565) | 3,23 | 5,6 |
| 2 s | 256 | packgw, batch 4 MiB | **299** (305, 292) | 59,7 | 838 ms | **1.567 ms** (1.507, 1.627) | **2,44** | 11,0 |
| 2 s | 256 | RGW rep3 | 230 (208, 252) | 46,0 | 400 ms | 3.927 ms (4.368, 3.486) | 4,29 | – |
| 5 s | 64 | packgw, batch 1 MiB | 112 (112, 111) | 55,9 | 555 ms | 943 ms (954, 931) | 7,25 | 2,4 |
| 5 s | 64 | packgw, batch 4 MiB | 117 (121, 113) | 58,7 | 533 ms | **906 ms** (886, 925) | 6,95 | 2,7 |
| 5 s | 64 | RGW rep3 | **121** (123, 120) | 60,5 | 465 ms | 1.160 ms (1.159, 1.161) | 6,68 | – |
| 5 s | 256 | packgw, batch 1 MiB | 116 (116, 115) | 58,0 | 2.175 ms | **3.524 ms** (3.545, 3.504) | 7,04 | 2,6 |
| 5 s | 256 | packgw, batch 4 MiB | **130** (131, 129) | 64,8 | 1.816 ms | 4.313 ms (4.547, 4.079) | **5,17** | 8,0 |
| 5 s | 256 | RGW rep3 | 121 (121, 121) | 60,4 | 508 ms | 7.908 ms (7.867, 7.949) | 6,68 | – |
| 30 s | 64 | packgw, blob 16 MiB | 19,1 (18,6, 19,6) | 56,9 | 3.120 ms | **7.388 ms** (8.271, 6.505) | 34,2 | 1,0 |
| 30 s | 64 | packgw, blob 64 MiB | 18,3 (19,4, 17,3) | 55,2 | 2.909 ms | 8.080 ms (7.327, 8.833) | 35,0 | 1,0 |
| 30 s | 64 | RGW rep3 | 18,4 (18,3, 18,5) | 55,5 | 1.419 ms | 12.296 ms (11.608, 12.983) | 31,8 | – |
| 30 s | 256 | packgw, blob 16 MiB | 19,0 (19,6, 18,4) | 57,2 | 12.687 ms | **19.920 ms** (18.789, 21.051) | 34,3 | 1,0 |
| 30 s | 256 | packgw, blob 64 MiB | 18,5 (17,7, 19,2) | 55,6 | 12.012 ms | 23.943 ms (24.655, 23.232) | 34,9 | 1,0 |
| 30 s | 256 | RGW rep3 | 18,6 (18,5, 18,7) | 56,0 | 4.525 ms | 48.020 ms (46.427, 49.612) | 31,6 | – |

- **object 200-267 KB**: ở c=64 RGW nhanh hơn gateway ~18% (201 so với 170 object/s) và p99 thấp hơn; số lần ghi HDD mỗi object gần như nhau (4,8 so với 4,5):
  64 PUT chia cho 12 làn (3 gateway × 4 làn) chỉ gom được 2,7 object mỗi lần append. Ở c=256 gateway vượt RGW: +14% (batch 1 MiB) tới +30% (batch 4 MiB),
  p99 thấp hơn 1,8–2,5 lần, và với batch 4 MiB chỉ 2,44 lần ghi HDD mỗi object so với 4,29.
- **object 500-667 KB**: gateway ≈ RGW về thông lượng (−8% tới +7%), p99 thấp hơn RGW ở cả hai mức (906–943 ms so với 1.160 ms; 3,5–4,3 s so với 7,9 s).
  Batch 4 MiB chỉ có tác dụng ở c=256 (8 object mỗi append, 5,17 lần ghi HDD so với 7,04).
- **object 3-4 MB**: gateway ≈ RGW (55–57 MB/s, mỗi object một lần append), như mục 5.2. Cả hai đã quá tải ở c=64 (p99 7–12 s); c=256 chỉ làm hàng đợi dài thêm.
  p99 của gateway thấp hơn RGW 40–60% nhưng p50 cao hơn 2–3 lần (gateway chia đều thời gian chờ, RGW có đuôi dài).
- **Blob 64 MiB so với 16 MiB (object 3-4 MB)**: PUT không khác trong sai số (55,2 so với 56,9 MB/s ở c=64).
- Sai số giữa hai lần của cùng một ô lên tới 10–25% với object 200-267 KB (lần 1 chạy ngay sau khi thu hồi đĩa, lần 2 thì không), nên chênh lệch dưới ~15% giữa các cấu hình không có ý nghĩa.

### 11.3 GET nguội (3 gateway, 32 đồng thời, trung bình 3 lần)

| object | Target | object/s | MB/s | p50 | p99 (từng lần) | IO đọc HDD / GET |
| --- | --- | --- | --- | --- | --- | --- |
| 2 s | packgw, blob 16 MiB | **408** | 82 | 54 ms | **282 ms** (337, 256, 253) | 2,01 |
| 2 s | RGW rep3 | 338 | 68 | 37 ms | 356 ms (337, 369, 363) | 1,78 |
| 5 s | packgw, blob 16 MiB | **248** | 124 | 81 ms | **525 ms** (561, 512, 501) | 3,16 |
| 5 s | RGW rep3 | 194 | 97 | 42 ms | 693 ms (573, 720, 787) | 2,92 |
| 30 s | packgw, blob 16 MiB | **63,5** | 191 | 344 ms | **1.708 ms** (1.639, 1.542, 1.943) | 11,3 |
| 30 s | packgw, blob 64 MiB | 59,1 | 179 | 332 ms | 2.236 ms (2.384, 1.671, 2.654) | 12,0 |
| 30 s | RGW rep3 | 58,2 | 177 | 231 ms | 2.406 ms (2.263, 2.133, 2.820) | 10,5 |

- Gateway với blob 16 MiB cho p99 thấp hơn RGW ở cả ba cỡ: **−21% (2 s), −24% (5 s), −29% (30 s)**, thông lượng +21%, +28%, +9%. p50 của gateway cao hơn (thêm một lần đọc index trên SSD).
- **Blob 64 MiB cho object 3-4 MB kém blob 16 MiB**: p99 2.236 ms so với 1.708 ms (+31%), thông lượng −7%, gần bằng RGW. Blob nhỏ trải tải đọc đều hơn trên các OSD (như đã thấy với object 100 KB).

### 11.4 Tải cố định 10 phút của packgw rep3 (sau khi merge, 3 gateway, 4 làn, batch 4 MiB)

Mức 100% lấy từ thông lượng lớn nhất đo ở 11.2 và 11.5: 300 object/s (object 200-267 KB), 130 object/s (object 500-667 KB), 19,5 object/s (object 3-4 MB). Mỗi ô 1 lần 10 phút; p50/p99 là khoảng min–max của 10 phút.

| object, mức | Nhịp đặt | Đạt | MB/s | p50 từng phút | p99 từng phút | Phút 1 → phút 10 (p99) | IO ghi HDD / object | Object/append | commit `ceph osd perf` (TB / p95 / max) | Lỗi / 503 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 s, 50% | 150 /s | 149,2–149,3 | 29,8 | 363–379 ms | 513–537 ms | 537 → 520 ms | 5,34 | 2,3 | 155 / 167 / 179 ms | 0 / 0 |
| 2 s, 80% | 240 /s | 238,2–238,7 | 47,6 | 445–480 ms | 665–817 ms | 783 → 690 ms | 3,35 | 4,6 | 185 / 204 / 256 ms | 0 / 0 |
| 5 s, 50% | 65 /s | 64,6–64,8 | 32,3 | 327–374 ms | 498–836 ms | 565 → 560 ms | 12,13 | 1,0 | 158 / 172 / 206 ms | 0 / 0 |
| 5 s, 80% | 104 /s | 103,1–103,5 | 51,6 | 459–578 ms | 725–2.072 ms | 2.072 → 725 ms | 7,66 | 2,2 | 191 / 220 / 434 ms | 0 / 0 |
| 30 s, 50% | 9,75 /s | 9,72–9,73 | 29,1 | 232–265 ms | 323–364 ms | 364 → 329 ms | 36,3 | 1,0 | 139 / 152 / 167 ms | 0 / 0 |
| 30 s, 80% | 15,6 /s | 15,4–15,6 | 46,5 | 316–374 ms | 617–1.654 ms | 1.128 → 1.052 ms | 35,4 | 1,0 | 187 / 242 / 428 ms | 0 / 0 |

- **Cả sáu lần theo kịp nhịp đặt suốt 10 phút, không lỗi, không 503, không có backlog tăng dần** (object/s phẳng, p50 không tăng theo thời gian).
- Ở 50%, p99 phẳng với cả ba cỡ (dao động ≤ ±7%, riêng object 500-667 KB có một phút 836 ms). Ở 80%, p99 của object 200-267 KB vẫn phẳng (665–817 ms);
  object 500-667 KB và 30 s có đỉnh rời rạc (2.072 ms ở phút đầu của object 500-667 KB, 1.654 ms ở phút 3 của object 3-4 MB) nhưng không tăng dần.
- So với RGW rep3 ở mục 5.3 (object 3-4 MB, đo hôm trước): RGW 50% p99 260–858 ms, 80% p99 383–1.558 ms; gateway 323–364 ms và 617–1.654 ms. Ở 50% gateway phẳng hơn; ở 80% tương đương.
  Tải cố định của RGW với object 200-267 KB và 5 s **chưa đo**.
- **Ở tải vừa, gateway gom được ít**: 50% object 500-667 KB mỗi object là một lần append riêng và tốn **12,1 lần ghi HDD mỗi object** (RGW ở vòng kín c=64: 6,7);
  50% object 200-267 KB gom 2,3 object, 5,3 lần ghi (RGW: 4,5). Chỉ khi tải cao (80% object 200-267 KB: 4,6 object, 3,35 lần ghi) gateway mới ghi ít hơn RGW.
  Lợi thế "ít lần ghi HDD" của gateway với object nhỏ vì vậy chỉ có khi hàng đợi đủ dài; xem 11.5 và giới hạn ở 11.9.
- Quy đổi thô như mục 5.3 (0,1 MB/s mỗi nguá»n ghi, 6 HDD giả lập, write cache tắt): mức 80% tương ứng ~480 nguá»n ghi object 200-267 KB (240 object/s), ~520 nguá»n ghi object 500-667 KB, ~470 nguá»n ghi object 3-4 MB.

### 11.5 Tối ưu luồng ghi: chọn làn, số làn, cỡ lô (sau khi merge `write-lc-opt`)

Bối cảnh: mỗi instance có `blob.lanes` làn ghi cho mỗi bucket; mỗi làn append nối tiếp, mỗi lần append một lô ≤ `blob.batch_bytes`.
Với 4 làn × lô 1 MiB, **một gateway tự giới hạn ở ~130 object/s object 200-267 KB** dù c=64 hay c=256 (đo trước khi merge: 128 và 131 object/s; iocost busy chỉ 23–25%).

**Chọn làn ít việc nhất (`pickLane`) so với xoay vòng**, cùng 4 làn (trước → sau khi merge, object/s):

| Kịch bản | Xoay vòng (trước) | `pickLane` (sau) |
| --- | --- | --- |
| object 200-267 KB, 1 gateway, c=64, batch 1 MiB | 128 (1 lần) | 132 (1 lần) |
| object 200-267 KB, 1 gateway, c=256, batch 1 MiB | 131 (1 lần) | 134 (1 lần) |
| object 200-267 KB, 1 gateway, c=256, batch 4 MiB | 272 (1 lần) | 278 (1 lần) |
| object 200-267 KB, 3 gateway, c=64, batch 1 MiB | 170 (161, 179) | 162 (1 lần) |
| object 200-267 KB, 3 gateway, c=256, batch 1 MiB | 262 (228, 296) | 275 (1 lần) |
| object 200-267 KB, 3 gateway, c=256, batch 4 MiB | 299 (305, 292) | 309 (1 lần) |
| object 500-667 KB, 3 gateway, c=64, batch 1 MiB | 112 (112, 111) | 111 (1 lần) |
| object 500-667 KB, 3 gateway, c=256, batch 4 MiB | 130 (131, 129) | 133 (1 lần) |

Ở vòng kín, `pickLane` **không tạo khác biệt đo được** (mọi chênh lệch nằm trong sai số giữa các lần chạy): khi mọi làn đều bận thì chọn làn nào cũng phải chờ.
object 500-667 KB với 1 gateway trước khi merge chưa đo.

**Quét `lanes` 4/8/16 × `batch_bytes` 1/4 MiB** (60 s, mỗi ô **1 lần**, 0 lỗi và 0 lần 503 ở mọi ô; RGW đo lại đầu mỗi nhóm):

| object | Gateway | c | lanes | batch MiB | object/s | p50 ms | p99 ms | IO ghi HDD / object | Object/append | RSS lớn nhất 1 instance (MiB) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 s | RGW rep3 | 64 | – | – | 206 | 306 | 441 | 4,48 | – | – |
| 2 s | 1 packgw | 64 | 4 | 1 | 132 | 493 | 675 | 4,15 | 5,7 | 164 |
| 2 s | 1 packgw | 64 | 4 | 4 | 171 | 368 | 556 | 3,28 | 8,0 | 275 |
| 2 s | 1 packgw | 64 | 8 | 1 | 166 | 381 | 558 | 4,27 | 3,9 | 188 |
| 2 s | 1 packgw | 64 | 8 | 4 | 165 | 383 | 601 | 4,20 | 4,0 | 205 |
| 2 s | 1 packgw | 64 | 16 | 1 | 165 | 385 | 555 | 5,35 | 2,0 | 166 |
| 2 s | 1 packgw | 64 | 16 | 4 | 166 | 384 | 568 | 5,34 | 2,0 | 164 |
| 2 s | RGW rep3 | 256 | – | – | 243 | 384 | 3.575 | 4,23 | – | – |
| 2 s | 1 packgw | 256 | 4 | 1 | 134 | 1.886 | 2.184 | 4,17 | 5,8 | 308 |
| 2 s | 1 packgw | 256 | 4 | 4 | 278 | 917 | 1.275 | 2,05 | 21,3 | 656 |
| 2 s | 1 packgw | 256 | 8 | 1 | 219 | 1.151 | 1.485 | 3,44 | 5,7 | 342 |
| 2 s | 1 packgw | 256 | 8 | 4 | 275 | 918 | 1.597 | 2,27 | 15,9 | 797 |
| 2 s | 1 packgw | 256 | 16 | 1 | 306 | 830 | 1.278 | 2,95 | 5,7 | 414 |
| 2 s | 1 packgw | 256 | 16 | 4 | 318 | 796 | 1.321 | 2,56 | 8,0 | 674 |
| 2 s | RGW rep3 | 64 | – | – | 211 | 301 | 435 | 4,48 | – | – |
| 2 s | 3 packgw | 64 | 4 | 1 | 162 | 391 | 576 | 4,88 | 2,6 | 108 |
| 2 s | 3 packgw | 64 | 4 | 4 | 157 | 401 | 591 | 4,86 | 2,6 | 102 |
| 2 s | 3 packgw | 64 | 8 | 1 | 164 | 392 | 596 | 6,22 | 1,4 | 89 |
| 2 s | 3 packgw | 64 | 8 | 4 | 166 | 387 | 584 | 6,15 | 1,4 | 88 |
| 2 s | 3 packgw | 64 | 16 | 1 | 185 | 331 | 573 | 7,39 | 1,0 | 89 |
| 2 s | 3 packgw | 64 | 16 | 4 | 184 | 332 | 607 | 7,38 | 1,0 | 90 |
| 2 s | RGW rep3 | 256 | – | – | 242 | 416 | 3.335 | 4,18 | – | – |
| 2 s | 3 packgw | 256 | 4 | 1 | 275 | 919 | 1.304 | 3,08 | 5,8 | 182 |
| 2 s | 3 packgw | 256 | 4 | 4 | 309 | 812 | 1.353 | 2,41 | 10,6 | 362 |
| 2 s | 3 packgw | 256 | 8 | 1 | 298 | 842 | 1.562 | 2,98 | 5,1 | 208 |
| 2 s | 3 packgw | 256 | 8 | 4 | 296 | 820 | 1.867 | 2,91 | 5,3 | 247 |
| 2 s | 3 packgw | 256 | 16 | 1 | 276 | 873 | 2.075 | 3,76 | 2,7 | 200 |
| 2 s | 3 packgw | 256 | 16 | 4 | 289 | 848 | 1.598 | 3,69 | 2,7 | 202 |
| 5 s | RGW rep3 | 64 | – | – | 122 | 467 | 1.149 | 6,65 | – | – |
| 5 s | 1 packgw | 64 | 4 | 1 | 59 | 1.084 | 1.388 | 9,11 | 2,7 | 244 |
| 5 s | 1 packgw | 64 | 4 | 4 | 102 | 624 | 934 | 5,25 | 7,9 | 456 |
| 5 s | 1 packgw | 64 | 8 | 1 | 93 | 687 | 1.015 | 7,66 | 2,6 | 283 |
| 5 s | 1 packgw | 64 | 8 | 4 | 109 | 579 | 914 | 6,38 | 3,9 | 418 |
| 5 s | 1 packgw | 64 | 16 | 1 | 114 | 555 | 899 | 7,59 | 1,9 | 338 |
| 5 s | 1 packgw | 64 | 16 | 4 | 116 | 547 | 868 | 7,53 | 2,0 | 363 |
| 5 s | RGW rep3 | 256 | – | – | 121 | 503 | 8.016 | 6,69 | – | – |
| 5 s | 1 packgw | 256 | 4 | 1 | 58 | 4.330 | 5.006 | 9,23 | 2,6 | 545 |
| 5 s | 1 packgw | 256 | 4 | 4 | 106 | 2.343 | 3.063 | 4,96 | 8,9 | 818 |
| 5 s | 1 packgw | 256 | 8 | 1 | 89 | 2.810 | 3.678 | 7,65 | 2,6 | 600 |
| 5 s | 1 packgw | 256 | 8 | 4 | 123 | 2.027 | 3.341 | 5,00 | 8,8 | 935 |
| 5 s | 1 packgw | 256 | 16 | 1 | 123 | 2.032 | 2.980 | 6,76 | 2,6 | 678 |
| 5 s | 1 packgw | 256 | 16 | 4 | 122 | 2.109 | 4.009 | 5,23 | 7,9 | 1.206 |
| 5 s | RGW rep3 | 64 | – | – | 120 | 455 | 1.135 | 6,73 | – | – |
| 5 s | 3 packgw | 64 | 4 | 1 | 111 | 561 | 928 | 7,25 | 2,4 | 156 |
| 5 s | 3 packgw | 64 | 4 | 4 | 112 | 557 | 892 | 7,02 | 2,6 | 188 |
| 5 s | 3 packgw | 64 | 8 | 1 | 114 | 557 | 910 | 8,40 | 1,4 | 156 |
| 5 s | 3 packgw | 64 | 8 | 4 | 119 | 532 | 851 | 8,34 | 1,4 | 159 |
| 5 s | 3 packgw | 64 | 16 | 1 | 109 | 551 | 1.275 | 9,49 | 1,0 | 153 |
| 5 s | 3 packgw | 64 | 16 | 4 | 111 | 543 | 1.241 | 9,44 | 1,0 | 149 |
| 5 s | RGW rep3 | 256 | – | – | 122 | 478 | 7.933 | 6,70 | – | – |
| 5 s | 3 packgw | 256 | 4 | 1 | 113 | 2.216 | 3.047 | 7,00 | 2,6 | 285 |
| 5 s | 3 packgw | 256 | 4 | 4 | 133 | 1.846 | 3.553 | 4,98 | 8,8 | 482 |
| 5 s | 3 packgw | 256 | 8 | 1 | 129 | 1.929 | 3.347 | 6,62 | 2,6 | 320 |
| 5 s | 3 packgw | 256 | 8 | 4 | 125 | 2.013 | 4.126 | 5,68 | 5,4 | 501 |
| 5 s | 3 packgw | 256 | 16 | 1 | 131 | 1.680 | 8.278 | 6,65 | 2,4 | 357 |
| 5 s | 3 packgw | 256 | 16 | 4 | 124 | 1.847 | 5.526 | 6,48 | 2,7 | 406 |

object 3-4 MB (3 gateway, c=64, batch 1 MiB, 1 lần mỗi ô): 4 làn 18,7 object/s, p50 3.373 ms, p99 5.534 ms; 16 làn 20,4 object/s, p50 2.103 ms, p99 11.340 ms; RGW 18,0 object/s, p50 1.412 ms, p99 12.483 ms.

Nhận xét:

- **Một gateway**: 4 làn × 1 MiB là cấu hình tệ nhất (132–134 object/s object 200-267 KB, 58 object/s object 500-667 KB, tức chưa bằng nửa RGW với object 500-667 KB).
  Tăng lô lên 4 MiB hoặc tăng số làn đều gỡ được giới hạn này: object 200-267 KB c=256 đạt 219–318 object/s (RGW 243), object 500-667 KB đạt 89–123 object/s (RGW 121); riêng 4 làn × 4 MiB: 278 và 102–106.
- **4 làn × 4 MiB tốn ít lần ghi HDD nhất** ở mọi nhóm (2,05–4,86 với object 200-267 KB; 4,96–7,02 với object 500-667 KB) vì lô lớn nhất; 16 làn chia PUT ra nhiều lô nhỏ
  (object 200-267 KB, 3 gateway, c=64: 1,0 object mỗi append, 7,4 lần ghi HDD mỗi object, nhiều hơn RGW 65%).
- **Nhiều làn hơn chỉ nhanh hơn ở vài ô** (object 200-267 KB 3 gateway c=64: 185 so với 160 object/s; object 500-667 KB 1 gateway c=256: 122 so với 106) và làm p99 xấu đi ở ô khác
  (object 500-667 KB 3 gateway: 1.241–1.275 ms so với ~900 ms ở c=64, 5,5–8,3 s so với 3,0–3,6 s ở c=256; object 3-4 MB: 11,3 s so với 5,5 s).
- Thông lượng cao nhất của cụm này gần như không đổi theo cấu hình (object 200-267 KB ~300 object/s ≈ 60 MB/s; object 500-667 KB ~125–133 object/s ≈ 65 MB/s; object 3-4 MB ~57 MB/s): giới hạn là HDD (3 bản sao), không phải gateway, một khi lô đủ lớn.

**Tải mở ở 50% (object 200-267 KB, 150 object/s, 3 gateway, batch 4 MiB, 10 phút mỗi cấu hình):**

| lanes | p50 từng phút | p99 từng phút | max | IO ghi HDD / object | Object/append | commit `ceph osd perf` TB |
| --- | --- | --- | --- | --- | --- | --- |
| 4 | 363–379 ms | 513–537 ms | 721 ms | **5,34** | 2,3 | 155 ms |
| 16 | 267–325 ms | 406–568 ms | 857 ms | 7,89 | 1,0 | 178 ms |

16 làn giảm p50 ~16% (PUT tới gặp làn rảnh, không phải chờ lần append trước) nhưng p99 không tốt hơn, và HDD phải ghi nhiều hơn 48% số lần (mỗi object một append), commit OSD chậm đi 15%.
Vì HDD là tài nguyên giới hạn và dùng chung với GET, **chọn 4 làn**.

**Mặc định chọn: `blob.lanes: 4`, `blob.batch_bytes: 4194304` (4 MiB).** Đã đổi trong `deploy/test/packgw.yaml` và `deploy/dev/packgw.yaml` (mặc định trong code vẫn là 1 MiB).

### 11.6 Bộ đệm PUT theo lớp kích thước: RSS và 503

1 gateway nhận toàn bộ kết nối (trường hợp xấu nhất cho một instance), `max_inflight_bytes` 1 GiB, 60 s, 1 lần mỗi ô (trước khi merge):

| Kịch bản | object/s | RSS lớn nhất | 503 | Ghi chú |
| --- | --- | --- | --- | --- |
| object 200-267 KB, c=256, batch 1 MiB | 131 | **306 MiB** | 0 | bộ đệm cũ: 256 × 8 MiB = 2.048 MiB chỉ riêng phần đệm |
| object 200-267 KB, c=256, batch 4 MiB | 272 | 662 MiB | 0 | lô lớn hơn giữ thêm bản sao của lô đang ghi |
| object 200-267 KB, c=64, batch 1 MiB | 128 | 295 MiB | 0 | |
| object 3-4 MB, c=256, batch 1 MiB | 15,0 | **2.218 MiB** | 0 | 256 × 4 MiB = đúng 1 GiB ngân sách; p50 16,6 s (quá tải) |

- Với object 200-267 KB ở c=256, RSS là 306 MiB (batch 1 MiB) hoặc 662 MiB (batch 4 MiB), **thấp hơn 3–7 lần** so với 2 GiB mà cách cấp cũ cần cho riêng bộ đệm; không có 503 do hết ngân sách.
  Với 3 gateway (mỗi instance ~85 kết nối) RSS mỗi instance 182–366 MiB (object 200-267 KB), 285–514 MiB (object 500-667 KB), ~970 MiB (object 3-4 MB).
- **`max_inflight_bytes` không phải trần RSS.** Ngân sách chỉ tính bộ đệm body; khi ghi, gateway chép body vào bộ đệm của lô, nên lúc cao điểm RSS ≈ 2,2 lần ngân sách
  (2.218 MiB với 256 object 3-4 MB đồng thời trên một instance). Khi đặt giới hạn bộ nhớ cho container, tính ~2,2 × `max_inflight_bytes` + ~100 MiB.
- Không lần chạy nào trong toàn bộ mục 11 có 503, nên đường trả 503 khi vượt ngân sách chưa được kiểm trên cụm (chỉ có unit test `internal/s3api/putbuf_test.go`).

### 11.7 Hết hạn sau khi merge `write-lc-opt`

- Thay đổi: job hết hạn chạy **mỗi giờ** cho mọi bucket (trước: bucket `window: day` chạy mỗi ngày); khoảng đệm trước khi xoá blob là **min(cửa sổ, 1 giờ)** (trước: nguyên một cửa sổ).
- Kiểm tra: test tích hợp mới `TestExpiryGrace` (`internal/packstore/packstore_integration_test.go`, pool `pack.data.rep3`) với `window: day` và `window: hour`:
  chạy job ở thời điểm (kết thúc cửa sổ + thời gian lưu + 1 giờ − 1 phút) thì blob **còn**; ở đúng (kết thúc cửa sổ + thời gian lưu + 1 giờ) thì blob **bị xoá**. Cả hai đạt.
  `TestExpiry` cũ (cửa sổ giờ, chết giữa chừng rồi chạy lại) vẫn đạt mà không phải sửa.
- Hệ quả: blob của cửa sổ W bị xoá ở lần chạy đầu tiên sau (kết thúc W + N ngày + 1 giờ), tức **trong 1–2 giờ** sau (kết thúc W + N ngày). Trước đây với `window: day` là 1–2 **ngày**.
  Dữ liệu sống tối đa tính từ lúc ghi: N ngày + ~26 giờ với `window: day` (object ghi đầu ngày), N ngày + ~3 giờ với `window: hour`. GET trả 404 đúng sau N ngày như cũ.
- Ảnh hưởng lên ghi (3 gateway, 4 làn, batch 4 MiB): `tools/expirybench` ghi 5.000 × 3 MB vào `pack.data.rep3` (229 blob 64 MiB + 200 object index), rồi job xoá tất cả trong **2,16 s**.
  PUT object 200-267 KB (c=64, 20 s, 1 lần mỗi ô): không có job 150 object/s, p50 423 ms, p99 610 ms; job bắt đầu ~5 s sau khi PUT chạy: 160 object/s, p50 394 ms, p99 576 ms. **Không thấy ảnh hưởng.**
  Chưa đo với lượng blob lớn hơn (hàng nghìn blob) vì giới hạn đĩa.

### 11.8 Cấu hình khuyến nghị cho từng cỡ object (replica 3)

| | object 200-267 KB | object 500-667 KB | object 3-4 MB |
| --- | --- | --- | --- |
| `max_blob_mib` | 16 | 16 | **16** (64 làm GET nguội p99 +31%, PUT không đổi) |
| `blob.batch_bytes` | **4 MiB** (+14% object/s và −24% lần ghi HDD ở c=256; không đổi ở c=64) | **4 MiB** (+12% object/s, −27% lần ghi HDD ở c=256) | không ảnh hưởng (mỗi object một append); dùng chung 4 MiB |
| `blob.lanes` | 4 | 4 | 4 (16 làn: p99 gấp đôi) |
| HAProxy `maxconn` mỗi gateway | 256 | 256 | 64 (quá 64 chỉ thêm hàng đợi và RAM) |
| `limits` | `max_inflight_puts: 1024`, `max_inflight_bytes: 1 GiB` | như bên | như bên; RAM container ≥ 2,5 GiB nếu để `maxconn` 256 |
| So với RGW rep3 | PUT: −18% ở c=64, +30% ở c=256; GET nguội p99 −21% | PUT ≈ RGW; GET nguội p99 −24% | PUT ≈ RGW; GET nguội p99 −29% |

`blob.batch_bytes` và `blob.lanes` là tham số chung của instance (không đặt riêng từng bucket); 4 MiB và 4 làn phù hợp cả ba cỡ nên dùng một cấu hình cho mọi bucket.
`deploy/test/packgw.yaml` đã có các giá trị này; `deploy/test/haproxy.cfg` đổi `maxconn` 64 → 256.

### 11.9 Giới hạn của mục này

1. Mọi giới hạn ở mục 8 vẫn đúng: 6 HDD giả lập, write cache giả định tắt (thông lượng ghi là cận dưới), host ảo, không có scrub.
2. Số lần chạy ít: PUT 11.2 mỗi ô 2 lần; quét 11.5, 11.6 và tải cố định 11.4 mỗi ô **1 lần**. Sai số giữa các lần 10–25% với object 200-267 KB. Kết luận chỉ dựa trên chênh lệch lớn hơn mức đó hoặc lặp lại ở nhiều ô.
3. 11.2/11.3/11.6 đo trước khi merge `write-lc-opt`, 11.4/11.5/11.7 đo sau; phần so sánh `pickLane` ở 11.5 cho thấy hai phiên bản không khác nhau đo được ở vòng kín, nhưng chưa đo lại GET nguội sau merge (merge không đổi đường đọc).
4. Chưa đo: tải cố định của RGW rep3 với object 200-267 KB và 5 s; tải cố định với 1 gateway; `lanes` 4 so với 16 ở tải mở cho object 500-667 KB và 30 s; object 500-667 KB với 1 gateway trước khi merge; tải trộn PUT/GET cho từng cỡ object; hết hạn với hàng nghìn blob.
5. Ở tải vừa (50%) gateway gom được ít object mỗi lần ghi (11.4). `blob.batch_wait` (mặc định 2 ms) dài hơn có thể gom tốt hơn ở tải vừa với cái giá thêm độ trễ; **chưa đo**.
6. Tải cố định giới hạn 256 (64 với object 3-4 MB) request cùng lúc và độ trễ tính từ lúc gửi; ở các mức đã đo trần này không bị chạm (nhịp đạt 99–100% nhịp đặt).
7. Đường trả 503 khi hết `max_inflight_bytes` chưa xảy ra trong lần đo nào.

## 12. Lượt lấy mốc qua TLS, 3 gateway so với 3 RGW

Ngày đo: 2026-12-16 (17:58–23:47 UTC). Đây là **lượt lấy mốc** của `docs/TEST-PLAN.md` (mục 8, bước b): code gateway hiện tại (image dựng từ `c31c8a3`; commit sau đó chỉ thêm test),
chưa tối ưu gì, đường vào theo plan (TLS, 3 RGW không qua HAProxy). Cụm như mục 2, không đổi BlueStore/OSD, không dựng lại cụm.
Số thô: `bench/results/tls-baseline*.jsonl` (client: `tls-baseline.jsonl`, OSD/HDD: `tls-baseline-osd.jsonl`, đếm phía gateway: `tls-baseline-gw.jsonl`),
mẫu 5 s của mọi lần chạy: `tls-baseline-raw.tar.gz`, bảng đầy đủ từng lần chạy: `tls-baseline-summary.txt` (`python3 bench/tls-summary.py`).
Chạy lại: `bench/run-tls-plan.sh` (xem 12.9).

### 12.1 Đường vào và cách dựng

```
Gateway:  s3bench --TLS 1.3--> haproxy:443 --HTTP--> packgw x3 (:8080) --librados--> Ceph
RGW:      s3bench --TLS 1.3--> rgw1:443 | rgw2:443 | rgw3:443 (beast ssl_port, không HAProxy) --librados--> Ceph
          (s3bench gắn mỗi kết nối vào một địa chỉ, xoay vòng; keep-alive)
```

- **3 RGW**: ba container `rgw1..3` trong `compose.yaml` (cùng image Ceph, cùng cụm, cùng zone/pool với RGW sẵn có trong container `ceph`).
  `dev/cluster/rgw-tls.sh` chép `ceph.conf` đã xuất, sao nguyên mục `[client.rgw.gw]` thành `[client.rgw.<tên>]` (nên thread pool 4096, `rgw_max_concurrent_requests` 20480,
  `objecter_*` giống prod; các `rgw_*` của prod nằm ở `[client]` dùng chung) và chỉ đổi `rgw_frontends` thành
  `beast ssl_port=443 ssl_certificate=... ssl_private_key=... ssl_options=no_sslv2:no_sslv3:no_tlsv1:no_tlsv1_1:no_tlsv1_2`. Keyring `client.rgw.rgwN` do `dev/cluster/start.sh` tạo và xuất.
  RGW cũ (`ceph:8000`, HTTP) vẫn chạy nhưng không nằm trên đường đo (dùng cho admin API và `radosgw-admin`). Tổng cộng 4 daemon RGW cùng chạy suốt lượt đo.
- **HAProxy**: thêm `bind :443 ssl crt ... ssl-min-ver TLSv1.3 alpn http/1.1` vào `deploy/dev/haproxy.cfg`; backend vẫn HTTP tới 3 gateway; đường HTTP `:8080` giữ nguyên.
- **CA và chứng chỉ**: `dev/tls/gen.sh` sinh CA nội bộ + chứng chỉ cho `haproxy`, `rgw1`, `rgw2`, `rgw3`, **cùng loại khoá ECDSA P-256**, vào `dev/tls/out/` (đã đưa vào `.gitignore`; khoá riêng không vào git).
  Kiểm bằng `openssl s_client`: cả bốn địa chỉ đều TLS 1.3, `TLS_AES_256_GCM_SHA384`, khoá 256 bit, xác minh qua CA đạt; thử TLS 1.2 vào RGW bị từ chối.
- **Cổng 443 không publish ra máy chủ** (chỉ `127.0.0.1:18080` cho HTTP của HAProxy như trước); client chạy trong container `dev` cùng mạng compose.
- **Client**: `tools/s3bench` thêm `-cacert` (HTTPS, TLS ≥ 1.3), `-endpoint a,b,c` (mỗi worker gắn một endpoint, nên `-c` kết nối chia đều; giữ keep-alive), `-mix bucket=min-max@trọng_số,...`
  (ba cỡ cùng lúc, mỗi cỡ một bucket), `-interval 1m` (mỗi phút một dòng, thêm p95). Cờ cũ giữ nguyên.
- **Kiểm tra** (`bench/run-tls-plan.sh check`): PUT và GET 329 object qua TLS ở cả hai hệ, 0 lỗi. Chia đều kết nối: client gửi RGW 110/109/110 PUT và 105/122/102 GET; phía RGW
  (`ceph daemon ... perf dump`, `rgw.req`) nhận +215/+231/+212 request; phía HAProxy → gateway: 110/113/106 PUT 200 trên ba instance.
  Gateway chạy `deploy/dev/packgw.yaml` không đổi: `lanes: 4`, `batch_bytes: 4 MiB`; bucket `obj-{2s,5s,30s}-r3` trên `pack.data.rep3` với `max_blob_mib: 16`;
  bucket RGW `rgw-obj-{2s,5s,30s}-r3` với placement `rep3` (257 shard index như prod).

### 12.2 Phương pháp

- Tải (plan mục 2): W2 = 200.000–267.000 B, W5 = 500.000–667.000 B, W30 = 3.000.000–4.000.000 B (kích thước rải đều), WMIX = ba cỡ cùng lúc vào ba bucket, tỉ lệ số object 15 : 6 : 1
  (trong 20 s thử: 544 : 215 : 41). Mỗi lần chọn cỡ ngẫu nhiên theo trọng số nên tỉ lệ giữ nguyên cả khi vòng kín. Khoá S3 dev lấy mặc định của `s3bench`, không in ra log.
- **Công suất tối đa**: PUT vòng kín 256 kết nối, 60 s, **1 lần** mỗi ô.
- **P3, P4**: PUT nhịp cố định 10 phút ở **50% và 80% công suất tối đa của hệ chậm hơn, cùng một nhịp cho hai hệ**. Hệ chậm hơn là RGW ở cả bốn tải (số object/s thấp hơn),
  nên nhịp là 50%/80% công suất RGW: W2 108,27 và 173,24 object/s; W5 53,80 và 86,08; W30 8,09 và 12,95; WMIX 59,50 và 95,21. 1 lần mỗi ô.
  `s3bench -rate -interval 1m`: nhịp mở (mỗi request có ô thời gian riêng), tối đa 256 request cùng lúc, độ trễ tính từ lúc gửi; một tiến trình cho cả 10 phút nên kết nối TLS không bị dựng lại giữa các phút.
- Trong **mọi** lần chạy lấy mẫu mỗi 5 s: `iostat -dxk` cho 6 HDD giả lập và 3 SSD giả lập (thiết bị loop), `ceph osd perf`, `docker stats` của gateway, RGW, HAProxy, container `ceph`, client, `/proc/stat` của máy chủ,
  `cost.usage` của iocost trên 6 HDD, và bộ đếm trước/sau của OSD như mục 3 (`snap`: số lần ghi HDD, deferred, WAL). Số thống kê chỉ lấy trong cửa sổ chạy của `s3bench`.
- Chạy **tuần tự** (không song song hai hệ), gateway trước, RGW sau, cho từng nhịp. Giữa hai lần chạy: xoá dữ liệu cả hai hệ (`rados rm` thẳng object blob/index/data), khởi động lại gateway, chờ HDD rảnh;
  khi máy chủ còn dưới 100 GB thì `bench/prodlike-reclaim.sh` (nên một số lần chạy bắt đầu ngay sau khi OSD vừa khởi động lại, cache nguội). Máy chủ thấp nhất còn 87 GB (không chạm ngưỡng dừng 40 GB). `noscrub`/`nodeep-scrub` bật trong lúc đo, đã bỏ.

### 12.3 Công suất tối đa (PUT vòng kín, 256 kết nối, 60 s, 1 lần)

| Tải | Hệ | object/s | MB/s | p50 ms | p95 ms | p99 ms | max ms | lỗi / 503 | IO ghi HDD / object |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | gateway | **244,7** | 57,1 | 1.037 | 1.581 | **1.835** | 2.314 | 0 / 0 | 2,77 |
| W2 | RGW | 216,5 | 50,6 | 516 | 3.927 | 5.264 | 5.787 | 0 / 0 | 4,25 |
| W5 | gateway | **119,5** | 69,8 | 2.082 | 3.217 | **3.492** | 4.228 | 0 / 0 | 5,75 |
| W5 | RGW | 107,6 | 62,8 | 747 | 7.294 | 8.011 | 8.689 | 0 / 0 | 8,16 |
| W30 | gateway | **26,4** | 92,5 | 9.371 | 11.718 | **12.582** | 13.782 | 0 / 0 | 29,16 |
| W30 | RGW | 16,2 | 56,6 | 7.430 | 52.312 | 58.783 | 62.400 | 0 / 0 | 36,56 |
| WMIX | gateway | **123,4** | 59,0 | 2.113 | 3.622 | **4.443** | 5.944 | 0 / 0 | 5,92 |
| WMIX | RGW | 119,0 | 57,5 | 690 | 10.548 | 11.477 | 12.370 | 0 / 0 | 6,97 |

- Object/s: gateway cao hơn RGW **+13% (W2), +11% (W5), +63% (W30), +4% (WMIX)**. Theo quy ước dưới 15% là ngang nhau thì chỉ W30 là hơn rõ; ba tải còn lại ngang nhau (sai số giữa các lần đo trước là 10–25%, ở đây mỗi ô chỉ 1 lần).
- p99 của gateway thấp hơn RGW **65% (W2), 56% (W5), 79% (W30), 61% (WMIX)**, nhưng p50 **cao hơn**: gấp 2,0 lần (W2), 2,8 (W5), 1,3 (W30), 3,1 (WMIX). Ở 256 kết nối cả hai đã quá tải;
  gateway chia đều thời gian chờ cho mọi request, RGW có đuôi dài (p95 gấp 7–15 lần p50 của chính nó).
- Mỗi cỡ của WMIX (vòng kín): p99 gateway 4.417 / 4.476 / 4.034 ms (object 200-267 KB / 5 s / 30 s) so với RGW 11.458 / 11.463 / 11.610 ms; p50 gateway 2.253 / 1.699 / 1.526 ms so với RGW 667 / 710 / 876 ms.
- Số lần ghi HDD mỗi object của gateway thấp hơn RGW ở cả bốn tải (−35%, −30%, −20%, −15%); byte ghi HDD / byte dữ liệu bằng nhau (3,01–3,04 so với 3,02–3,07, tức chỉ có hệ số bản sao).
  Gateway gom 10,7 object mỗi lần append (W2), 7,7 (W5), 2,0 (W30), 4,2 (WMIX).

### 12.4 Nhịp cố định 10 phút (P3 = 50%, P4 = 80%, cùng nhịp cho hai hệ)

Mọi ô: **đạt đúng nhịp đặt ở từng phút, 0 lỗi, 0 lần 503** (phía client và `packgw_requests_total`), không có backlog tăng dần. Cột p50 và p99 là khoảng min–max của 10 số theo phút.

| Tải | Mức | Nhịp (object/s) | Hệ | p50 ms | p99 ms (từng phút) | p99 cả 10 phút | max ms | IO ghi HDD / object |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | 50% | 108,27 | gateway | 344–362 | 482–1.048 | 527 | 1.612 | 7,05 |
| W2 | 50% | 108,27 | RGW | **238–249** | 328–348 | **338** | 595 | 6,16 |
| W2 | 80% | 173,24 | gateway | 408–442 | 593–996 | 639 | 1.315 | 4,50 |
| W2 | 80% | 173,24 | RGW | **275–295** | 393–482 | **428** | 841 | 4,74 |
| W5 | 50% | 53,80 | gateway | 259–320 | 409–488 | 458 | 646 | 14,50 |
| W5 | 50% | 53,80 | RGW | **245–255** | 338–359 | **350** | 450 | 11,78 |
| W5 | 80% | 86,08 | gateway | 446–530 | 677–1.361 | 893 | 1.958 | 9,57 |
| W5 | 80% | 86,08 | RGW | **295–319** | 426–609 | **495** | 800 | 8,98 |
| W30 | 50% | 8,09 | gateway | 240–279 | 297–375 | 341 | 544 | 38,94 |
| W30 | 50% | 8,09 | RGW | **194–203** | 259–661 | **280** | 1.041 | 36,55 |
| W30 | 80% | 12,95 | gateway | 308–374 | 506–1.806 | 999 | 2.528 | 38,98 |
| W30 | 80% | 12,95 | RGW | **272–291** | 388–664 | **490** | 955 | 36,60 |
| WMIX | 50% | 59,50 | gateway | 252–312 | 496–619 | 563 | 978 | 13,04 |
| WMIX | 50% | 59,50 | RGW | **231–241** | 350–446 | **384** | 746 | 10,41 |
| WMIX | 80% | 95,21 | gateway | 430–497 | 827–1.610 | 1.201 | 2.169 | 9,36 |
| WMIX | 80% | 95,21 | RGW | **299–327** | 639–986 | **793** | 2.212 | 7,77 |

**Ở mọi ô trong 8 cặp, gateway có p50 và p99 cao hơn RGW**: p99 cao hơn 22–104% (W2: +56%, +49%; W5: +31%, +80%; W30: +22%, +104%; WMIX: +47%, +51%), p50 cao hơn 16–59%.
Kết quả này ngược với vòng kín ở 12.3: khi tải dưới công suất, RGW trả lời nhanh hơn; gateway chỉ thắng khi hàng đợi dài (suy đoán: nhờ gom lô, chưa kiểm chứng riêng).
Mỗi cỡ trong WMIX (cả 10 phút) cũng vậy: ở 80%, p99 gateway 1.237 / 1.094 / 1.171 ms (2 s / 5 s / 30 s) so với RGW 764 / 793 / 953 ms; ở 50%, 522 / 515 / 722 so với 354 / 370 / 508 ms.

Số lần ghi HDD mỗi object ở nhịp vừa: gateway **cao hơn** RGW ở 50% (W2 7,05 so với 6,16; W5 14,50 so với 11,78; W30 38,9 so với 36,6; WMIX 13,0 so với 10,4) vì ở nhịp này gateway gom được ít
(W5 50%: 1,0 object mỗi append; W2 50%: 1,6; WMIX 50%: 1,0). Ở 80% hai hệ gần nhau (W2 4,50 so với 4,74 là hơn nhẹ; W5 9,57 so với 8,98; WMIX 9,36 so với 7,77).

### 12.5 Mức bận đĩa, CPU

Trung bình trong cửa sổ chạy của `s3bench`; "iocost" là phần ngân sách thiết bị của mô hình HDD đã dùng (như mục 3; %util của iostat bị dm-delay làm phồng nên không dùng làm độ bão hoà).
HDD: trung bình 6 ổ (trong ngoặc: ổ bận nhất). SSD: 3 ổ giả lập (loop trên file, không giới hạn).

| Lần chạy | iocost HDD | iostat %util HDD | HDD MiB/s mỗi ổ | SSD %util (đỉnh 5 s) | SSD IOPS mỗi ổ | commit OSD ms (avg / p95) |
| --- | --- | --- | --- | --- | --- | --- |
| W2 tối đa, gateway | 32,6 (36,3) | 85,7 | 27,1 | 79,8 (94,1) | 85 | 241 / 358 |
| W2 tối đa, RGW | 44,8 (62,0) | 94,9 | 24,5 | 95,2 (97,4) | 91 | 183 / 219 |
| W5 tối đa, gateway | 29,0 (34,8) | 84,3 | 33,9 | 91,0 (97,9) | 101 | 304 / 492 |
| W5 tối đa, RGW | 40,7 (59,2) | 95,4 | 30,4 | 92,2 (95,7) | 86 | 195 / 247 |
| W30 tối đa, gateway | 31,7 (37,0) | 83,9 | 42,8 | 63,1 (81,8) | 55 | 359 / 545 |
| W30 tối đa, RGW | 25,5 (34,0) | 72,8 | 26,0 | 42,3 (65,8) | 51 | 291 / 512 |
| WMIX tối đa, gateway | 39,4 (46,2) | 91,2 | 28,2 | 86,9 (97,8) | 86 | 268 / 402 |
| WMIX tối đa, RGW | 37,2 (44,1) | 94,2 | 27,8 | 88,7 (93,0) | 90 | 185 / 231 |
| W2 80%, gateway | 33,5 (35,9) | 94,4 | 19,8 | 91,2 (98,3) | 109 | 172 / 190 |
| W2 80%, RGW | 32,5 (35,4) | 96,1 | 19,7 | 97,6 (98,2) | 106 | 172 / 185 |
| W5 80%, gateway | 34,9 (37,5) | 94,6 | 24,4 | 88,3 (98,4) | 97 | 190 / 213 |
| W5 80%, RGW | 33,0 (37,0) | 95,4 | 24,2 | 97,9 (98,6) | 104 | 184 / 202 |
| W30 80%, gateway | 25,0 (31,0) | 71,0 | 21,8 | 57,3 (98,3) | 85 | 180 / 222 |
| W30 80%, RGW | 21,2 (27,7) | 66,2 | 21,7 | 72,0 (97,8) | 101 | 161 / 189 |
| WMIX 80%, gateway | 41,1 (47,0) | 96,1 | 22,5 | 91,6 (98,5) | 96 | 194 / 228 |
| WMIX 80%, RGW | 32,9 (36,3) | 94,9 | 21,9 | 97,8 (98,6) | 108 | 179 / 201 |

(Các ô 50% ở `tls-baseline-summary.txt`: iocost HDD 13–37%, SSD %util 45–98%.)

CPU (% của một nhân, trung bình; tổng các container cùng loại):

| Lần chạy | Gateway (3) | RGW (3) | HAProxy | container `ceph` (OSD, mon, RGW cũ) | client |
| --- | --- | --- | --- | --- | --- |
| W2 tối đa, gateway / RGW | 84 / 0 | 24 / 212 | 38 / 0 | 161 / 244 | 48 / 45 |
| W5 tối đa, gateway / RGW | 72 / 0 | 36 / 182 | 34 / 0 | 159 / 193 | 29 / 27 |
| W30 tối đa, gateway / RGW | 75 / 0 | 30 / 112 | 38 / 0 | 155 / 104 | 23 / 12 |
| WMIX tối đa, gateway / RGW | 72 / 0 | 35 / 173 | 30 / 0 | 149 / 189 | 35 / 31 |
| P4 W2 80%, gateway / RGW | 79 / 0 | 29 / 183 | 33 / 0 | 162 / 229 | 40 / 40 |
| P4 WMIX 80%, gateway / RGW | 75 / 0 | 28 / 154 | 29 / 0 | 158 / 181 | 29 / 26 |

(Cột RGW của hàng gateway và ngược lại là CPU nền của ba daemon RGW không nằm trên đường đo, ~25–35% của một nhân.)

- **Không có nút thắt CPU ở phần mềm**: cả ba gateway cộng lại 0,3–0,85 nhân, HAProxy 0,14–0,38 nhân (đỉnh 5 s: 0,63), ba RGW cộng lại 0,8–2,1 nhân, client trung bình dưới 0,5 nhân (đỉnh 0,67); máy chủ dùng 3,4–6,9 trong 32 nhân. RAM lớn nhất: gateway tổng 2,98 GiB (W30, 256 kết nối), ba RGW 5,4 GiB.
- **HDD không bão hoà theo iocost**: ở công suất tối đa iocost chỉ 25–45% (ổ bận nhất 34–62%), nhưng commit latency của OSD là 183–359 ms (so với 137–194 ms ở các nhịp 50–80%), hàng đợi HDD 2,9–5,3.
  Vì mô hình iocost chỉ tính chi phí theo IOPS/băng thông, nút thắt thật nằm ở chuỗi commit của OSD (mỗi lần ghi WAL/RocksDB chờ 9 ms của dm-delay, như mục 2.3: `osd bench` chỉ 54 MiB/s) chứ không phải ngân sách iocost.
  Mỗi HDD đọc+ghi 24–43 MiB/s khi tối đa (đã gồm 3 bản sao), sát giá trị `osd bench`.
- **SSD giả lập bận 80–98% ở hầu hết các lần chạy trừ W30** (kể cả mức 50% của W2, W5, WMIX), với chỉ 85–135 lần ghi mỗi giây mỗi ổ (W30 chỉ 50–100 ghi/s, bận 42–72%). Nguyên nhân: các "SSD" là loop trên file của ext4 trên đĩa ảo của máy chủ, mỗi commit đồng bộ (`fsync`)
  tốn 4–10 ms (fio đo trực tiếp trên cùng hệ tệp: 170 IOPS ghi 4 KiB `fsync` ở qd1, 481 ở qd4). Cả gateway (`omap_get` + `omap_set_if` cho mỗi object) lẫn RGW (index bucket) đều ghi index lên các ổ này, nên **SSD giả lập là nút thắt chung** và
  tiêu chí C5 (SSD bận < 70%) không đạt cho cả hai hệ trong môi trường này. Mức bận nền: khi cụm rảnh các ổ này chỉ ~2% (4 ghi/s), nhưng các daemon RGW tạo ra các đợt tải nền
  (~700–1.000 op/s đọc + ~400–650 op/s ghi lên pool `default.rgw.log`; các op quan sát được nhắm vào object `gc.N`; kéo dài hơn 9 phút sau khi khởi động lại RGW; chưa xác định chu kỳ) và các đợt này nằm trong mọi lần chạy của cả hai hệ
  (ví dụ W30 50%: 65 ghi/s nền trong khi tải chỉ ~8 object/s).

### 12.6 Chẩn đoán: vì sao gateway chậm hơn ở nhịp cố định (đo thêm, không thuộc plan)

Vì kết quả 12.4 ngược với 12.3 và gateway luôn chạy trước RGW trong mỗi cặp, đã đo thêm W2 nhịp 108,27 object/s (50%), mỗi đường vào 3 phút, **xen kẽ thứ tự** và thêm đường gateway **không TLS**
(HAProxy `:8080` HTTP). Bảng (`diag-*` trong `tls-baseline.jsonl`):

| Thứ tự | Đường vào | p50 ms (từng phút) | p95 ms | p99 ms | max ms |
| --- | --- | --- | --- | --- | --- |
| 1 | RGW TLS | 234 / 239 / 244 | 302 | 334 | 589 |
| 2 | gateway, HAProxy TLS :443 | 362 / 355 / 347 | 460 | 511 | 640 |
| 3 | gateway, HAProxy HTTP :8080 | 347 / 338 / 336 | 441 | 498 | 803 |
| 4 | RGW TLS | 237 / 238 / 238 | 302 | 331 | 385 |
| 5 | gateway, HAProxy TLS :443 | 368 / 362 / 353 | 470 | 523 | 689 |

- **Thứ tự chạy không giải thích được chênh lệch** (RGW chạy trước và chạy sau đều ~238 ms; gateway chạy thứ 2 và thứ 5 đều ~355–365 ms).
- **TLS và hop HAProxy tốn ~15–25 ms p50** (trung bình các phút: TLS 355 và 361 so với HTTP 337 ms), chỉ là một phần nhỏ trong ~120 ms chênh lệch với RGW.
- Phần còn lại nằm trong đường PUT của gateway: mỗi PUT gồm tuần tự `append` vào blob (chung lô với object khác, trên HDD) → `omap_get` (kiểm trùng, `dedupe: check`) → `omap_set_if` (index), hai lần sau nằm trên SSD (`Store.Put`/`putIfAbsent` trong `internal/packstore/packstore.go`); đếm phía gateway ở W2 50%: 0,62 `append`, 0,99 `omap_get`, 1,00 `omap_set_if` mỗi object.
  **Suy đoán chưa kiểm chứng**: hai lần tuần tự đi qua SSD giả lập sau khi ghi blob xong (đang bận 85–98%, mỗi commit 4–10 ms, hàng đợi ~1,5) cộng với chờ gom lô trước khi `append`. Cần đo từng chặng trong gateway (hoặc ghi vết thời gian từng RADOS op) mới kết luận được; không đụng `internal/` trong lượt này.
- So với các số đo HTTP trước đây (mục 11.2: gateway 3 instance, batch 4 MiB, c=256: 299–309 object/s object 200-267 KB), W2 hôm nay chỉ 245 object/s (−18–21%); RGW 217 object/s (3 RGW, TLS) gần bằng 230 object/s của 1 RGW HTTP.
  Việc có 3 RGW thay vì 1 không làm RGW nhanh hơn, phù hợp với kết luận storage (HDD và SSD giả lập) là giới hạn. Mức giảm của gateway chưa tách được giữa TLS, HAProxy và các daemon RGW nền (chưa đo vòng kín không TLS). W30: 26,4 object/s hôm nay
  so với 19 trước đây vì khác kích thước (3–4 MB, trung bình 3,5 MB, so với 2–4 MB) và `batch_bytes` 4 MiB (2,0 object mỗi append, trước đây 1 MiB nên mỗi object một append); 92 so với 57 MB/s.

### 12.7 Đối chiếu tiêu chí của plan (mục 5)

**C1 (PUT của gateway vượt trội RGW: object/s tối đa cao hơn VÀ p99 thấp hơn ít nhất 50%, ở cả bốn tải, 0 lỗi, 0 lần 503): KHÔNG ĐẠT.**

| Tải | Object/s tối đa (P2) | p99 vòng kín 256 kết nối (P2) | P3 (50%): p99 gateway / RGW | P4 (80%): p99 gateway / RGW | Kết luận |
| --- | --- | --- | --- | --- | --- |
| W2 | +13% (ngang nhau) | **−65%** (đạt) | 527 / 338 ms (**+56%**) | 639 / 428 ms (**+49%**) | không đạt |
| W5 | +11% (ngang nhau) | **−56%** (đạt) | 458 / 350 ms (**+31%**) | 893 / 495 ms (**+80%**) | không đạt |
| W30 | **+63%** (đạt) | **−79%** (đạt) | 341 / 280 ms (**+22%**) | 999 / 490 ms (**+104%**) | không đạt |
| WMIX | +4% (ngang nhau) | **−61%** (đạt) | 563 / 384 ms (**+47%**) | 1.201 / 793 ms (**+51%**) | không đạt |

- Đạt: p99 ở vòng kín 256 kết nối thấp hơn RGW 56–79% ở cả bốn tải; object/s tối đa cao hơn ở cả bốn tải nhưng chỉ W30 vượt ngưỡng 15%; 0 lỗi, 0 lần 503 ở mọi lần chạy.
- **Không đạt**: ở nhịp cố định (P3, P4), thước đo mà plan coi là chính vì nguá»n ghi gửi theo nhịp, gateway có p50 và p99 **cao hơn** RGW ở cả 16 ô (8 cặp tải × mức, gồm từng cỡ trong WMIX).
  Phần "p99 thấp hơn 50%" ở vòng kín là hiệu ứng hàng đợi dài (gateway công bằng hơn khi quá tải), không phải gateway nhanh hơn ở tải thực.
  Chênh lệch này lặp lại khi đổi thứ tự và bỏ TLS (12.6), nên không phải do thứ tự chạy hay chi phí TLS.

**C4 (HDD còn dư ≥ 20% thời gian rảnh ở nhịp 80%): ĐẠT theo iocost nhưng không có ý nghĩa; KHÔNG ĐẠT nếu đo bằng %util.**

| Tải (P4, 80%) | iocost HDD gateway (ổ bận nhất) | iocost HDD RGW | HDD rảnh theo iocost (gateway) | %util iostat gateway / RGW |
| --- | --- | --- | --- | --- |
| W2 | 33,5% (35,9) | 32,5% | 66% | 94,4 / 96,1 |
| W5 | 34,9% (37,5) | 33,0% | 65% | 94,6 / 95,4 |
| W30 | 25,0% (31,0) | 21,2% | 75% | 71,0 / 66,2 |
| WMIX | 41,1% (47,0) | 32,9% | 59% | 96,1 / 94,9 |

- Theo iocost, HDD dùng 25–41% ở 80% nhịp, dư 59–75% (hơn ngưỡng 20% nhiều), và RGW cũng vậy (21–33%). Nhưng ở **công suất tối đa** iocost cũng chỉ 25–45% (cả hai hệ): HDD giả lập chưa hề hết ngân sách khi hệ đã bão hoà (nút thắt là chuỗi commit của OSD và SSD giả lập, 12.5),
  nên "còn dư HDD" không đủ để kết luận có chỗ cho LC. Theo %util, HDD bận 94–96% ở W2, W5, WMIX (dư dưới 6%) nhưng %util bị dm-delay làm phồng nên cũng không dùng được. Vì vậy C4 **chưa kết luận được** bằng số đo này; cần L2 (PUT 80% cùng lúc với LC), chưa chạy.
- Phần còn lại của C4 ở tải tối đa (P2): CPU không chạm trần (12.5) — đạt; số lần ghi HDD mỗi object thấp hơn RGW ở cả bốn tải (2,77 so với 4,25; 5,75 so với 8,16; 29,2 so với 36,6; 5,92 so với 6,97) — **đạt**; hệ số byte ghi bằng nhau (~3,0) — ngang nhau.
  Ở nhịp vừa (P3, P4) số lần ghi HDD mỗi object của gateway lại **cao hơn** RGW ở 7/8 ô (12.4).
- C5 (phụ): SSD bận 80–98% ở hầu hết các lần chạy cả hai hệ (12.5): không đạt cho cả hai, do môi trường mô phỏng.

### 12.8 Giới hạn của lượt đo này

1. Mỗi ô **1 lần** (công suất tối đa 60 s, P3/P4 10 phút); sai số giữa các lần với object 200-267 KB trước đây là 10–25%. Chênh lệch dưới 15% coi là ngang nhau. Kết luận chỉ dựa vào chênh lệch lớn hơn hoặc lặp lại ở nhiều ô; chênh lệch p50/p99 ở 12.4 lặp lại ở 16/16 ô và ở phép chẩn đoán 12.6.
2. Nhịp P3/P4 lấy theo RGW (hệ chậm hơn ở cả bốn tải), nên 80% nhịp RGW chỉ bằng 71% (W2), 72% (W5), 49% (W30), 77% (WMIX) công suất tối đa của gateway; gateway chưa được đo ở sát công suất của nó với nhịp cố định.
3. SSD giả lập (loop trên ext4, `fsync` 4–10 ms) bão hoà ở 85–135 ghi/s mỗi ổ và các daemon RGW tạo tải nền không đều trên pool log (12.5): số tuyệt đối (đặc biệt p50) bị ảnh hưởng, cả hai hệ chịu như nhau; C5 không đánh giá được ở môi trường này.
   Chưa đo lại khi tắt hết daemon RGW nền (không làm được với hệ RGW).
4. Ghi HDD của mô hình (write cache tắt, `osd bench` 54 MiB/s) chậm hơn prod ~3 lần (mục 2.3): số tuyệt đối là cận dưới; so sánh tương đối vẫn dùng được.
5. Client (`s3bench`) và cụm cùng một máy chủ; client dùng trung bình dưới 0,5 nhân, máy chủ 3,4–6,9 trong 32 nhân, nên không phải nút thắt.
6. Dữ liệu được xoá giữa các lần chạy nhưng ảnh đĩa (sparse) chỉ nhỏ lại khi `prodlike-reclaim.sh` chạy; một số lần chạy bắt đầu ngay sau khi OSD khởi động lại (cache nguội), cả hai hệ đều gặp.
7. **Chưa đo**: P1 (64 kết nối), P2 lặp lại 3 lần, G1/G2 (GET), L1–L3 (LC), tải vòng kín không TLS để tách chi phí TLS/HAProxy khỏi chênh lệch với số đo HTTP cũ, tối ưu HAProxy (plan mục 7 việc 9).
8. Kết quả không bất thường về bậc độ lớn so với các lần đo HTTP trước (khác 10–60%, đã giải thích ở 12.6 trừ phần giảm của gateway ở W2/W5, chưa tách được nguyên nhân).

### 12.9 Chạy lại

```
bench/run-tls-plan.sh check                 # TLS, PUT/GET, chia đều kết nối (xoá dữ liệu sau đó)
bench/run-tls-plan.sh cal:W2 cal:W5 cal:W30 cal:WMIX      # công suất tối đa (vòng kín 256 kết nối, 60 s)
bench/run-tls-plan.sh sus:W2 sus:W5 sus:W30 sus:WMIX      # P3 và P4, mỗi lần 10 phút, hai hệ, cùng nhịp
bench/run-tls-plan.sh diag:W2               # chẩn đoán 12.6
bench/run-tls-plan.sh summary               # = python3 bench/tls-summary.py
PREFIX=tls-accept CAL_FROM=tls-baseline bench/run-tls-plan.sh sus:W2   # lượt nghiệm thu: ghi vào tls-accept*, dùng lại nhịp của lượt lấy mốc
```

Biến (đầu `bench/run-tls-plan.sh`): `PREFIX` (tiền tố file kết quả), `CAL_FROM` (lấy công suất tối đa từ file nào), `SUS_RATE_<tải>_<mức>` (ép nhịp), `SYSTEMS` (`gw rgw`), `SUS_MIN`, `SUS_PCTS`, `CAL_D`, `CAL_C`, `MINFREE`, `RECLAIM_BELOW`.
Dựng môi trường: `dev/tls/gen.sh` (CA và chứng chỉ), `docker compose up -d rgw1 rgw2 rgw3 haproxy` sau khi `dev/cluster/start.sh` đã xuất keyring (container `ceph` khởi động lại cho keyring `client.rgw.rgwN`, nếu cụm dựng trước khi có thay đổi này thì chạy lại `ceph auth get-or-create` như trong `start.sh`).
Chạy script này sẽ khởi động lại `packgw` và xoá dữ liệu trong sáu bucket `obj-*-r3` và `rgw-obj-*-r3` (chỉ dev).

## 13. Vòng 1: tách thời gian từng chặng và A/B/C/D (2026-12-17)

Merge `opt-round1` (`lane_policy`, `pack_spill_bytes`, `replica_align`, metric theo chặng) vào `main`; gateway cấu hình A (`lane_policy: spread`, `replica_align: 0`) giống lúc lấy mốc.
Cách đo như mục 12 (`bench/run-tls-plan.sh`, nhịp 108,27 / 173,24 (W2) và 53,80 / 86,08 (W5) object/s, TLS), nhưng **mỗi ô 3 phút, 1 lần** (riêng W2 cấu hình A có 2 lần: `r1-stage` và `r1-A`); điều khiển bằng `bench/run-r1.sh`, bảng bằng `bench/r1-summary.py`.
Số thô: `bench/results/r1-*.jsonl`, `r1-summary.txt` (mọi ô), `r1-raw.tar.gz` (mẫu 5 s). Test: `gofmt`, `go vet` (cả `-tags integration`), `go test ./...` đạt; test tích hợp chỉ hỏng `TestExpiry`, **hỏng giống hệt ở `61722a0` trước merge** (không do vòng 1).

### 13.1 Tách chặng của gateway (W2, cấu hình A, 3 gateway cộng lại) so với RGW cùng thời điểm

Chờ hàng đợi tính mỗi object; append tính mỗi lần append (một lô gồm nhiều object, nên là cận trên của thời gian append mà từng object chịu); index tính mỗi PUT.

| Nhịp | Hệ | p50 / p99 ms | object / append | chờ hàng đợi ms | append ms | index ms | tổng ba chặng ms | `ceph osd perf` commit HDD / SSD ms |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 50% | gateway (`r1-stage`) | 354 / 530 | 1,62 | 107 | 174 | 60 | 341 | 149 / 48 |
| 50% | gateway (`r1-A`, lần 2) | 338 / 492 | 1,56 | 99 | 167 | 59 | 325 | 144 / 47 |
| 50% | RGW | 235 / 326 | | | | | | 146 / 49 |
| 80% | gateway (`r1-stage`) | 405 / 619 | 2,89 | 128 | 194 | 73 | 395 | 167 / 58 |
| 80% | gateway (`r1-A`) | 417 / 617 | 3,00 | 132 | 201 | 74 | 407 | 170 / 59 |
| 80% | RGW | 281 / 421 | | | | | | 171 / 59 |

Thiết bị (trung bình trong cửa sổ, `iostat`): SSD giả lập `%util` 86–91 (gateway) và 97 (RGW), `w_await` 6,7–9,0 ms, 109–137 ghi/s mỗi ổ; HDD giả lập `%util` 93–95, `w_await` 18–23 ms.

Nền của SSD giả lập (`dev/cluster/disks.sh`): mỗi "SSD" là file `/var/lib/go-rgw-disks/nvmeN.img` trên ext4 của `/dev/vda1` (`relatime,discard,commit=30`), gắn bằng `losetup --direct-io=on`, **không giới hạn gì thêm**; "HDD" là file `hddN.img` cùng ext4, loop, rồi `dm-delay` 9 ms đọc/ghi, rồi loop, cộng iocost.
fio (`bench/r1-fio-base.sh`, file thử 2 GiB trong `/var/lib/go-rgw-disks`, thiết bị loop và dm-delay dựng mới cùng kiểu rồi gỡ, **không ghi lên thiết bị OSD**; 4 KiB, qd1, `psync`, `direct=1`, 20 s, 1 lần mỗi dòng; `bench/results/r1-fio-base.txt`):

| Nền | `--fsync=1`: ghi + fsync mỗi giây (1/iops = chu kỳ) | `--sync=1` (O_SYNC): iops | clat ghi p50 / p99 ms (fsync=1) |
| --- | --- | --- | --- |
| file trên ext4 (nền chung) | 120,8 (8,3 ms) | 161,8 | 1,96 / 17,96 |
| loop direct-io (kiểu SSD giả lập) | 152,3 (6,6 ms) | 150,6 (clat p50 6,2; p99 12,4 ms) | 1,73 / 7,96 |
| loop + dm-delay 9 ms + loop (kiểu HDD giả lập, chưa có iocost) | 38,2 (26,2 ms) | 29,1 (clat p50 34,3 ms) | 11,08 / 19,27 |

Đã đo: một ghi đồng bộ trên "SSD" giả lập tốn khoảng 6–8 ms và tối đa ~150 lần mỗi giây ở qd1, trùng với `w_await` 6–9 ms của iostat lúc chạy tải; đây là độ trễ fsync của đĩa ảo máy chủ, không phải của SSD thật (thường ≤ 0,1–0,2 ms).

Nhận xét (đo được, trừ khi ghi là suy đoán):
- Ba chặng của gateway cộng lại (325–407 ms) bằng p50 đầu cuối trừ ~10–15 ms (TLS, HAProxy, phân tích request). **Chờ hàng đợi chiếm 30%, append 50%, index 17%**, tuần tự.
- Chênh lệch p50 với RGW (~100–135 ms ở W2) xấp xỉ đúng bằng chặng chờ hàng đợi (99–132 ms). Mỗi lane xử lý tuần tự một lô, và mỗi lô mất ~170–200 ms (độ trễ commit HDD ~145–170 ms, hai hệ như nhau), nên 12 lane (4 lane × 3 instance) ở 108 object/s với 1,6 object mỗi lô đã gần 100% bận (tính: 108/1,56/12 × 0,167 s ≈ 0,96): đây là suy diễn từ số đo, chưa kiểm bằng cách đổi `lanes`.
- Chặng index (55–74 ms) tương ứng với commit SSD của `ceph osd perf` (47–59 ms), mà SSD giả lập chịu độ trễ fsync của máy chủ (6–9 ms mỗi lần) và bận 86–97% ở **cả hai hệ**. Phần này của độ trễ là của môi trường; trên SSD thật nó nhỏ hơn rất nhiều (suy đoán, chưa đo).
- HDD: commit 145–170 ms ở cả gateway và RGW, tức đây là mức sàn chung dưới tải này, không phải chỗ gateway thua.

### 13.2 A/B/C/D (gateway, W2 và W5, 3 phút mỗi ô, 1 lần; thứ tự xen kẽ A B C D / D C B A / B A D C / C D A B)

A `spread`, `replica_align` 0. B `pack`, 0. C `pack`, 4096. D `pack`, 65536. Mọi ô 0 lỗi, 0 lần 503, đạt đúng nhịp. Chờ hàng đợi / append / index theo ms (như 13.1); đệm = byte đệm mỗi object; tràn = số lần object tràn sang lane kế (`lane_spills`).

| Ô | CH | p50 / p99 ms | object / append | chờ / append / index ms | tràn | đệm B/obj | HDD ghi IO / object | commit HDD / SSD ms |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 50% | A | 338 / 492 | 1,56 | 99 / 167 / 59 | 0 | 0 | 7,27 | 144 / 47 |
| W2 50% | B | 316 / 475 | 6,19 | 88 / 164 / 57 | 0 | 0 | 4,30 | 133 / 44 |
| W2 50% | C | 312 / 463 | 6,10 | 88 / 162 / 55 | 0 | 333 | 3,87 | 130 / 42 |
| W2 50% | D | 309 / 460 | 6,04 | 86 / 160 / 55 | 0 | 5.467 | 3,88 | 128 / 41 |
| W2 80% | A | 417 / 617 | 3,00 | 132 / 201 / 74 | 0 | 0 | 4,55 | 170 / 59 |
| W2 80% | B | 396 / 626 | 6,16 | 124 / 194 / 66 | 7.938 | 0 | 3,69 | 158 / 52 |
| W2 80% | C | 386 / 704 | 5,99 | 122 / 189 / 66 | 7.537 | 341 | 3,33 | 153 / 52 |
| W2 80% | D | 404 / 656 | 6,13 | 126 / 195 / 70 | 8.286 | 5.312 | 3,25 | 160 / 55 |
| W5 50% | A | 284 / 464 | 1,00 | 21 / 187 / 61 | 0 | 0 | 14,58 | 157 / 47 |
| W5 50% | B | 325 / 498 | 3,08 | 89 / 167 / 54 | 58 | 0 | 9,34 | 137 / 40 |
| W5 50% | C | 332 / 521 | 3,12 | 92 / 171 / 53 | 92 | 656 | 8,34 | 136 / 38 |
| W5 50% | D | 339 / 529 | 3,17 | 92 / 174 / 58 | 104 | 10.208 | 8,22 | 139 / 42 |
| W5 80% | A | 474 / 1.094 | 1,75 | 155 / 235 / 71 | 0 | 0 | 9,55 | 191 / 57 |
| W5 80% | B | 578 / 1.616 | 3,34 | 210 / 303 / 77 | 8.739 | 0 | 7,78 | 201 / 60 |
| W5 80% | C | 491 / 1.193 | 3,27 | 170 / 257 / 65 | 7.717 | 627 | 7,07 | 185 / 51 |
| W5 80% | D | 494 / 1.123 | 3,28 | 168 / 252 / 69 | 7.567 | 10.005 | 7,03 | 188 / 54 |

RGW cùng nhịp (mục 12.4, lượt mốc; W2 còn có lần cùng thời điểm ở 13.1): W2 50% p50 235–249 / p99 326–348, 6,2 IO HDD/object; W2 80% 275–295 / 393–482 (13.1: 281 / 421), 4,7; W5 50% 245–255 / 338–359, 11,8; W5 80% 295–319 / 426–609, 9,0.

Đọc kết quả (1 lần mỗi ô; độ lặp: hai lần A ở W2 lệch p50 3–5%, p99 ≤ 8%, nên chênh dưới ~5–10% là chưa phân biệt được):
- **`pack` giảm rõ số lần ghi HDD mỗi object**: W2 −41% (50%) và −19% (80%) so với A (B); với C thêm ~10% nữa. W2 ở 50% còn 3,9 so với RGW 6,2; W5 50% 8,3 so với RGW 11,8. Mỗi lô gom ~6 object (W2) thay vì 1,6; HDD `%util` giảm 93 → 65–67 ở 50%.
- **Độ trễ chỉ đổi ít và không đồng chiều**: W2 p50 −6% đến −9% (50%), −3% đến −7% (80%); W5 **tệ hơn** +14% đến +19% ở 50%, +4% đến +22% ở 80% (B tệ nhất, p99 1.616 so với 1.094). Lý do khớp số đo: `pack` dồn object vào ít lane nên chờ hàng đợi tăng (W5 50%: 21 → 89 ms) trong khi append mỗi lần không ngắn đi (160–190 ms, vì cùng độ trễ commit HDD). Không cấu hình nào đưa p50 xuống RGW: tốt nhất 309–316 ms so với 235–249 (W2 50%), 386 so với 275–295 (W2 80%), 325–339 so với 245–255 (W5 50%), 491–494 so với 295–319 (W5 80%).
- `replica_align` 4096 (C) so với B: ít hơn ~10% IO HDD/object (4,30 → 3,87; 3,69 → 3,33; 9,34 → 8,34; 7,78 → 7,07), latency không phân biệt được, đệm 330–660 B/object. 65536 (D) không thêm lợi so với 4096 về IO (3,88; 3,25; 8,22; 7,03) mà đệm gấp ~16 lần (5–10 KB/object). Chọn C trong ba cấu hình `pack`.
- Số lần tràn lane ở 80%: 7.500–8.700 trên ~31.000 object (~25%); ở 50% hầu như không tràn (W5: 58–104).

### 13.3 Công suất tối đa (vòng kín 256 kết nối, 60 s, 1 lần)

| Tải | Cấu hình | object/s | p50 / p99 ms | object / append | chờ / append / index ms | HDD ghi IO / object | tràn |
| --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | A | 237,5 | 1.066 / 1.967 | 10,68 | 434 / 514 / 87 | 2,79 | 0 |
| W2 | C | 256,3 | 979 / 1.772 | 10,71 | 383 / 476 / 88 | 2,53 | 11.779 |
| W5 | A | 120,1 | 2.075 / 3.690 | 7,68 | 1.237 / 718 / 95 | 5,76 | 0 |
| W5 | C | 119,5 | 2.099 / 3.610 | 7,73 | 1.237 / 729 / 92 | 5,49 | 5.624 |

(Lượt mốc mục 12.3: gateway 244,7 và 119,5 object/s.) Ở tải tối đa, C so với A: W2 +8% object/s, −10% p99, −9% IO HDD/object; W5 ngang nhau. Cả hai khác biệt nằm trong sai số giữa các lần đo (10–25%).
Ở vòng kín hàng đợi dài nên lô đã đầy (10,7 object/lô) và `spread`/`pack` gần như giống nhau; khác biệt của vòng 1 chỉ xuất hiện ở nhịp vừa.

### 13.4 Giới hạn và việc tiếp theo

- Mỗi ô một lần, 3 phút; fio một lần mỗi nền; `ceph osd perf` là giá trị trung bình trong cửa sổ của số làm tròn nguyên ms mà Ceph báo. Tách chặng là trung bình, không phải phân vị; "append" là trung bình mỗi lần append, không trọng số theo số object.
- Chưa thử: tăng `lanes` (suy diễn ở 13.1 dự đoán chặng chờ hàng đợi giảm nhưng IO HDD/object tăng), `pack_spill_bytes` khác mặc định, đo trên SSD không bị fsync máy chủ làm chậm. Không đổi BlueStore, OSD hay nền giả lập trong lượt này.
- Kết luận cho plan: vòng 1 giảm IO HDD/object (hướng đúng cho C4) nhưng **không thu hẹp khoảng cách p50/p99 với RGW ở nhịp cố định (C1)**; chặng chờ hàng đợi (lane tuần tự) là phần có thể tối ưu, chặng index phần lớn do SSD giả lập.

## 14. Vòng 2: SSD giả lập trên RAM, đọc dedupe song song, ma trận lane (2026-12-17)

**Nền đã đổi, số mục 12 và 13 không so trực tiếp được với mục này.** 3 OSD "ssd" (osd.6-8) nay là file `nvmeN.img` 5 GiB trên tmpfs `/var/lib/go-rgw-disks-ram` (`NVME_BACKING=ram`, commit `e5f47c2`; tmpfs chiếm tới 15 GB RAM). HDD giả lập giữ nguyên (loop + dm-delay 9 ms + iocost, trên ext4 của `/dev/vda1`). **Cụm dev phải dựng lại nếu máy khởi động lại** (tmpfs mất dữ liệu; dùng `dev/cluster/replace-ssd-osd.sh` và `disks.sh`). Gateway nay có thêm: đọc dedupe song song với append, metric index get/set (merge `opt-round2`, `4f5b925`).
Đã chạy trên máy dùng chung: **từ ~07:44 có tiến trình của dự án khác trên máy chạy `go test -tags integration -race ...` và docker (không phải của tôi, không dừng)**, load trung bình 20–50 trên 32 lõi, `w_await` HDD ở các ô `cal` sau đó 27–92 ms (so với 15–25 ms ở nhịp cố định). Hệ quả ở 14.4.

### 14.1 Nền SSD, test

| | Trước (ext4 trên `/dev/vda1`, mục 13.1) | Sau (tmpfs) |
| --- | --- | --- |
| fio 4 KiB qd1 `--fsync=1` trên thiết bị loop kiểu SSD | 152 ghi/s, clat p50 1,73 / p99 7,96 ms | 12.490 ghi/s, p50 0,04 / p99 0,08 ms |
| fio `--sync=1` (loop SSD) | 150,6 ghi/s | 10.183 ghi/s |
| fio file trên nền chung | 121 / 162 ghi/s | 443.865 / 576.290 ghi/s |
| fio HDD giả lập (`fsync=1`) | 38,2 ghi/s, p50 11,1 ms | 53,7 ghi/s, p50 9,2 ms |
| `ceph osd perf` commit SSD (osd.6-8) khi có tải | 47–59 ms | 0–2 ms |
| iostat SSD `%util` / `w_await` | 86–97 % / 6,7–9 ms | 1,4–5 % / 0,1 ms |

(`bench/results/r2-fio-ram.txt`, `r1-fio-base.txt`; fio trên file thử và thiết bị loop dựng mới, không ghi lên thiết bị OSD.) Chặng index nay chỉ còn: get 0,9 ms, set 2,6–3,7 ms (W2) so với 55–74 ms trước đây. Sau khi chạy xong, RAM còn khả dụng ~15–17 GB.
Test sau merge vòng 2, chạy một mình (không có benchmark): `go vet ./...` và `go vet -tags integration ./...` sạch; `go test -count=1 -race ./...` đạt cả 7 gói có test (auth, blob, config, index, keyparse, packstore, s3api); `go test -tags integration -count=1 ./...` đạt (auth, blob, config, index, keyparse, packstore 8,0 s, radosx 3,3 s, s3api). `TestExpiry` (commit `986f978`): mốc "ghi" cũ là `now-72h` cắt theo giờ, nên khi chạy lúc 22:00–01:00 UTC ba cửa sổ giờ rơi vào hai ngày UTC khác nhau, job xóa mức ngày (D+48h) bỏ sót; nay mốc cố định là 4 ngày trước, 03:00–05:00 UTC. Lỗi nằm ở test, không phải code.

### 14.2 Mốc mới: gateway G0 so với RGW (nhịp cố định 3 phút, 1 lần mỗi ô; mỗi lượt `r2-base`, bảng đầy đủ ở `r2-summary.txt`)

G0 = `pack`, `pack_spill_bytes` mặc định (= `batch_bytes`), `lanes: 4`, `replica_align: 4096`, `dedupe: check`. Nhịp theo công suất RGW đo mới (vòng kín 256 kết nối, 60 s, 2 lần): W2 184 / 181, W5 92,5 / 92,4, W30 16,3 / 16,3, WMIX 115,6 / 121,9 object/s (p50 350 / 529 / 9.607 / 617 ms). Nhịp 50%/80%: W2 91,97 / 147,16; W5 46,23 / 73,97; W30 80% 13,05; WMIX 80% 97,52 object/s. Mọi ô 0 lỗi, 0 lần 503, đạt đúng nhịp. Chặng: chờ hàng đợi / append (mỗi lần).

| Ô | Hệ | p50 / p99 ms | object / append | chờ / append ms | HDD ghi IO / object | HDD %util | SSD %util | xung đột index |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 50% | G0 | 286 / 384 | 4,95 | 114 / 159 | 4,43 | 67 | 1,7 | 393 |
| W2 50% | RGW | 164 / 232 | | | 7,21 | 94 | 5,0 | |
| W2 80% | G0 | 322 / 467 | 7,04 | 130 / 180 | 3,31 | 74 | 2,0 | 1.204 |
| W2 80% | RGW | 191 / 295 | | | 5,26 | 97 | 7,0 | |
| W5 50% | G0 | 300 / 410 | 2,64 | 115 / 168 | 9,33 | 68 | 1,4 | 111 |
| W5 50% | RGW | 172 / 241 | | | 13,42 | 90 | 2,7 | |
| W5 80% | G0 | 365 / 584 | 2,66 | 142 / 201 | 7,94 | 84 | 1,8 | 317 |
| W5 80% | RGW | 205 / 407 | | | 9,98 | 95 | 3,9 | |
| W30 80% | G0 | 414 / 1.100 | 1,00 | 138 / 270 | 36,68 | 66 | 0,8 | 12 |
| W30 80% | RGW | 231 / 392 | | | 36,55 | 66 | 0,8 | |
| WMIX 80% | G0 | 369 / 1.033 | 3,16 | 144 / 243 | 6,27 | 87 | 2,4 | 326 |
| WMIX 80% | RGW | 244 / 1.099 | | | 7,86 | 95 | 4,9 | |

`ceph osd perf` commit: HDD 126–186 ms (G0) và 133–175 ms (RGW), SSD 0–1 ms. Đo được: ở mọi nhịp RGW vẫn nhanh hơn G0 về p50 (−40% đến −45% ở W2/W5, tức 110–160 ms), và khoảng chênh đúng bằng chặng chờ hàng đợi (114–144 ms); G0 ghi HDD ít hơn 20–40% mỗi object ở W2/W5 và dùng HDD ít bận hơn (67–84% so với 90–97%). Với SSD nhanh, chặng index không còn đáng kể, nên **khoảng cách còn lại là chặng chờ hàng đợi + append HDD, không phải index**. W30 hai hệ ngang về IO HDD (36,6 mỗi object, 1 object/lô); gateway chậm hơn ~180 ms p50.
Công suất tối đa (`cal`, 256 kết nối, 60 s, 2 lần, G0 đo lúc máy còn yên, 07:02–07:33): W2 181 / 198, W5 74,8 / 82,7, W30 18,2 / 19,8, WMIX 103,3 / 105,6 object/s; so với RGW 184 / 181, 92,5 / 92,4, 16,3 / 16,3, 115,6 / 121,9: G0 ngang RGW ở W2, thấp hơn 10–20% ở W5 và WMIX, cao hơn 12–20% ở W30. Ở vòng kín p50 gateway 1,2–13 s (RGW 0,35–9,6 s), `w_await` HDD 31–55 ms.

### 14.3 Ma trận lane (gateway, W2 và W5, nhịp 50% và 80%, 3 phút/ô, 1 lần mỗi ô)

G0 `pack`/spill mặc định/4 lane. G1 `pack`/`pack_spill_bytes: 1`/4. G2 như G1, 8 lane. G3 như G1, 16 lane. G4 `pack`/262144/8. Thứ tự ô xen kẽ. Bảng: p50 / p99 ms; object/append; chờ hàng đợi ms; HDD ghi IO/object; HDD %util. RGW cùng nhịp (14.2): 164/232, 191/295, 172/241, 205/407.

| Ô | G0 | G1 | G2 | G3 | G4 |
| --- | --- | --- | --- | --- | --- |
| W2 50% | 290 / 385; 5,0; 115; 4,4; 69 | 285 / 390; 1,25; 106; 6,5; 93 | 164 / 235; 1,0; 2; 7,2; 94 | **162 / 237**; 1,0; 2; 7,2; 94 | 290 / 807; 1,04; 110; 6,9; 94 |
| W2 80% | 326 / 477; 6,8; 132; 3,3; 76 | 321 / 438; 2,2; 128; 4,3; 93 | 322 / 457; 1,13; 121; 5,0; 95 | **202 / 364**; 1,0; 4; 5,1; 97 | 334 / 1.153; 1,2; 138; 4,7; 95 |
| W5 50% | 327 / 967 (lần 2; lần 1 300 / 3.938, lần cuối mốc 300 / 410); 2,8; 141; 8,8; 70 | 200 / 610; 1,0; 25; 12,3; 92 | 180 / 255; 1,0; 2,5; 13,1; 90 | 192 / 405; 1,0; 2,5; 12,6; 91 | **176 / 243**; 1,0; 2,5; 13,3; 90 |
| W5 80% | 486 / 2.917 (lần 2; lần 1 453 / 2.835; lần mốc 365 / 584); 3,2; 284; 7,1; 86 | 349 / 492; 1,2; 130; 9,5; 94 | 237 / 739; 1,0; 17; 9,3; 95 | **228 / 560**; 1,0; 2,6; 9,5; 95 | 234 / 554 (lần 2: 236 / 847); 1,0; 10; 9,4; 96 |

Mọi ô 0 lỗi, 0 lần 503, SSD `%util` ≤ 5, `ceph osd perf` SSD 0–1 ms, HDD commit 126–194 ms. Số xung đột index (`packgw_blob_index_conflicts_total`): 52–59 (W5 50% G2–G4) đến 1.238 (W2 80%), theo số object/s chứ không theo lane; `r2-summary.txt` có từng ô.
Đo được: (1) với `pack_spill_bytes: 1` và 8–16 lane, **hàng đợi gần như biến mất** (2–4 ms so với 115–140 ms) và p50 W2 50% về ngang RGW (162–164 so với 164), W5 50% 176–192 so với 172; p99 W2 50% 235–237 so với 232. (2) Cái giá là mỗi lô còn 1,0 object, nên **ghi HDD mỗi object trở lại mức RGW** (7,2 / 5,1 / 12,6–13,3 / 9,4–9,5 so với RGW 7,2 / 5,3 / 13,4 / 10,0), mất phần lợi 20–40% của G0. (3) Ở 80% cả G3 lẫn G4 còn chậm hơn RGW 11–13% p50 ở W5 (228–234 so với 205) và p99 +38% (554–560 so với 407); W2 80% chỉ G3 (16 lane) kéo p50 xuống 202 (RGW 191), G2 (8 lane) không (322). (4) G1 (4 lane) và G4 (`spill` 262144) hầu như không khác G0 ở W2, vì với 256 KB mỗi object ngưỡng 256 KB không bao giờ kích hoạt nhường lane; G4 còn tệ về p99 (807–1.153). (5) **G0 ở W5 80% không lặp lại mốc**: hai lần chạy lại cho p99 2,8–2,9 s, chờ hàng đợi 284–292 ms, trong khi lượt mốc cho 584 ms / 142 ms; chưa rõ nguyên nhân (cùng cấu hình, cùng nhịp; suy đoán: trạng thái cụm sau nhiều lượt xóa dữ liệu, chưa kiểm). Ô G0 W5 50% lần 1 có p99 3,9 s ở một phút (4,5 s) do trùng một lượt `go test` của chính dự án này, nên chạy lại (`r2-G0b`, p99 967 ms; còn cao hơn mốc 410 ms).
Hai cấu hình tốt nhất về p50/p99 ở nhịp cố định: **G3 (16 lane, tổng hạng p50 784 ms, p99 1.566 ms qua bốn ô) và G2 (8 lane, 903 / 1.686)**; G4 1.034 / 2.757.

### 14.4 `cal` (vòng kín 256 kết nối, 60 s, 2 lần) — không đủ tin cậy để so cấu hình

object/s (lần 1 / lần 2). G0 và RGW đo lúc máy yên (xem 14.2). G3, G2: lượt đầu (`r2-cal-G3`, `r2-cal-G2`) trùng giờ với tiến trình ngoài từ 07:44; đã đo lại ô nghi nhiễu (`r2-calx-G3`: W5, W30, WMIX; `r2-calx-G2`: W2, W5), nhưng **load ngoài vẫn còn**:

| Tải | RGW | G0 | G3 lượt đầu | G3 đo lại | G2 lượt đầu | G2 đo lại |
| --- | --- | --- | --- | --- | --- | --- |
| W2 | 184 / 181 | 181 / 198 | 182 / 226 | | 268 / 284 | 88 / 143 |
| W5 | 92,5 / 92,4 | 74,8 / 82,7 | 90 / 93 | 116 / 104 | 102 / 104 | 91 / 79 |
| W30 | 16,3 / 16,3 | 18,2 / 19,8 | 19,9 / 25,3 | 16,9 / 12,7 | 26,1 / 25,4 | |
| WMIX | 115,6 / 121,9 | 103,3 / 105,6 | 135 / 141 | 39,6 / 93,7 | 132 / 128 | |

Cùng cấu hình, cùng tải, hai lượt cho chênh tới 3× (G2 W2: 268–284 so với 88–143; G3 WMIX 135–141 so với 40–94), `w_await` HDD 27–92 ms. Không rút ra được xếp hạng `cal` giữa G0/G2/G3; chỉ nói được là **khi máy yên, G0 ≈ RGW (W2), thấp hơn ở W5/WMIX, cao hơn ở W30**. Không có lỗi hay 503 ở ô nào. Cần đo lại `cal` G2/G3 trên máy không có tải khác (suy đoán: 8–16 lane tăng công suất tối đa ở W2/W5 vì hàng đợi ngắn hơn, số lượt đầu gợi ý +25–45% nhưng chưa xác nhận).

### 14.5 Giới hạn, cấu hình để lại

- Nhịp cố định: 1 lần mỗi ô (trừ G0 W5 và G4 W5 80% có 2 lần); sai số giữa hai lần ~5–10% ở p50, hơn ở p99. Ô dùng lại từ agent trước: `r2-base` (mốc, 04:2x), `r2-G0..G4` (trừ các ô chạy lại), `r2-cal-G0`. Ô chạy lại vì nghi nhiễu hoặc thiếu: G0 W5 50/80% (`r2-G0b`), G4 W5 80% (`r2-G4b`), G1 W5 80%, G2 W5 80%, cal G3/G2 (`r2-calx-*`).
- `cal` không tin cậy từ 07:44 vì máy dùng chung (14.4). Nhịp cố định ở lưới lane xong trước đó (06:30–07:01), nên sạch hơn; chưa có tiến trình ngoài nào được ghi lại cho khoảng đó.
- Không đo W30/WMIX cho lưới lane (đúng phạm vi yêu cầu), và 16 lane chưa kiểm ở W30 sạch: lượt cal G3 W30 cho p99 33–45 s và độ trễ index 19–78 ms (chưa rõ do lane hay do load ngoài).
- Gateway để lại ở **G3** (`pack`, `pack_spill_bytes: 1`, `lanes: 16`, `replica_align: 4096`, `dedupe: check`) trong `deploy/dev/packgw.yaml`: tốt nhất ở nhịp cố định, nhưng đánh đổi IO HDD/object về mức RGW; nếu mục tiêu là ít ghi HDD thì G0.
- Số thô: `bench/results/r2-*.jsonl`, `r2-summary.txt`, `r2-raw.tar.gz` (mẫu 5 s); điều khiển `bench/run-r2.sh` (`rgwcal`, `base`, `lanes`, `cells`, `cal`, `calx`), bảng `bench/r2-summary.py`.

## 15. Vòng 3: công suất tối đa sạch, nhịp 80%, GET nguội, hết hạn (2026-12-17)

Số thô: `bench/results/r3-*.jsonl`, `r3-summary.txt` (bảng từng ô, đủ cột), `r3-run.log`, `r3-raw.tar.gz` (mẫu 5 s); điều khiển `bench/run-r3.sh` (qua `bench/run-tls-plan.sh` các bước `cell`, `ingest`, `lc`), tổng hợp `bench/r3-summary.py`, nhiễu `bench/r3-noise.py`. Cấu hình: G3 (`pack`, `pack_spill_bytes: 1`, `lanes: 16`, `replica_align: 4096`, `dedupe: check`), G0 (như G3 nhưng spill mặc định, `lanes: 4`), RGW 3 tiến trình TLS. Gateway để lại ở G3.

### 15.1 Phương pháp, cổng nhiễu, chỗ khác với yêu cầu

- **Cổng nhiễu** (`gate()` trong `bench/run-tls-plan.sh`): trước mỗi ô chờ tới khi sau ô trước ≥ 60 s (tính cả bước xoá dữ liệu) và `loadavg` 1 phút < 6; tối đa 30 phút, hết giờ thì đo và gắn `noisy=1`. Ghi loadavg đầu/cuối, CPU ngoài ước lượng (`ext_cores` = nhân bận của máy trừ CPU các container của cụm) cho từng ô (`r3-*-noise.jsonl`). Đo lại một lần (nhãn `-retry`, ô gốc bị bỏ khỏi thống kê) khi cổng đã yên lúc đầu mà `ext_cores` trung bình > 6 (mức yên là 1,4–3,7, trung vị 1,8).
- Kết quả: **ô đầu tiên chờ 23 phút** (load 18–47 do dự án khác), sau đó máy yên (load 5–6 đầu mọi ô còn lại, không có ô nào `noisy=1`). Ba ô đo lại vì nhiễu giữa ô: `p1-G3-W2` (ext 7,85), `p1-RGW-W30` (7,33), `p4-RGW-W2-80` (6,58); lần đo lại đạt. Lưu ý: bản thân benchmark làm loadavg 1 phút lên 16–36 (IO wait của HDD giả lập tính vào load), nên "load cuối" không dùng làm tiêu chí nhiễu; tiêu chí là `ext_cores`. Cơ chế rút ngắn chờ (5 phút khi hai ô liền trước đều hết giờ) có trong code nhưng không được kích hoạt.
- **Sai khác so với yêu cầu, do đĩa host** (còn 104 GB trống lúc bắt đầu, giới hạn 40 GB): lần chạy đầu `p4-RGW-W2-80` 10 phút ghi ~15 GiB (45 GiB thô) đã đẩy host xuống 39 GB và watchdog dừng (ô bỏ, đã xoá dữ liệu và thu hồi đĩa). Vì mọi ô 80% ghi 40–45 MB/s (~12–27 GB logic trong 5–10 phút, ×3 bản sao), **P4 chạy 5 phút mỗi ô thay vì 10 phút** (cả G3, G0, RGW và ô 80% của G3). **L1/L2 dùng 6 GiB logic mỗi ô thay vì ~20 GiB** (20 GiB × 3 = 60 GB thô cộng PUT 80% không vừa). Không xoá dữ liệu cũ của dự án trong cụm (vd. `pack.data.ec42su64` 31 GiB).
- Nhịp P4 = 80% trung vị công suất tối đa RGW của P2: W2 149,96, W5 77,14, W30 12,66, WMIX 83,56 object/s (`r3-rates.env`). 80% công suất G3: W2 228,89, WMIX 114,18 (G3 cao hơn RGW ở cả hai).
- **G1**: dữ liệu nạp riêng ngay trước (W2 20.000, W5 10.000, W30 2.000 object mỗi hệ, vòng kín 256 kết nối) vì các ô P4 xoá dữ liệu sau khi đo (không đủ đĩa để giữ). Mỗi lần: xoá cache OSD, 32 kết nối, mỗi key đọc đúng một lần; **các lần chạy hết key sau 38–48 s (W2) trước khi đủ 60 s**, W5/W30 xem `r3-g1.jsonl`. Hai lần mỗi ô, cùng tập key (xoá cache OSD giữa hai lần).
- L1/L2 gateway: `tools/expirybench` (ghi thẳng RADOS `pack.data.rep3`, tham số blob = G3: 16 lane, batch 4 MiB, blob 16 MiB, pack, spill 1, align 4096, đồng hồ giả, job hết hạn của gateway), không đi qua HAProxy. RGW: s3bench ghi vào `rgw-lcx-{2s,5s,30s}-r3` (placement replica 3, bucket mới trong `tools/devseed`), lifecycle expiration 1 ngày + `--rgw-lc-debug-interval=10`, `radosgw-admin lc process --bucket` (song song từng bucket, lặp tới khi hết object), `radosgw-admin gc process` mỗi 30 s; tham số prod trong `[client]`: `rgw_lc_max_worker` 6, `rgw_lc_max_wp_worker` 64, `rgw_lc_max_objs` 10240, `rgw_gc_max_concurrent_io` 64, `rgw_gc_max_objs` 1024, `rgw_gc_obj_min_wait` 300, `rgw_gc_processor_period` 1200 (không đổi cấu hình BlueStore/OSD). Object 2–4 MB nằm trọn trong head 4 MiB nên LC xoá thẳng, **không có entry GC**: hàng đợi GC rỗng ngay khi LC xong (+3 s), không phải chờ `min_wait`.
- "Thu hồi" = used của pool theo `ceph df` (và raw HDD theo `stats_by_class`) quay về ≤ mốc + 5% lượng đã ghi, lấy mẫu mỗi 3 s (độ phân giải ~3–6 s do mgr cập nhật thống kê).
- p50/p99 theo pha của L2 lấy từ các khoảng 30 s của s3bench (trung vị p50 và p99; p99 max): khoảng "trong" của gateway chỉ có 1 khoảng (job 1,7–3 s), rất thô.

### 15.2 Công suất tối đa (P2: 256 kết nối, 60 s, 3 lần xen kẽ; P1: 64 kết nối, 1 lần)

Mọi ô 0 lỗi, 0 lần 503, không ô nào `noisy`. object/s: trung vị (min–max); p99 ms: trung vị (min–max).

| Tải | Hệ | object/s | p50 ms | p99 ms | object/append | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | RGW | 187,5 (170,3–195,1) | 354 | 7.280 (6.176–8.105) | | 4,52 | 95 / 44 | 7,0 |
| W2 | G3 | **286,1** (256,4–288,8) | 873 | **1.722** (1.707–3.080) | 2,77 | 2,70 | 94 / 42 | 5,0 |
| W2 | G0 | 247,4 (245,5–253,2) | 1.011 | 1.833 (1.773–1.910) | 10,7 | 2,53 | 83 / 28 | 3,1 |
| W5 | RGW | 96,4 (87,8–98,0) | 539 | 13.454 (12.325–15.399) | | 8,53 | 94 / 43 | 4,3 |
| W5 | G3 | 104,8 (99,0–108,1) | 1.870 | 10.134 (9.474–11.050) | 2,70 | 6,62 | 90 / 37 | 2,8 |
| W5 | G0 | **113,6** (109,9–128,2) | 2.194 | **3.959** (3.342–4.011) | 7,77 | 5,47 | 80 / 24 | 2,2 |
| W30 | RGW | 15,8 (15,4–15,9) | 9.300 | 54.822 (51.350–63.458) | | 36,55 | 75 / 24 | 0,7 |
| W30 | G3 | **27,3** (25,4–27,7) | 5.872 | 35.221 (26.987–36.723) | 1,93 | 28,53 | 84 / 30 | 1,2 |
| W30 | G0 | 26,1 (25,7–26,3) | 9.512 | **12.913** (12.581–13.286) | 1,99 | 28,36 | 80 / 28 | 1,1 |
| WMIX | RGW | 104,4 (102,9–113,7) | 527 | 12.566 (10.347–13.110) | | 7,31 | 94 / 41 | 4,7 |
| WMIX | G3 | **142,7** (136,9–143,4) | 1.325 | 9.564 (8.898–17.751) | 1,57 | 5,72 | 94 / 42 | 4,5 |
| WMIX | G0 | 136,0 (123,2–138,5) | 1.821 | **4.851** (4.197–6.543) | 4,84 | 5,03 | 88 / 32 | 2,8 |

So với RGW (trung vị): object/s G3 +53% / +9% / +73% / +37% (W2 / W5 / W30 / WMIX; W5 trong ngưỡng "ngang" 15%), G0 +32% / +18% / +65% / +30%; p99 vòng kín G3 −76% / −25% / −36% / −24%, G0 −75% / −71% / −76% / −61%. p50 vòng kín của gateway **cao hơn** RGW (873 so với 354 ms ở W2 ...) vì hàng đợi 256 kết nối chờ lô. Chặng (G3 W2, lần 1, 3 gateway cộng): chờ hàng đợi 405 ms, append 452 ms, index get 1,0 ms, index set 4,2 ms (G0: 475 / 513, 1,5, 6,2); G3 WMIX 769 / 1.033 ms. CPU không phải nút thắt (W2: gateway 1,05, HAProxy 0,47 nhân; RGW 2,43 nhân). **HDD theo iostat 80–95% bận ở P2; theo iocost chỉ 24–48%**: hai thước đo lệch nhau (iostat tính thời gian có IO chờ trên thiết bị giả lập có trễ 9 ms, iocost tính ngân sách chi phí IO).

P1 (64 kết nối, 1 lần mỗi ô; object/s, p50, p99 ms):

| Tải | RGW | G3 | G0 |
| --- | --- | --- | --- |
| W2 | 191,6; 322; 675 | 219,0; 256; 545 | 167,5; 385; 516 |
| W5 | 97,3; 479; 2.130 | 111,4; 515; 1.431 | 96,6; 650; 1.118 |
| W30 | 15,2; 1.528; 17.908 | 18,3; 2.258; 18.338 | 26,8; 2.358; 4.102 |
| WMIX | 115,7; 470; 1.684 | 126,5; 453; 1.385 | 118,7; 529; 969 |

### 15.3 Nhịp cố định 80% công suất RGW (P4, 5 phút, 1 lần mỗi ô; 0 lỗi, 0 lần 503, mọi ô theo kịp nhịp)

| Ô | p50 / p99 ms | p99 theo phút (min–max) | object/append | chờ / append ms | index get / set ms | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 RGW | 202 / 310 | 295–334 | | | | 5,07 | 97 / 33 | 6,8 |
| W2 G3 | 202 / 304 | 291–321 | 1,00 | 2,5 / 195,7 | 0,9 / 3,0 | 5,06 | 98 / 33 | 2,7 |
| W2 G0 | 330 / 488 | 462–886 | 6,58 | 133 / 184 | 0,9 / 3,8 | 3,34 | 77 / 24 | 2,2 |
| W5 RGW | 201 / 290 | 285–295 | | | | 9,79 | 95 / 34 | 4,0 |
| W5 G3 | 214 / 325 | 308–385 | 1,00 | 2,5 / 204,8 | 0,9 / 2,9 | 9,52 | 96 / 33 | 2,7 |
| W30 RGW | 215 / 355 | 327–405 | | | | 36,56 | 65 / 20 | 0,8 |
| W30 G3 | 226 / 685 | 421–1.041 | 1,00 | 3,6 / 216,0 | 1,1 / 3,0 | 36,67 | 65 / 20 | 0,7 |
| WMIX RGW | 203 / 505 | 425–656 | | | | 8,52 | 95 / 34 | 4,1 |
| WMIX G3 | 191 / 426 | 389–450 | 1,00 | 2,5 / 191,3 | 0,9 / 2,8 | 8,64 | 95 / 35 | 2,6 |
| WMIX G0 | 323 / 636 | 547–711 | 2,56 | 116 / 204 | 0,9 / 3,2 | 7,07 | 87 / 29 | 2,6 |

G3 so với RGW ở cùng nhịp: p50 ngang (−0% / +6% / +5% / −6%), p99 −2% / +12% / +93% / −16% (W2 / W5 / W30 / WMIX). **Chênh lệch p50 120 ms của vòng trước biến mất ở G3** (hàng đợi 2,5 ms thay vì 115–140 ms của G0); G0 vẫn chậm hơn RGW 60% p50. G3 ghi HDD mỗi object **bằng RGW** (5,06 so với 5,07; 9,52 so với 9,79; 36,67 so với 36,56; 8,64 so với 8,52) vì mỗi lô còn 1 object; ưu thế ghi HDD chỉ có ở G0 (3,34 so với 5,07 ở W2) và ở vòng kín. `ceph osd perf` commit HDD 152–172 ms, SSD 0–1 ms; SSD (RAM) bận ≤ 7%.

Ô 80% công suất G3 (5 phút), cùng nhịp cho G3 và RGW (RGW bị ép vượt sức):

| Ô | nhịp / đạt | p50 / p99 ms | p99 theo phút | HDD ghi IO/object | HDD %bận iostat / iocost | SSD %bận |
| --- | --- | --- | --- | --- | --- | --- |
| W2 G3 | 228,9 / 228,7 (100%) | 286 / 506 | 492–521 | 4,28 | 97 / 37 | 3,4 |
| W2 RGW | 228,9 / 224,6 (98,1%) | 333 / **5.259** | 5.073–5.448 | 4,31 | 95 / 34 | 7,7 |
| WMIX G3 | 114,2 / 114,1 | 281 / 1.064 | 849–1.469 | 7,10 | 96 / 36 | 3,5 |
| WMIX RGW | 114,2 / 114,1 | 305 / 1.357 | 804–2.794 | 7,19 | 95 / 36 | 5,4 |

Ở W2 RGW **gần như không theo kịp** (98,1% nhịp, p99 5,3 s ở mọi phút: đã bão hoà, hàng đợi trong RGW), G3 giữ p99 506 ms (−90%). Ở WMIX cả hai theo kịp, G3 p99 thấp hơn 22%.

### 15.4 GET nguội (G1: 32 kết nối, xoá cache OSD, mỗi key đọc một lần, 2 lần)

| Tải | Hệ | object/s (2 lần) | p50 ms | p99 ms |
| --- | --- | --- | --- | --- |
| W2 | RGW | 414 / 462 | 34 / 37 | 331 / 299 |
| W2 | G3 | 512 / 527 | 36 / 36 | 226 / 237 |
| W5 | RGW | 256 / 269 | 47 / 53 | 684 / 559 |
| W5 | G3 | 311 / 310 | 64 / 59 | 429 / 451 |
| W30 | RGW | 63,4 / 63,3 | 134 / 134 | 2.040 / 1.821 |
| W30 | G3 | 81,6 / 82,2 | 226 / 316 | 1.477 / 1.109 |

p99 G3 thấp hơn RGW 19–39% ở cả ba cỡ, object/s cao hơn 14–30%; p50 của G3 cao hơn ở W5 (+25%) và W30 (+68–136%). 0 lỗi.

### 15.5 Hết hạn (6 GiB logic mỗi ô; xem 15.1 về lý do không phải 20 GiB)

L1, cụm rảnh (thời gian tính từ lúc bắt đầu xoá):

| Ô | số object | job gateway / LC RGW xong (s) | GC rỗng sau (s) | **thu hồi pool `ceph df` / raw HDD (s)** | HDD %bận iostat / iocost |
| --- | --- | --- | --- | --- | --- |
| W2 gateway G3 | 27.590 (423 blob + 200 object index) | 1,8 | | **7,5 / 11,1** | ~0 / 2 |
| W2 RGW | 27.590 | 92,3 | 96 | **56,9 / 56,9** | 46 / 11 |
| WMIX gateway G3 | 13.494 | 1,7 | | **11,1 / 11,1** | ~0 / 2 |
| WMIX RGW | 13.494 | 58,9 | 62 | **21,4 / 21,4** | 24 / 6 |

(Thu hồi pool của RGW xong trước khi `lc process` kết thúc hẳn: các lần quét sau chỉ xác nhận bucket rỗng.) W2: gateway nhanh hơn 7,6 lần (pool) / 5,1 lần (raw) về thu hồi và 51 lần về thời gian job; WMIX: 1,9 lần về thu hồi, 35 lần về thời gian job. Tốc độ LC của RGW ở đây (~480 object/s khi chỉ có LC) **cao hơn nhiều so với mục 4.4 (79 object/s)**: lượng nhỏ hơn (27.590 so với 50.063 object), 256 kết nối ghi, SSD index trên RAM; không so trực tiếp.

L2, PUT 80% (W2 149,96; WMIX 83,56 object/s; cả hai hệ theo kịp 100%) trong lúc xoá: p50 / p99 ms (trung vị các khoảng 30 s, p99 max trong ngoặc), HDD %bận iostat:

| Ô | trước | trong | sau | thời gian xoá (s) | HDD %bận trong lúc xoá (iostat / iocost) |
| --- | --- | --- | --- | --- | --- |
| W2 gateway | 204 / 311 (315), 98% | 202 / 311 (1 khoảng) | 198 / 300 (318) | job 2,9 | 97 / 34 |
| W2 RGW | 192 / 283 (287), 98% | 201 / 308 (320), 98% | 197 / 311 | LC 124,5, GC rỗng +3 | 97 / 33 |
| WMIX gateway | 203 / 454 (457), 95% | 212 / 554 (1 khoảng) | 204 / 453 (459) | job 3,0 | 95 / 36 |
| WMIX RGW | 213 / 649 (755), 95% | 206 / 457 (761), 95% | 202 / 491 (605) | LC 75,4, GC rỗng +4 | 94 / 34 |

Không thấy p99 PUT tăng đáng kể trong lúc xoá ở W2 (gateway 0%, RGW +9%); ở WMIX gateway +22% nhưng chỉ dựa vào **một khoảng 30 s** (nằm trong dao động giữa các khoảng của cùng ô, 449–459), RGW −30% (trước nhiễu hơn). Mẫu quá thô để kết luận ở ngưỡng 20%.

### 15.6 Đối chiếu tiêu chí (cập nhật `docs/TEST-PLAN.md` mục 6.3)

- **C1: không đạt.** object/s cao hơn RGW ở cả bốn tải (G3 +9% đến +73%, W5 chỉ ngang), p99 vòng kín thấp hơn ≥ 50% ở cả bốn tải **chỉ với G0** (−61% đến −76%; G3 −24% đến −76%); nhưng ở nhịp cố định (P4) G3 chỉ ngang RGW (p99 −2% / +12% / +93% / −16%) và G0 chậm hơn 60%; P1 p99 chỉ −18% đến −33% (W30 +2%). Ngoại lệ có lợi: ở nhịp 80% công suất G3 RGW không giữ được W2 (p99 5,3 s).
- **C2: đạt** (G1; p99 thấp hơn RGW 19–39%, p50 ngang hoặc cao hơn ở W5/W30); G2 (90% PUT / 10% GET) chưa đo.
- **C3: đạt một phần.** Thời gian job gateway ngắn hơn LC RGW 35–51 lần; thời gian tới lúc đĩa được trả lại ngắn hơn 5,1–7,6 lần ở W2 (đạt ngưỡng 5 lần) nhưng chỉ 1,9 lần ở WMIX (không đạt); p99 PUT trong lúc xoá tăng ≤ 20% ở 3/4 ô, ô còn lại +22% từ một khoảng; ở 6 GiB, không phải 20 GiB.
- **C4: đạt một phần.** L2: HDD bận 94–97% (iostat) trong lúc xoá, PUT theo kịp nhịp, LC xong trong thời gian ngắn. Nhưng iocost cho thấy HDD chỉ dùng 33–37% khi iostat báo 95–98%, nên "dùng hết hiệu năng" phụ thuộc thước đo (iocost cho rằng còn dư ≥ 63%, đáp ứng phần chừa cho LC). Số lần ghi HDD mỗi object thấp hơn RGW ở P2 (G3 thấp hơn 22–40%: 2,70 so với 4,52; 6,62 so với 8,53; 28,5 so với 36,6; 5,72 so với 7,31) nhưng **bằng RGW** ở P4 với G3.
- **C5: đạt** trong môi trường này: SSD (RAM) bận ≤ 13% ở P2/L1/L2, `ceph osd perf` SSD 0–1 ms, HDD bão hoà (iostat 90–98%), chặng index set 3–4 ms. Chưa đo SSD thật (RAM nhanh hơn SSD prod nhiều).

### 15.7 Giới hạn

- Mỗi ô P1, P4, G1 và L chỉ 1–2 lần; P2 3 lần (sai số trong nhóm tới ±10%, G3 W2 p99 1.707–3.080).
- P4 5 phút thay vì 10; L 6 GiB thay vì 20 GiB; G1 chạy hết key trước 60 s; G2, L3 chưa đo (ngoài danh sách bước đã giao).
- L1/L2 của gateway không qua HAProxy/gateway (ghi thẳng RADOS bằng `expirybench`, job hết hạn của gateway) nên ghi dữ liệu không đo được.
- Ba hệ đo xen kẽ nhưng không đảo thứ tự (RGW, G3, G0 cố định trong mỗi lượt), nên nếu có thiên lệch "hệ chạy trước" thì cùng chiều cho cả ba lần.
- `ext_cores` là ước lượng thô (CPU của luồng nhân dm/loop của HDD giả lập tính vào "ngoài").

## 16. Vòng 4: chế độ `ack: ssd` (WAL trên SSD) trên Ceph thật (2026-12-18)

Số thô: `bench/results/r4-*.jsonl`, `r4-summary.txt` (bảng từng ô, đủ cột), `r4-run.log`, `r4-walkill.log`, `r4-raw.tar.gz` (mẫu 5 s, gồm `*.wal`: pending/tuổi/dung lượng pool WAL); điều khiển `bench/run-r4.sh` (qua `bench/run-tls-plan.sh`), thử độ bền `bench/walkill.sh` + `tools/waltest`, tổng hợp `bench/r4-summary.py`. Mã nguồn WAL là nhánh `opt-round3` (đã merge vào `main`, `docs/DESIGN-rep3.md` mục 11). Cấu hình: **S3** = G3 (`pack`, `pack_spill_bytes: 1`, `lanes: 16`, `replica_align: 4096`) với bucket `obj-{2s,5s,30s}-ssd` (`ack: ssd`, blob 16 MiB); **S0** = G0 (4 lane, spill mặc định) + `ack: ssd`; `wal.max_pending_bytes` 256 MiB mỗi gateway, `flush_bytes` 8 MiB, `flush_interval` 1 s, `lock_ttl` 30 s, `recover_interval` 30 s, `pending_wait` 5 s. Pool `pack.wal`: replica 3 (size 3, min_size 2), 32 PG, rule `rep-ssd` (class ssd, failure domain host, cùng rule với `pack.index`), `application rados`, `pg_autoscale_mode off` (cụm có `noautoscale`); caps của `client.packgw` thêm `allow rwx pool=pack.wal`, giữ nguyên caps cũ. Lệnh nằm trong `dev/cluster/start.sh` (idempotent, chạy cả khi cụm đã có). Gateway để lại ở S3/G3 (chính là `deploy/dev/packgw.yaml` đã commit; bucket `obj-*-ssd` chỉ dùng `ack: ssd` khi có trong cấu hình).

### 16.1 Kiểm tra và độ bền (làm trước khi đo hiệu năng)

- Merge `opt-round3` vào `main` (merge commit; xung đột duy nhất ở `tools/devseed/main.go`, gộp hai danh sách bucket). `gofmt`, `go vet ./...`, `go vet -tags integration ./...`, `go test -count=1 -race ./...` sạch.
- Test tích hợp trên Ceph thật (`go test -tags integration -count=1 ./...`, không có tải khác): **tất cả qua**, gồm `TestSSDPutGetFlush` (0,63 s) và `TestSSDRecoverOrphanWAL` (0,28 s).
- **Không tìm thấy lỗi trong code WAL** qua các thử nghiệm dưới đây; không sửa code gateway. Hai lỗi vận hành của môi trường: (1) HAProxy giữ inode cũ của `deploy/dev/buckets.map` sau khi `git merge` thay file (bind mount một file), nên 2.517 object đầu của lần thử 4a đi vào RGW thay vì gateway (bucket `obj-w2-ssd` của RGW, đã xoá, thử lại); phải `docker compose restart haproxy` khi file đổi inode. (2) Image `packgw` phải build lại để nhận khóa `wal`/`ack` (nếu không gateway thoát với lỗi YAML).
- **4a** (`tools/waltest put -getnow`, 100 object/s, 32 kết nối): 2.503 object PUT 200, mỗi object GET lại ngay sau 200 (2.498 lần đọc qua WAL theo `packgw_wal_reads_total`) và so md5: **0 sai**; sau flush GET lại cả 2.503: **0 mất, 0 sai**. Lần chạy riêng 3.001 object (100/s): PUT p50 14 ms, p99 21 ms; GET ngay p50 6 ms, p99 218 ms; 0 sai; sau 10 s GET lại cả 3.001: đúng hết.
- **4b/4c** (PUT 100 object/s, 64 kết nối, 40 s; giữa chừng giết hoặc dừng một gateway; GET lại mọi key đã nhận 200 ngay khi gateway đó còn tắt, rồi sau khi thu hồi 100 s, rồi sau khi khởi động lại gateway đó):

| Lần | Cách | Gateway | Key nhận 200 | Mất | Sai nội dung | WAL mồ côi của gateway đó sau 100 s | Ghi chú |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | SIGKILL (`docker kill`) | packgw-4 | 3.997 | 0 | 0 | 0 | 3 object `wal.*` lúc bị giết; thu hồi sau ~38 s |
| 2 | SIGKILL | packgw-5 | 3.997 | 0 | 0 | 0 | 2 object WAL; gateway khác ghi 4.997.120 byte chưa flush xuống HDD |
| 3 | SIGKILL | packgw-3 | 3.997 | 0 | 0 | 0 | 2 object WAL |
| 4 | SIGKILL, 300 object/s | packgw-4 | 11.993 | 0 | 0 | 0 | script bị tôi ngắt sau bước PUT (timeout của công cụ); GET lại và kiểm WAL làm tay sau khi khởi động lại |
| 5 | SIGTERM (`docker stop -t 60`) | packgw-4 | 3.997 | 0 | 0 | 0 | 0 object WAL lúc dừng (Close flush hết) |
| 6 | SIGTERM | packgw-5 | 3.998 | 0 | 0 | 0 | |

  Mỗi lần có 1–2 PUT lỗi (đang bay lúc giết; chưa nhận 200 nên không tính). Cả 6 lần: **0 key mất, 0 sai nội dung**, ở cả ba thời điểm (ngay khi tắt, sau thu hồi, sau khởi động lại). Thu hồi thấy trong log (`da khoi phuc WAL`, `job=wal-recover`) khoảng 38 s sau khi giết (≈ `lock_ttl` 30 s + tới chu kỳ quét). Trong khoảng đó GET đọc từ WAL (index đã trỏ đúng offset cuối cùng). Còn lại cuối cùng chỉ có `wal.*` của blob đang mở của gateway còn sống (0 byte chờ flush; WAL chỉ bị xoá khi blob roll hoặc Close).

### 16.2 Phương pháp đo

Giống mục 15 (cổng nhiễu loadavg < 6, ghi `ext_cores`, tối đa 30 phút, đo lại nếu CPU ngoài lớn): **50 ô, 0 ô `noisy`, 0 lần đo lại**. Thêm: `bench/run-tls-plan.sh` lấy mẫu mỗi 5 s `packgw_wal_pending_bytes`, `packgw_wal_oldest_pending_seconds` của từng gateway và byte pool `pack.wal`/SSD raw (`ceph df`); sau mỗi ô S* đếm giây cho tới khi `pending_bytes` của cả ba gateway bằng 0 (`flush_wait`); `purge_all` xoá thêm dữ liệu `obj-*-ssd` và `wal.*`. Nhịp P4/P3 giữ nguyên `r3-rates.env` (`r4-rates.env` thêm nhịp 50%: W2 93,72; WMIX 52,23). RGW chạy lại cùng phiên ở W2/WMIX (P4, P3); RGW ở W5/W30 của P4 lấy số r3 (mục 15.3). Cụm trống ~88 GB lúc bắt đầu, khung tự thu hồi đĩa khi < 70 GB (đã chạy, OSD khởi động lại giữa các ô; mọi ô cách nhau ≥ 60 s và HDD ráo).
Ghi chú đọc số: **P2 là vòng kín 256 kết nối** (p99 ở đây là thời gian xếp hàng khi bão hoà, không phải độ trễ ở tải vừa); P4/P3/ô 80% G3 là nhịp cố định.

### 16.3 Nhịp cố định (5 phút/ô, 1 lần/ô; mọi ô đạt đúng nhịp, **0 lỗi, 0 lần 503**, `noisy=0`)

p50 / p99 ms (p99 theo phút nằm trong ±10% quanh số 5 phút):

| Tải | Nhịp (object/s) | RGW | G3 (r3) | **S3** | p99 S3 so với RGW |
| --- | --- | --- | --- | --- | --- |
| W2, 80% RGW | 149,96 | 209 / 315 (đo lại r4) | 202 / 304 | **11 / 20** | **−94%** |
| W5, 80% RGW | 77,14 | 201 / 290 (r3) | 214 / 325 | **16 / 27** | **−91%** |
| W30, 80% RGW | 12,66 | 215 / 355 (r3) | 226 / 685 | **56 / 74** | **−79%** |
| WMIX, 80% RGW | 83,56 | 212 / 570 (đo lại r4; r3: 203 / 505) | 191 / 426 | **13 / 63** | **−89%** (−88% so với r3) |
| W2, 50% RGW (P3) | 93,72 | 172 / 241 | | **12 / 19** | **−92%** |
| WMIX, 50% RGW (P3) | 52,23 | 172 / 318 | | **14 / 64** | **−80%** |
| W2, 80% G3 cũ | 228,89 | (RGW không giữ nổi nhịp này ở r3: p99 5,3 s) | 286 / 506 | **11 / 20** | |
| WMIX, 80% G3 cũ | 114,18 | | 281 / 1.064 | **13 / 63** | |

Chi phí và trạng thái tương ứng (S3; `r4-summary.txt` có đủ cột):

| Ô | HDD ghi IO/object (RGW) | HDD %bận iostat (RGW) | SSD %bận | SSD ghi MB/s (3 OSD) | WAL ghi trung bình ms | pending đỉnh, tuổi đỉnh | pool `pack.wal` đỉnh (raw) | SSD raw đỉnh | backpressure | flush nốt | CPU gw |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| P4 W2 | 1,83 (5,00) | 31% (97%) | 13,5 | 111,6 | 3,6 | ≤ 50 MiB, ≤ 1,5 s | 150 MiB | 3,4 GiB | 0 | 2 s | 0,86 nhân |
| P4 W5 | 4,53 | 40% | 8,8 | 135,0 | 5,2 | | 135 MiB | 3,5 GiB | 0 | 2 s | 0,70 |
| P4 W30 | 28,1 | 42% | 4,0 | 127,6 | 17,6 | | 126 MiB | 3,6 GiB | 0 | 2 s | 0,48 |
| P4 WMIX | 4,44 (8,40) | 49% (95%) | 9,2 | 121,6 | 5,2 | | 322 MiB | 3,2 GiB | 0 | 2 s | 0,69 |
| 80% G3 cũ, W2 | 1,91 | 53% | 19,0 | 169,9 | 3,5 | | 307 MiB | 3,6 GiB | 0 | 2 s | 1,20 |
| 80% G3 cũ, WMIX | 4,08 | 57% | 12,5 | 163,8 | 5,2 | | 453 MiB | 4,0 GiB | 0 | 2 s | 0,92 |

(Mẫu 5 s nên "pending đỉnh" là cận dưới; trần cứng là 256 MiB mỗi gateway. SSD raw nền ~2,5 GiB là index RGW và `pack.index`, của 15 GiB. Cột HDD %bận của RGW lấy ô P4 cùng tải khi có đo lại.) Các WAL còn lại sau ô: 3–20 object (P4) hoặc tới 140 (P2) `wal.*` (blob đang mở, đã flush hết); `purge_all` xoá.

### 16.4 Công suất tối đa (P2: vòng kín 256 kết nối, 60 s, 3 lần xen kẽ RGW, S3, S0)

object/s trung vị (min–max); p99 ms trung vị. Lỗi/503 cộng cả 3 lần.

| Tải | RGW | G3 (r3) | **S3** | S0 | S3 so với RGW | S3 p99 so với RGW | lỗi / 503 (S3, S0) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | 223,2 (216–225) p99 5.282 | 286,1 | **435,0 (429–436)** p99 5.351 | 463,0 p99 6.996 | +95% | +1% | 0 / 0 |
| W5 | 106,9 (106–108) p99 11.856 | 104,8 | **175,3 (175–179)** p99 7.220 | 178,6 p99 7.594 | +64% | −39% | 0 / 0 |
| W30 | 16,3 (16,2–16,5) p99 56.287 | 27,3 | **30,8 (30–32)** p99 14.535 | 39,4 p99 11.074 | +89% | −74% | 2.314 / 2.314 ; 1.546 / 1.546 |
| WMIX | 119,6 (114–122) p99 10.309 | 142,7 | **176,9 (174–180)** p99 7.140 | 223,8 p99 8.773 | +48% | −31% | 1 / 0 ; 0 / 0 |

Chi phí ở P2 (S3): HDD ghi IO/object 1,89 / 4,72 / 27,2 / 4,51 (RGW 4,33 / 8,24 / 36,6 / 6,98), HDD bận 87–93% (iostat, bão hoà), SSD bận 6–11%, **SSD ghi 220–312 MB/s** (3 OSD, tmpfs), pool `pack.wal` đỉnh 2,4–4,9 GiB raw, SSD raw đỉnh 5,3–8,2 GiB của 15 GiB, `packgw_wal_backpressure_total` 0–2.943 mỗi ô. HDD vẫn là nút thắt (iostat ~90%), nhưng mọi PUT trả lời sau SSD nên p50 S3 ở W2 là 47 ms so với RGW 342 ms; p99 vòng kín là thời gian xếp hàng (256 kết nối / 435 object/s ≈ 0,6 s trung bình, đuôi do áp lực ngược chờ flush HDD, ≤ `pending_wait` 5 s). **Ở W30 vòng kín S3/S0 trả 503 `SlowDown`** (S3 717–833, S0 489–529 mỗi ô, 3 lần chạy) vì HDD không flush kịp 31–39 object/s × 3 MB (≈100 MB/s ghi vào WAL so với HDD ≤ ~35 MB/s hữu dụng) và PUT chờ quá 5 s: đây là hành vi thiết kế (áp lực ngược) nhưng là lỗi theo tiêu chí C1 ở tải bão hoà.

### 16.5 GET

- **G1** (GET nguội W2, 32 kết nối, 60 s, xoá cache OSD, nạp 20.000 object vào `obj-w2-ssd` rồi chờ flush; 2 lần): **678,5 / 651,4 object/s, p50 38 ms, p99 140 / 150 ms, 0 lỗi, 0 GET qua WAL** (G3 r3: 512–527 object/s, p99 226–237; RGW r3: 414–462, p99 299–331). Khác biệt so với G3 chưa giải thích được (cùng bố cục blob; có thể do sai khác giữa hai phiên); chỉ khẳng định **đọc sau flush không chậm hơn G3/RGW**.
- GET ngay sau PUT (đọc từ WAL): p50 6 ms, p99 218 ms (3.001 object, 100 PUT/s; `r4-run.log`); mọi lần so md5 đều đúng.

### 16.6 Đối chiếu tiêu chí

- **C1 (nhịp cố định P4/P3): đạt ở cả bốn tải.** object/s: S3 giữ đúng nhịp (100% nhịp; RGW cũng giữ nhịp 80% của chính nó, nên "cao hơn" nằm ở công suất tối đa, P2: S3 +95% / +64% / +89% / +48% so với RGW); p99 thấp hơn RGW 94% / 91% / 79% / 89% (P4) và 92% / 80% (P3); 0 lỗi, 0 lần 503; không ô nào `noisy`.
- **C1 (vòng kín P2): chỉ đạt một phần.** object/s cao hơn ở cả bốn tải; p99 thấp hơn ≥ 50% chỉ ở W30 (−74%, nhưng kèm 503); W2 +1%, W5 −39%, WMIX −31%; W30 có 503. Nguyên nhân: ở bão hoà HDD vẫn là nút thắt và p99 là thời gian xếp hàng của 256 kết nối, không còn lợi thế ack SSD.
- **C5 (SSD không là nút thắt): đạt** (SSD bận ≤ 19% ở mọi ô, 11% ở P2), nhưng **SSD ở đây là tmpfs**: chi phí thật nằm ở 16.7.
- C2/C3/C4: chưa đo lại ở vòng này (xem 16.8); C4 gợi ý: HDD chỉ bận 31–57% ở nhịp 80% RGW/G3, tức còn 43–69% cho LC (so với RGW 97%).

### 16.7 Chi phí SSD

- Mọi byte của bucket `ack: ssd` ghi 3 bản sao lên SSD một lần: ở nhịp 80% W2 (35,0 MB/s logic: 149,96 × ~233,5 KB) SSD nhận 111,6 MB/s (3,2×), tức ≈ 9,6 TB/ngày vật lý (3,0 TB/ngày logic); WMIX (39,9 MB/s logic) 121,6 MB/s. Phải so với TBW/DWPD của SSD prod (ví dụ 100 MB/s liên tục = 8,6 TB/ngày).
- Dung lượng: object WAL của blob đang mở **giữ nguyên dữ liệu đã flush cho tới khi blob roll** (không xoá sau mỗi flush), nên SSD tốn ≈ số blob đang mở × tới 16 MiB × 3 chứ không chỉ phần chờ flush. Ở nhịp cố định pool `pack.wal` đỉnh 126–453 MiB raw; ở P2 (WMIX, 3 bucket × 16 lane × 3 gateway) tới 4,9 GiB raw (SSD raw 8,2 GiB/15 GiB). Với SSD tmpfs 5 GiB mỗi OSD đây là sát trần ở tải bão hoà; không có ô nào làm pool đầy.
- Băng thông HDD: ghi HDD chỉ còn một lần ghi lớn mỗi đợt flush (1,8–2,0 IO/object ở W2 so với 5,0 của RGW), nên HDD bận 31–57% thay vì 95–97%.

### 16.8 Chưa đo, giới hạn, suy đoán

- **Chưa đo**: P1 (64 kết nối), L1/L2 (hết hạn, C3/C4 của S3), G2, S0 ở nhịp cố định, G1 cho W5/W30 của S3, ô 80% G3 cho S0. Giết gateway lúc đang bị áp lực ngược ở tải bão hoà, SIGSTOP (treo, hết lease), mất OSD/PG suy giảm trong lúc ack: chưa thử.
- S3/S0 và G3 chỉ chạy ở một phiên; P4/P3 một lần mỗi ô (p99 theo phút ổn định ±10%); P2 ba lần.
- SSD là tmpfs (commit ~1–3 ms, WAL ghi 3,5–5 ms từ gateway tính cả khoá và index): SSD NVMe thật có thể chậm hơn và có độ trễ đuôi riêng. HDD là đĩa giả lập.
- **Suy đoán chưa kiểm chứng**: (1) khác biệt G1 giữa S3 và G3; (2) giải thích p99 P2 W2 ≈ RGW bằng áp lực ngược chờ flush; (3) độ bền khi OSD SSD mất thật (tmpfs không mô phỏng được mất điện cả cụm: WAL trên tmpfs mất theo cụm).

## 17. Vòng 5: áp lực ngược mượt cho `ack: ssd`, thử lỗi, đo lại trên cụm dựng lại (2026-12-18)

**Cụm đã được dựng lại ngày 2026-12-18** (agent vòng 5 trước làm đầy đĩa host và làm sập cụm; xoá volume ceph, xoá ảnh đĩa, `disks.sh up`, `docker compose up -d --wait ceph dev`, rồi dựng `rgw1..3`, `packgw` ×3, `haproxy`, `tools/devseed`). Cụm mới trống và các ảnh đĩa HDD là file mới, nên **số r5 không so trực tiếp với r3/r4** nếu ô mốc lệch (xem 17.1: ô mốc lệch < 20%, nên so được ở mức gần đúng). Số thô: `bench/results/r5-*.jsonl`, `r5-summary.txt`, `r5-lc-summary.txt`, `r5-faults.log`; điều khiển `bench/run-r5.sh` (qua `bench/run-tls-plan.sh`, nay có `ensure_disk` và cắt log docker `go-rgw-*` > 200 MB), chẩn đoán `bench/r5-diag.sh` + `bench/r5-hist.py`, thử lỗi `bench/r5-faults.sh`.

### 17.1 Kiểm tra và ô mốc

- `go vet ./...`, `go test -count=1 -race ./...`, `go test -tags integration -count=1 ./...` (cụm mới): sạch. `bench/run-tls-plan.sh check`: TLS 1.3 ở HAProxy và 3 RGW, kết nối chia đều, HAProxy chia đều 3 gateway.
- Ô mốc P4 W2 80% (149,96 object/s, 3 phút, 256 kết nối): S3 p50 11,3 / p99 18,4 ms (vòng 4: 11 / 20); RGW 192,7 / 296,7 ms (vòng 4: 209 / 315). Lệch ≤ 8%, trong ngưỡng 20%: cụm mới tương đương cụm cũ.

### 17.2 Nguyên nhân đuôi và thay đổi (chi tiết `docs/DESIGN-rep3.md` mục 11, "Áp lực ngược")

- **Nguyên nhân đuôi 10-20 s ở P2 là `Stat` blob trên HDD nằm trên đường găng của làn** (mỗi lần roll blob; và ở blob đầu của làn mới). HDD bão hoà nên Stat đợi vài giây tới > 30 s. `prefetchNext` (bản WIP) không giúp vì làn nóng đầy một blob 16 MiB trong ~0,2 s. Đo: có prefetch 470 object/s, p99 1.858 ms, p99,9 15.292 ms, max 19,8 s; sau khi bỏ Stat khỏi đường găng: 486 object/s, p99 1.662, p99,9 2.187, max 2,4 s (`packgw_blob_roll_ms` trung bình 18,6 ms).
- Sửa: chỉ kiểm tra tồn tại ở blob đầu (hoặc bỏ hẳn khi `instance_id` tự sinh: `blob.InstanceUnique`). Bỏ `prefetchNext`. Thêm `wal.flush_max_bytes` (khối ghi HDD tối đa, mặc định 32 MiB) và `wal.flush_parallel` (số lần ghi HDD đồng thời, mặc định 0 = không giới hạn); metric `packgw_blob_roll_ms_*`. `deploy/dev/packgw.yaml`: `pending_wait: 30s` (W30 vòng kín cần ~8 s chờ; mặc định mã vẫn 5 s).
- Thử giảm `max_pending_bytes` (256 -> 128 / 64 / 32 MiB) và khối flush nhỏ (4/8 MiB): **không tốt hơn** (thông lượng giảm 20-45% mà p99 không thấp hơn đáng kể, 64 MiB + khối nhỏ còn sinh 503); giữ 256 MiB. Giả thuyết "khối nhỏ thả ngân sách đều hơn" không đúng. Hàng chờ FIFO toàn cục đã chia gate cho mọi bucket của một gateway.
- Lỗi 500 ở WMIX (`rados: ret=-110`, 2 PUT ở một gateway) và 1 lần 503 ở W30: cùng lúc `SLOW_OPS` ở osd.5 (HDD) 43 s; nghi `Stat` HDD ở blob đầu của làn mới (bỏ bằng `InstanceUnique`). Kiểm chứng gián tiếp: 6 ô W30/WMIX lặp lại sau sửa, 0 lỗi, 0 lần 503. Chưa chứng minh trực tiếp bằng trace thao tác.

### 17.3 P2 (vòng kín 256 kết nối, 60 s, 3 lần xen kẽ; trung vị, trong ngoặc min-max)

| Tải | RGW object/s | RGW p50 / p99 ms | S3 object/s | S3 p50 / p99 ms | p99 S3 so RGW | lỗi / 503 của S3 |
| --- | --- | --- | --- | --- | --- | --- |
| W2 | 201,0 (196,3-205,8) | 312 / 4.589 | 493,9 (489,4-516,5) | 403 / 1.772 (1.701-1.847) | -61% | 0 / 0 |
| W5 | 95,3 (91,2-98,0) | 509 / 10.020 | 196,9 (189,5-198,1) | 1.287 / 3.147 (2.978-3.295) | -69% | 0 / 0 |
| W30 | 16,1 (16,0-16,2) | 6.485 / 52.056 | 31,1 (27,1-31,3) | 8.108 / 12.689 (12.626-16.005) | -76% | 0 / 0 |
| WMIX | 118,6 (115,7-118,7) | 503 / 8.780 | 205,6 (191,7-206,7) | 1.214 / 3.185 (2.880-3.232) | -64% | 0 / 0 |

W30 và WMIX của S3 là ba lần lặp lại (`r5-p2b`) sau sửa `InstanceUnique`; lần P2 đầu (trước sửa, `r5-p2`) W30 33,3 object/s p99 13.325 (11.338-28.041) kèm 1 lỗi + 1 lần 503; WMIX 189,0 object/s p99 3.551 kèm 2 lỗi 500; W2 và W5 không bị ảnh hưởng (không lặp lại). So với vòng 4: object/s W2 435 -> 494 (+14%), W5 175 -> 197 (+12%), W30 30,8 -> 31,1 (+1%), WMIX 177 -> 206 (+16%): không giảm quá 5%. **C1 ở vòng kín: đạt cả bốn tải** (object/s cao hơn RGW +146% / +107% / +93% / +73%, p99 thấp hơn ≥ 61%, 0 lỗi, 0 lần 503). Ở bão hoà p50 của S3 cao hơn RGW (W2 403 so với 312 ms): tất yếu, S3 nhận gấp 2-2,4 lần việc, thời gian chờ trung bình = 256 / thông lượng.

Tài nguyên P2 (trung vị): ghi HDD/object W2 1,9 (RGW 4,5), W5 4,9 (8,7), W30 28-29 (36,6), WMIX 4,5-4,7 (7,1); HDD bận 83-95% (RGW 75-95%); SSD bận 12-15% (W30 8-9%), ghi SSD 240-340 MB/s (3 OSD); pending đỉnh 764-771 MiB (3 gateway × 256 MiB), tuổi pending đỉnh 19-75 s; pool `pack.wal` đỉnh 3,3-5,7 GiB raw; `backpressure` 1,9-26 nghìn lần chờ gate. Bảng từng ô đủ cột ở `bench/results/r5-summary.txt`.

### 17.4 P4 (nhịp cố định 80% công suất RGW của vòng 4, 5 phút, 256 kết nối): S3 và RGW đo lại cả bốn tải

| Tải (nhịp object/s) | RGW p50 / p99 ms | S3 p50 / p99 ms | p99 S3 so RGW | lỗi / 503 | SSD bận / ghi MB/s | pending đỉnh MiB | pool `pack.wal` đỉnh MiB | HDD IO/object (S3 / RGW) | HDD bận % (S3 / RGW) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 (149,96) | 186 / 273 | 11,6 / 19,7 | -93% | 0 / 0 | 13,0 / 111 | 28 | 162 | 1,84 / 5,26 | 31 / 97 |
| W5 (77,14) | 203 / 301 | 16,4 / 28,3 | -91% | 0 / 0 | 8,8 / 136 | 31 | 143 | 4,53 / 9,74 | 39 / 96 |
| W30 (12,66) | 216 / 373 | 58 / 76 | -80% | 0 / 0 | 4,0 / 129 | 33 | 127 | 28,2 / 36,6 | 41 / 65 |
| WMIX (83,56) | 198 / 492 | 13,4 / 64,6 | -87% | 0 / 0 | 9,2 / 119 | 43 | 322 | 4,35 / 8,61 | 47 / 95 |

Mọi ô đúng nhịp (100%), `noisy=0`. Không xấu đi so với vòng 4 (p99 S3 20 / 27 / 74 / 63 ms).

### 17.5 P1 (64 kết nối vòng kín, 60 s, 1 lần)

| Tải | RGW object/s | RGW p50 / p99 ms | S3 object/s | S3 p50 / p99 ms | p99 S3 so RGW |
| --- | --- | --- | --- | --- | --- |
| W2 | 198,5 | 305 / 663 | 470,6 | 36 / 833 | **+26%** |
| W5 | 101,1 | 449 / 1.752 | 172,8 | 279 / 1.459 | -17% |
| W30 | 16,6 | 1.370 / 17.314 | 32,2 | 2.038 / 3.706 | -79% |
| WMIX | 119,0 | 460 / 1.445 | 207,4 | 214 / 1.326 | -8% |

Ở 64 kết nối nhưng không giới hạn nhịp, S3 nhận gấp 2-2,4 lần việc nên vẫn bão hoà HDD (khoảng 12 s đầu pending 3 × 256 MiB hấp thụ, sau đó cổng chờ gate 0-2 s ở W2, p99 gate ≤ 1 s): p99 W2 không thấp hơn RGW. P1 không nằm trong tiêu chí C1 (chỉ P2/P3/P4); nêu ở đây để biết giới hạn: tải vòng kín mà đòi p99 thấp hơn RGW ≥ 50% chỉ đạt khi RGW bị xếp hàng nặng hơn (256 kết nối).

### 17.6 G1 (GET nguội, 32 kết nối, 60 s × 2 lần, sau khi flush xong và xả cache OSD)

| Tải | RGW object/s (2 lần) | RGW p50 / p99 ms | S3 object/s (2 lần) | S3 p50 / p99 ms |
| --- | --- | --- | --- | --- |
| W2 | 393 / 464 | 33-39 / 357, 295 | 527 / 565 | 34-37 / 280, 225 |
| W5 | 250 / 266 | 48-49 / 703, 499 | 313 / 321 | 56-59 / 442, 382 |
| W30 | 63,5 / 66,3 | 198-225 / 2.170, 1.633 | 78,1 / 77,4 | 248-278 / 1.428, 1.548 |

p99 GET của S3 thấp hơn RGW ở cả ba (-20% đến -46%), object/s cao hơn; p50 W5/W30 hơi cao hơn (+17% / +23%). Lần đo G1 W5 đầu bị hỏng (khung đo `ensure_disk` xoá dữ liệu vừa nạp khi host < 90 GB: 10.000 lỗi 404 ở cả hai hệ); đã đo lại với `ENSURE_GB=40` (GET chỉ đọc), các dòng hỏng đã bỏ khỏi `r5-g1.jsonl`. G2 (GET trộn PUT) **chưa đo**: `tools/s3bench` chưa có chế độ trộn PUT + GET đồng thời.

### 17.7 L1/L2: hết hạn (6 GiB logic, `docs/TEST-PLAN.md` mục 4.3)

Bucket `ack: ssd` ghi dữ liệu xuống `pack.data.rep3` (blob giống bucket `ack: hdd`), job hết hạn của gateway xoá blob + index (đồng hồ giả, `tools/expirybench`), so với RGW LC (`lc process` + `gc process` mỗi 30 s).

| Ô | job / LC (s) | thu hồi pool / raw HDD (s) | HDD bận cửa sổ xoá (iostat) |
| --- | --- | --- | --- |
| L1 W2: gateway / RGW | 1,7 / 92,4 | 7,5 / 11,0 so với 57,2 / 57,2 | 7% so với 46% |
| L1 WMIX | 1,7 / 58,6 | 7,5 / 11,1 so với 21,3 / 24,9 | 7% so với 25% |
| L2 W2 (PUT nhịp 80%) | 2,4 / 125,2 | | 32% so với 97% |
| L2 WMIX | 2,5 / 74,9 | | 48% so với 95% |

L2, PUT p99 theo khoảng 30 s: RGW W2 trước/trong/sau 299 / 310 / 310 ms (5 khoảng "trong"), WMIX 472 / 548 / 486 (3 khoảng "trong"); S3 W2 23 / 21 / 20 ms, WMIX 66 / 65 / 63 ms. **S3 chỉ có 1 khoảng 30 s "trong"** vì job xoá của gateway chỉ kéo dài 2,4-2,5 s (không phải ≥ 3 khoảng như yêu cầu): PUT p99 không đổi trong lúc xoá (±3 ms). Không có lỗi/503. Cảnh báo: hết hạn của gateway chỉ gửi lệnh xoá rados (OSD xoá nền sau đó nên HDD bận thêm sau 2,4 s: thu hồi pool 7,5 s, raw 11 s).

### 17.8 Thử lỗi (ack: ssd, vòng kín 256 kết nối ở bão hoà, 70-170 s ghi; `bench/r5-faults.sh`, log `bench/results/r5-faults.log`)

Mọi kịch bản: ghi mọi key nhận 200, đợi PG active+clean và flush xong, GET lại tất cả, rồi tắt êm 3 gateway và đếm `wal.*` mồ côi.

| Kịch bản | Key nhận 200 | Mất | Sai | `wal.*` mồ côi (sau tắt êm) | Ghi chú |
| --- | --- | --- | --- | --- | --- |
| SIGKILL packgw-2 (lần 1; kill đầu tiên 35.795 key cũng 0/0 nhưng chưa có bước đếm mồ côi) | 38.111 | 0 | 0 | 0 | 171 PUT lỗi lúc bị giết, không tính |
| SIGKILL packgw-3 (lần 2) | 36.002 | 0 | 0 | 0 | 177 PUT lỗi |
| SIGSTOP packgw-2 90 s (> `lock_ttl` 30 s) rồi SIGCONT | 73.950 | 0 | 0 | 0 | sau SIGCONT gateway treo trả lỗi `blob: mat khoa WAL` (133 lần), không ack |
| SIGSTOP packgw-3 90 s rồi SIGCONT | 69.137 | 0 | 0 | 0 | 86 PUT lỗi |
| Dừng tiến trình osd.6 (SSD) 30 s lúc ghi, start lại | 38.005 | 0 | 0 | 0 | 0 PUT lỗi, PG active+clean, 9/9 OSD up; PUT p99 2,4 s |
| Dừng tiến trình osd.2 (HDD) 30 s lúc ghi, start lại | 37.816 | 0 | 0 | 0 | 0 PUT lỗi, 9/9 up; PUT p99 1,9 s |

Ghi chú: sau khi đợi flush, `wal.*` còn 32-48 object là WAL của blob đang mở của gateway còn sống (bình thường, xoá khi blob roll/đóng); tiêu chí mồ côi đo sau khi tắt êm cả 3 gateway (`docker compose restart -t 60 packgw`): 0. Không tìm thấy lỗi mất/sai dữ liệu nên không sửa code vì lý do độ bền.

### 17.9 Đối chiếu tiêu chí (cập nhật `docs/TEST-PLAN.md` mục 6.5)

- **C1: đạt** ở P2 (vòng kín 256), P4 (nhịp 80%) cả bốn tải: object/s cao hơn RGW, p99 thấp hơn ≥ 61% (P2) / ≥ 80% (P4), 0 lỗi, 0 lần 503. Không đạt ở P1 W2/W5/WMIX (xem 17.5; P1 ngoài tiêu chí).
- C2 (GET không tệ hơn RGW): G1 đạt (p99 thấp hơn); G2 chưa đo. C3/C4 (hết hạn không làm xấu PUT, thu hồi đĩa): L1/L2 đạt (17.7), khoảng "trong" của S3 ngắn hơn yêu cầu. C5: SSD bận ≤ 15% (tmpfs, chưa đo SSD thật).

### 17.10 Chưa đo, giới hạn, suy đoán chưa kiểm chứng

- **Chưa đo**: G2 (cần mở rộng `tools/s3bench`), P3 (50%), S0, SSD thật (SSD là tmpfs), mất OSD SSD kéo dài tới khi PG suy giảm lâu (chỉ 30 s), mất điện cả cụm (WAL trên tmpfs mất cùng cụm).
- Suy đoán chưa kiểm chứng: nguyên nhân các lỗi `ret=-110` (17.2) là Stat HDD ở blob đầu; p99 P1 W2 cao hơn RGW do cú hấp thụ ban đầu 3 × 256 MiB (đã thấy ở histogram gate nhưng chưa thử `max_pending_bytes` nhỏ riêng cho P1).
- Máy: mức trống thấp nhất của host quan sát được trong phiên 64 GB (ô L2-RGW-W2, lấy mẫu ~3 phút một lần; `step_lc` lúc đó chỉ thu hồi khi < 65 GB, đã sửa thành 90 GB cùng `run1`; trong lúc đo L/P1/G1 có thêm bảo vệ ngoài tự dừng ở 55 GB); đĩa dùng chung với dự án khác. Không đổi cấu hình BlueStore/OSD/mon.

## 18. Vòng 6: đuôi P1, G2, P1/P3/L2 đo lại, bảng nghiệm thu cuối (2026-12-18)

Số thô: `bench/results/r6-*.jsonl` (`r6-p1d` chẩn đoán, `r6-t*`/`r6-u*` thử pacing, `r6-p1`, `r6-p3`, `r6-g2`, `r6-lc`), `r6-summary.txt`, `r6-lc-summary.txt`; điều khiển `bench/run-r6.sh` (qua `bench/run-tls-plan.sh`), thử cấu hình `bench/r6-try.sh`, tổng hợp `bench/r6-summary.py`, `bench/r6-lcsummary.py`. Gateway ở cấu hình vòng 5 (S3 = `ack: ssd`, 16 lane, `max_pending_bytes` 256 MiB, `pending_wait` 30 s); **code đường ghi không đổi so với vòng 5** (pacing đã bỏ), nên P2/P4/thử lỗi lấy số r5 (không đo lại). Mọi ô: `noisy=0`, 0 lỗi, 0 lần 503. Quy tắc đĩa: host trống thấp nhất quan sát được 95 GB (dưới ngưỡng 90 GB khung đo tự purge + thu hồi; không bao giờ dưới 60 GB).

### 18.1 Chẩn đoán P1 W2 (việc 1a)

P1 W2 (64 kết nối vòng kín, 60 s) đo 3 lần xen kẽ RGW/S3: RGW p99 533 / 542 / 547 ms (p50 288-293, 210-217 object/s); S3 p99 856 / 889 / 915 ms (p50 34-36, 437-489 object/s). Số vòng 5 (833 so với 663) là một lần đo; thực tế S3 p99 xấu hơn RGW 60-70% ở W2, dao động giữa các lần chỉ 3-7%.

Mẫu 200 ms (`r6-p1d-S3-W2-r*.gws`): pending của 3 gateway chạm trần 3 x 256 MiB (~766 MiB) từ giây thứ 5 và ở đó đến hết ô (phỏng đoán "hấp thụ 12 s đầu" của vòng 5 **sai**: ~5 s); số PUT đang chờ gate thường là 64 (hết kết nối). Histogram `gate_wait` hai đỉnh: 57% PUT qua ngay (<= 1 ms), 43% chờ 50 ms-2 s (trung bình 104 ms). Mỗi lần ghi HDD của flusher p50 4-5 s (8-16 MiB mỗi lần); khi một lần ghi xong, byte được nhả cho vài chục PUT cùng lúc. Kết luận: đuôi do gate nhả theo đợt khi pending chạm trần ở tải vòng kín mà HDD bão hoà, không phải do một chặng chậm.

### 18.2 Pacing ở ngưỡng mềm: thử 12 ô, bỏ (việc 1b, 1c)

Chi tiết thiết kế và bảng đầy đủ ở `docs/DESIGN-rep3.md` mục 11 ("Pacing ở ngưỡng mềm"). Tóm tắt (S3 W2 P1, không pacing: 437-489 object/s, p99 856-915 ms):

| Cấu hình | object/s | p99 ms |
| --- | --- | --- |
| soft 0,25 / 0,5, trần 2 s | 313-354 | 1.445-1.548 |
| soft 0,75 / 0,9, trần 2 s | 387 / 424 | 933 / 720 |
| soft 0,9, trần 400 ms (3 lần) | 443 / 338 / 343 | 416 / 418 / 416 |
| soft 0,9, trần 200 / 100 ms | 337 / 344 | 653 / 903 |
| soft 0,9, trần 400 ms + khối flush 4 MiB | 310 | 418 |
| cùng cấu hình tốt nhất, **P2 256 kết nối** | 345 / 327 (vòng 5: 494) | 1.908 / 2.079 (vòng 5: 1.772) |

Cấu hình tốt nhất hạ p99 P1 W2 còn ~417 ms (thấp hơn RGW 23%, chưa tới -50%) nhưng giảm object/s 22-30% ở P1 và 30% ở P2. **Không đạt điều kiện giữ (P2 không giảm quá 5% object/s): đã revert toàn bộ mã pacing, không còn code chết.** Nguyên nhân khả dĩ (chưa kiểm chứng trực tiếp): giữ pending quanh ngưỡng mềm làm HDD nhận ít thao tác song song hơn (vòng 5 đã thấy pending cứng nhỏ giảm thông lượng); tốc độ xả đo nhiễu vì flush hoàn thành theo cục 8-32 MiB. Khối flush nhỏ (2-4 MiB) cũng không giúp (310 object/s).

### 18.3 P1 (64 kết nối vòng kín, 60 s, 3 lần xen kẽ; trung vị, trong ngoặc min-max)

| Tải | RGW object/s | RGW p50 / p99 ms | S3 object/s | S3 p50 / p99 ms | p99 S3 so RGW | lỗi / 503 |
| --- | --- | --- | --- | --- | --- | --- |
| W2 | 214,2 (210,0-217,5) | 291 / 526 (504-545) | 454,3 (428,1-465,2) | 36 / 958 (892-990) | **+82%** | 0 / 0 |
| W5 | 104,3 (101,8-108,5) | 449 / 1.784 (1.634-1.901) | 185,1 (173,4-188,5) | 246 / 1.342 (1.329-1.400) | -25% | 0 / 0 |
| W30 | 15,9 (15,4-16,3) | 1.431 / 16.524 (15.031-17.455) | 30,9 (28,7-31,1) | 2.096 / 4.092 (4.011-4.540) | -75% | 0 / 0 |
| WMIX | 120,2 (114,5-123,8) | 471 / 1.432 (1.312-1.522) | 215,8 (210,0-223,8) | 198 / 1.304 (1.162-1.328) | -9% | 0 / 0 |

Tài nguyên (S3, trung vị theo ô): HDD bận 92-95% (RGW 72-94%), SSD bận 8-16%, ghi SSD 260-315 MB/s, pending đỉnh 764-774 MiB (trần 3 x 256), pool `pack.wal` đỉnh 3,3-4,7 GiB raw. P1 **không đạt** mục tiêu p99 thấp hơn RGW >= 50% (chỉ W30); W2 vẫn xấu hơn RGW. object/s S3 gấp 1,8-2,1 lần RGW ở cả bốn tải. Lý do kỹ thuật: S3 nhận gấp ~2 lần việc nên vẫn đẩy HDD tới bão hoà dù chỉ 64 kết nối, và gate nhả theo đợt (18.1).

### 18.4 P3 (nhịp cố định 50% công suất RGW, 5 phút, 256 kết nối)

| Tải (nhịp object/s) | RGW p50 / p99 ms | S3 p50 / p99 ms | p99 S3 so RGW | HDD bận % (S3 / RGW) | SSD bận % / ghi MB/s | pending đỉnh MiB | pool `pack.wal` đỉnh MiB |
| --- | --- | --- | --- | --- | --- | --- | --- |
| W2 (93,72) | 170 / 245 | 12 / 18 | -93% | 25 / 95 | 8,6 / 70 | 23 | 124 |
| W5 (48,21) | 178 / 254 | 17 / 27 | -89% | 26 / 91 | 5,8 / 85 | 27 | 123 |
| W30 (7,92) | 181 / 250 | 59 / 76 | -70% | 27 / 44 | 2,5 / 81 | 25 | 122 |
| WMIX (52,23) | 170 / 309 | 14 / 64 | -79% | 38 / 91 | 6,8 / 78 | 31 | 328 |

Mọi ô đúng nhịp (100%), 0 lỗi, 0 lần 503, `noisy=0`. Nhịp W5/W30 50% = 50% của công suất RGW r3 (`bench/results/r6-rates.env`).

### 18.5 G2 (PUT nhịp P4 + GET 10% tổng request trên key cũ, 5 phút, 256 kết nối, 2 lần)

`tools/s3bench -getfrac 0.1 -getkeys <file>`: `-rate` là nhịp **tổng** = nhịp PUT của P4 / 0,9 (W2 166,62; WMIX 92,84), nên luồng PUT bằng đúng P4 (149,96 / 83,56) và GET là 10% tổng request. GET chọn đều ngẫu nhiên trong các key cũ đã nạp (W2 10.000 object, WMIX 4.000 object, nạp xong chờ flush và xả cache OSD, nên đọc từ HDD). Báo PUT và GET riêng (trường `get` trong JSON).

| Tải, lần | RGW PUT p50 / p99 ms | S3 PUT p50 / p99 ms | RGW GET p50 / p99 ms | S3 GET p50 / p99 ms | GET object/s | lỗi / 503 |
| --- | --- | --- | --- | --- | --- | --- |
| W2 r1 | 205 / 312 | 11,5 / 19,4 | 24,9 / 69,4 | 23,4 / 107,6 | 16,5 / 16,6 | 0 / 0 |
| W2 r2 | 202 / 312 | 11,7 / 19,8 | 24,7 / 66,0 | 23,4 / 96,2 | 16,4 / 16,9 | 0 / 0 |
| WMIX r1 | 208 / 517 | 12,9 / 64,5 | 28,8 / 194,5 | 26,7 / 122,9 | 9,1 / 9,2 | 0 / 0 |
| WMIX r2 | 208 / 545 | 12,9 / 64,3 | 28,3 / 192,2 | 27,3 / 146,3 | 9,4 / 9,3 | 0 / 0 |

PUT p99 S3 thấp hơn RGW 94% (W2) và 88-89% (WMIX). **GET p99 của S3 ở W2 cao hơn RGW 40-55% (96-108 so với 66-69 ms)**, ở WMIX thấp hơn 25-37% (123-146 so với 192-195 ms); p50 GET ngang nhau. Suy đoán chưa kiểm chứng: ở W2 GET đọc blob 16 MiB trên HDD cùng lúc các đợt flush ghi lớn tranh HDD (HDD bận 37% ở S3), còn RGW rải ghi/đọc nhỏ; chưa có đo riêng để chứng minh. SSD bận 12,8% (W2) / 9,5% (WMIX), pending đỉnh 29-43 MiB, pool `pack.wal` đỉnh 1,1-3,9 GiB raw (gồm cả dữ liệu nạp trước ô; WAL của blob đang mở giữ nguyên tới khi roll).

### 18.6 L2 với 3 đợt hết hạn nối tiếp (S3 W2)

`tools/expirybench -waves 3 -wavegap 40s`: 6 GiB (27.590 object) chia 3 bucket, hết hạn lần lượt 3 đợt cách nhau 40 s, đồng thời PUT W2 nhịp 150 object/s (256 kết nối, 330 s). Job chạy thực 2,8 s (tổng 3 đợt, cả quãng 82,8 s tính cả nghỉ), xoá 418 blob + 600 object index, còn lại 0.

| Pha (khoảng 30 s) | số khoảng | PUT p50 ms | p99 ms trung vị (max) | HDD bận | SSD bận | lỗi / 503 |
| --- | --- | --- | --- | --- | --- | --- |
| trước | 2 | 12 | 21 (22) | 34% | 14% | 0 / 0 |
| **trong** | **3** | 12 | 22 (23) | 34% | 13% | 0 / 0 |
| sau | 6 | 12 | 20 (22) | 33% | 13% | 0 / 0 |

p99 PUT trong lúc xoá +5% so với trước (ngưỡng C3 +20%): **đạt**, có đủ 3 khoảng "trong". RGW L2 giữ số r5 (p99 299 / 310 / 310 ms, 5 khoảng "trong"). Lưu ý: xoá của gateway chỉ gửi lệnh xoá rados, OSD xoá nền sau đó.

### 18.7 Bảng nghiệm thu cuối cùng (cấu hình khuyến nghị = S3 vòng 5, `docs/FINAL-SUMMARY.md`)

Nguồn số: r5 = mục 17, r6 = mục này. "Đạt" theo ngưỡng của `docs/TEST-PLAN.md` mục 5. Ô trống = không áp dụng.

| Kịch bản | C1 PUT vượt trội (object/s cao hơn, p99 thấp hơn >= 50%, 0 lỗi/503) | C2 GET không tệ hơn | C3 hết hạn nhanh hơn >= 5 lần, p99 PUT +20% | C4 dùng hết HDD, chừa cho LC | C5 SSD không là nút thắt (< 70%) |
| --- | --- | --- | --- | --- | --- |
| P1 (64 kết nối) | **Không đạt**: object/s gấp 1,8-2,1 lần; p99 +82% (W2), -25% (W5), -75% (W30), -9% (WMIX); 0 lỗi/503 (r6) | | | HDD 92-95%: đã bão hoà | SSD 8-16%: đạt (r6) |
| P2 (256 kết nối) | **Đạt**: +146% / +107% / +93% / +73% object/s, p99 -61% / -69% / -76% / -64%, 0 lỗi/503 (r5) | | | HDD 83-95%, ghi HDD/object 1,9 / 4,9 / 28 / 4,6 so với RGW 4,5 / 8,7 / 36,6 / 7,1: đạt (r5) | SSD 12-15%: đạt (r5) |
| P3 (50%) | **Đạt**: p99 -93% / -89% / -70% / -79%, đúng nhịp, 0 lỗi/503 (r6) | | | HDD bận 25-38% (RGW 44-95%): đạt (r6) | SSD 2,5-8,6%: đạt (r6) |
| P4 (80%) | **Đạt**: p99 -93% / -91% / -80% / -87%, 0 lỗi/503 (r5) | | | HDD bận 31-47% (dư >= 53%): đạt (r5) | SSD 4-13%: đạt (r5) |
| G1 (GET nguội) | | **Đạt** W2/W5/W30: p99 -20% đến -46%, object/s cao hơn (r5) | | | |
| G2 (GET + PUT) | PUT p99 -94% (W2), -88% (WMIX): đạt (r6; r7 với `flush_bytes` 2 MiB: -94% W2, -88% WMIX) | r6: W2 không đạt (GET p99 +40-55%), WMIX đạt (-25-37%). **r7 (mục 19, `wal.flush_bytes` 2 MiB): W2 GET p99 70,4 ms so RGW 72,0 (cùng phiên, ngang): đạt**; WMIX 135 trung bình (không xấu đi, RGW 193) | | r6: HDD bận 37-52%; **r7: 69-71%** (RGW 98%), dư >= 20%: đạt | SSD 9,5-12,8%: đạt (r6) |
| L1 (cụm rảnh) | | | job gateway 1,7 s so với RGW LC 58-92 s; **thu hồi đĩa pool: W2 7,6 lần (đạt), WMIX 2,8 lần (không đạt ngưỡng 5 lần)** (r5) | HDD bận 7% so với 25-46% (r5) | |
| L2 (PUT 80% + xoá) | | | **Đạt**: p99 PUT +5% (3 khoảng "trong", r6; r5 W2/WMIX ±3 ms) | HDD bận 32-48% (RGW 95-97%): đạt (r5, r6) | SSD 13%: đạt (r6) |

Tổng: C1 đạt ở P2/P3/P4 (cả bốn tải, PUT nhịp cố định và vòng kín 256), không đạt ở P1; C2 đạt ở G1, đạt một phần ở G2 theo số vòng 6 (W2 GET p99 kém RGW), **đạt ở G2 sau vòng 7 (mục 19)**; C3 đạt ở W2, chưa đạt ngưỡng 5 lần ở thu hồi pool WMIX (job gateway nhanh hơn 35 lần); C4, C5 đạt trong môi trường mô phỏng.

### 18.8 Chưa đo, giới hạn, suy đoán chưa kiểm chứng

- **Không đo lại** ở vòng 6 (code đường ghi không đổi): P2, P4, thử lỗi (SIGKILL/SIGSTOP/dừng OSD): giữ số r5. L1, G1: số r5.
- Chưa đo: SSD thật (tmpfs), mất điện cả cụm (WAL trên tmpfs mất theo cụm), mất OSD SSD kéo dài, S0, EC.
- G2 chỉ 2 lần mỗi ô, 5 phút (kế hoạch ghi 10 phút); GET chọn đều trong 10.000 / 4.000 key cũ (cache HDD gần như không trúng); L2 S3 chỉ một lần, W2.
- Suy đoán chưa kiểm chứng: (1) nguyên nhân GET p99 W2 của S3 cao hơn (tranh HDD với flush; vòng 7 đã chẩn đoán lại và xử lý, mục 19); (2) nguyên nhân pacing giảm thông lượng (pending thấp -> ít song song HDD); (3) nguyên nhân thu hồi WMIX chậm hơn W2 (xoá nền OSD).
- Sai sót công cụ trong vòng: `s3bench` panic khi tổng hợp GET với nhiều endpoint (RGW, 3 endpoint): làm hỏng 4 ô G2 RGW đầu, đã sửa (có test) và đo lại; một lần sửa `bench/run-tls-plan.sh` khi script đang chạy làm hỏng một ô G2 S3 (chạy lại); các dòng cũ của `g2-S3-W2-r1` còn lẫn trong `r6-g2.jsonl` (file thuộc root), hai dòng cùng nhãn, số đồng nhất.
- Máy: host trống thấp nhất 95 GB; đĩa dùng chung với dự án khác; cụm một host nên HDD, SSD, CPU, mạng đều chung một máy.

## 19. Vòng 7: GET p99 của G2 W2 (2026-12-19)

Số thô: `bench/results/r7-*.jsonl` (mỗi nhãn một tệp: `r7-d*` chẩn đoán, `r7-t*` thử cấu hình, `r7-g2` / `r7-base` kiểm nghiệm cuối, `r7-p2*` P2), `r7-summary.txt` (bảng từng ô, gồm HDD IO/object); điều khiển `bench/run-r7.sh` (bản sao `run-r6.sh`, tiền tố `r7-`, bước `g2` nhận `G2_TAG`), thử cấu hình `bench/r7-try.sh`, P2 `bench/r7-p2.sh` / `bench/r7-p2alt.sh`, kiểm nghiệm cuối `bench/r7-final.sh`, tổng hợp `bench/r7-sum.py`, chẩn đoán `bench/r7-diag.py`, `bench/r7-iostat.py`. Quy tắc đĩa giữ nguyên (khung `ensure_disk`, G2 `ENSURE_GB=60`): host trống thấp nhất quan sát được 93 GB (lúc bắt đầu một ô thử lỗi; không bao giờ dưới 60 GB). Mọi ô: 0 lỗi, 0 lần 503.

Mã mới (chỉ quan sát, không đổi hành vi): metric `packgw_get_stat_ms_*` (tra index trên SSD), `packgw_get_read_ms_*` (đọc blob của GET), `packgw_get_hdd_reads_total`, `packgw_wal_flush_active` (gauge: số lần ghi HDD của flusher đang chạy); mẫu 200 ms của `bench/r5-gwsample.py` lấy thêm các metric này. Thay đổi giữ lại: `wal.flush_bytes` 8 MiB -> **2 MiB** (không đổi mã đường ghi).

### 19.1 Chẩn đoán (G2 W2 nhịp 149,96 PUT + 10% GET, 3 phút, 3 gateway, `GWSAMPLE=1`)

| Chặng | Số đo (ô `d2`, gateway cấu hình vòng 6) |
| --- | --- |
| Client GET | p50 23,4 / p95 60,4 / p99 97,1 ms (ô `d1`: 23,5 / 61,7 / 99,6; RGW cùng phiên `d1r`: 25,2 / 46,3 / 69,8) |
| Tra index (`Stat`, omap trên SSD) | trung bình 0,1 ms, p99 <= 1 ms (tối đa <= 10 ms) |
| Đọc blob (`ReadRange`) | trung bình 24,5 ms, p50 <= 20 ms, p99 <= 100 ms (tối đa <= 250 ms) |
| Số lần đọc HDD mỗi GET | **1,0** (3.048 lần đọc cho 3.048 GET; GET đọc đúng `[offset, offset+length)` của object, không có header riêng); 0 lần đọc từ WAL (key cũ đã flush) |
| HDD (iostat 5 s, 6 HDD, trung bình ô) | S3: đọc 3,3/s, `r_await` 18,7-19,6 ms (5 s lớn nhất 31-48), ghi 47/s kích thước 365 KiB, `w_await` 36 ms, bận 37%. RGW: đọc 3,5/s, `r_await` 17,2 (lớn nhất 25), ghi 126/s kích thước 138 KiB, `w_await` 19 ms, bận 98% |
| OSD `op_r` trung bình | S3 23,6-24,2 ms, RGW 22,8 ms |
| Flush | 888 lần ghi HDD/180 s, trung bình 7,0 MiB, mỗi lần trung bình 234 ms (p99 <= 500 ms) |

Kết luận chẩn đoán: **đuôi GET nằm trọn trong một lần đọc rados trên HDD** (index trên SSD và đường HAProxy/TLS chỉ chiếm ~1 ms; số lần đọc HDD mỗi GET bằng 1, nên việc "gộp đọc header + dữ liệu" không có gì để gộp). p50 giống RGW; từ p90 trở lên S3 chậm hơn (p95 61 so với 46 ms). **Giả thuyết "đọc xếp sau ghi flush lớn" chưa chứng minh được bằng tương quan**: flusher có lần ghi HDD đang chạy 61-65% thời gian (mẫu 200 ms, mỗi gateway), và tỷ lệ GET >= 100 ms là 0,8% khi có ghi so với 0,6% khi không (p99 cùng khoảng <= 100 ms). Cờ cấp gateway quá thô (mỗi lần ghi chỉ chiếm 3 trong 6 OSD HDD), nên can thiệp trực tiếp mới là bằng chứng (19.2): rút ngắn lần ghi HDD thì đuôi GET giảm đúng như giả thuyết, còn song song hoá hay chọn bản sao không giúp.

### 19.2 Các cách đã thử (G2 W2, 3 phút, 1 lần mỗi ô trừ ghi khác; HDD IO/object = ghi, đọc trên mỗi object PUT+GET)

Dao động của cùng một cấu hình (không đổi): GET p99 97,1 / 99,6 (`d1`, `d2`), 100,9 / 103,6 (`t5`, `t4` có thay đổi không tác dụng), tức +-4 ms.

| Ô | Thay đổi | GET p50 / p95 / p99 ms | PUT p50 / p99 ms | PUT object/s | HDD IO/object (ghi / đọc), HDD bận | Kết quả |
| --- | --- | --- | --- | --- | --- | --- |
| d1, d2 | cơ sở (flush 8 MiB) | 23,5 / 61,7 / 99,6; 23,4 / 60,4 / 97,1 | 11,6 / 20,5; 11,5 / 19,3 | 149,9 / 149,7 | 1,7 / 0,11; 37% | |
| d1r | RGW | 25,2 / 46,3 / 69,8 | 207 / 318 | 150,0 | 4,5 / 0,13; 98% | |
| t1 | `rados.balance_reads=false` | 23,5 / 66,0 / 114,3 | 11,6 / 19,3 | 150,3 | 1,7 / 0,11; 38% | bỏ (xấu hơn) |
| t2 | `flush_bytes` 4 MiB, `flush_max_bytes` 4 MiB | 23,6 / 50,3 / 70,2 | 11,5 / 16,9 | 149,9 | 2,2 / 0,11; 57% | giảm đuôi |
| t3 | `flush_bytes` 2 MiB, `flush_max_bytes` 2 MiB | 24,1 / 48,2 / 62,7 | 11,6 / 17,2 | 149,6 | 2,8 / 0,12; 75% | giảm đuôi, nhưng P2 mất 28% (bên dưới) |
| t4 | `flush_parallel` 1 | 23,4 / 62,2 / 103,6 | 11,6 / 19,3 | 149,8 | 1,7 / 0,11; 37% | không tác dụng |
| t5 | `flush_parallel` 2 | 23,3 / 61,2 / 100,9 | 11,4 / 19,2 | 150,1 | 1,7 / 0,11; 37% | không tác dụng |
| t6 | đọc "hedge": gửi lần đọc thứ hai nếu lần đầu chưa xong sau 40 ms (mã thử, đã gỡ) | 23,8 / 59,0 / 88,1 | 11,7 / 20,6 | 150,3 | 1,7 / 0,11 (+10% đọc); 37% | giảm ít, bỏ |
| t7 | như t6, 60 ms | 23,8 / 63,4 / 91,5 | 11,7 / 20,2 | 149,7 | 1,7 / 0,12; 37% | giảm ít, bỏ |
| p2a | P2 W2 (256 kết nối, 60 s) với cấu hình t3, 2 lần | | p50 756, p99 1.566 / 1.516 | **353 / 356** | 2,5-3,0; 92% | **loại** (-28% so với 494) |
| t8 | **`flush_bytes` 2 MiB, `flush_max_bytes` giữ 32 MiB** | 23,9 / 49,6 / **66,6** | 11,7 / 17,6 | 149,8 | 2,7 / 0,11; 70% | **giữ** |

Lý do từng bước: (a) chẩn đoán cho thấy đuôi nằm ở lần đọc HDD và p95 cũng xấu hơn RGW, nên thử thu hẹp thời gian HDD bận ghi (t2, t3) và giới hạn ghi song song (t4, t5); cân bằng đọc tắt (t1) để kiểm tra việc chọn bản sao ngẫu nhiên có làm đuôi dài hơn không (có làm đuôi xấu hơn nếu tắt); (b) t6, t7 đọc "hedge" sang bản sao khác khi lần đọc chậm (kỹ thuật chống đuôi cổ điển): chỉ hạ p99 100 -> 88-92 ms với thêm ~10% lần đọc HDD (296 lần gửi thêm cho 2.941 GET), không đủ nên gỡ mã; (c) t3 cho thấy khối flush nhỏ là đòn bẩy, nhưng đặt luôn `flush_max_bytes` nhỏ làm P2 mất 28% vì ở bão hoà mỗi lần ghi bị chặt nhỏ; (d) t8 tách hai khoá: `flush_bytes` là **ngưỡng kích hoạt** (nhịp cố định, pending nhỏ: mỗi lần ghi ~2-3 MiB), còn `flush_max_bytes` là **trần mỗi lần ghi** (bão hoà, pending đầy: vẫn gộp tới 32 MiB), nên đuôi GET ở nhịp cố định giảm mà P2 không đổi.

### 19.3 Kiểm nghiệm cấu hình giữ (`wal.flush_bytes: 2097152`, `flush_max_bytes` 32 MiB giữ nguyên)

**G2 W2 (5 phút, nhịp 149,96 PUT + 10% GET), RGW đo lại cùng phiên, 2 lần mỗi hệ:**

| Hệ, lần | GET p50 / p95 / p99 ms | PUT p50 / p99 ms | HDD IO/object (ghi / đọc), HDD bận |
| --- | --- | --- | --- |
| S3 r1 | 23,9 / 48,2 / 67,8 | 11,7 / 17,5 | 2,7 / 0,11; 70% |
| S3 r2 | 24,0 / 50,7 / 72,9 | 11,7 / 17,3 | 2,7 / 0,12; 71% |
| RGW r1 | 24,5 / 48,3 / 76,3 | 202 / 329 | 4,6 / 0,14; 98% |
| RGW r2 | 23,9 / 45,3 / 67,6 | 193 / 300 | 4,7 / 0,14; 98% |

GET p99 trung bình hai lần: S3 **70,4 ms**, RGW **72,0 ms** (chênh -2%, trong ngưỡng "ngang nhau" 15% của plan); từng cặp một: r1 S3 thấp hơn 11%, r2 S3 cao hơn 8%. Trước đó S3 96-108 ms (vòng 6) và 97-100 ms ở ô cơ sở vòng này. Không còn "kém RGW 40-55%", nhưng cũng chưa thể nói thấp hơn RGW. PUT p99 17,3-17,5 ms (vòng 6: 19,4-19,8), p50 không đổi.

**P4 W2 (nhịp 80%, 5 phút):** S3 PUT p50 11,8 / p99 **18,1** ms (vòng 5: 19,7), RGW 199 / 307; HDD ghi **3,1** IO/object, bận **69%** (cơ sở vòng 5-6: ~1,7-1,9 IO/object, 31-47%); RGW 5,1 IO/object, 98%. **Cái giá**: ghi HDD mỗi object +60-80% và HDD bận gần gấp đôi ở nhịp cố định (vẫn dư ~31% cho LC, ngưỡng C4 >= 20%, và ít hơn RGW 5,1 IO/object).

**G2 WMIX (5 phút, 2 lần):** PUT p50 12,9-13,0 / p99 64,9-65,0 ms (vòng 6: 12,9 / 64,3-64,5, không đổi); GET p50 27,9 / p95 84,2 và 75,6 / **p99 149,3 và 120,9** ms (vòng 6: 122,9 và 146,3; RGW 192-195): trung bình 135 so 134, **không xấu đi**. HDD ghi 5,0-5,1 IO/object, bận 70% (vòng 6: 3,9-4,0, 50-52%).

**P2 W2 (256 kết nối, 60 s).** Số vòng 5 (494 obj/s, p99 1.772 ms) không còn tái hiện được trên cụm ở phiên này: cấu hình cơ sở (flush 8 MiB) đo xen kẽ cùng phiên chỉ được 439 / 461 / 465 / 463 / 418 obj/s (trung bình 449). Ứng viên (flush 2 MiB): 493 / 467 (`p2b`), 466 / 410 (`p2c`), 464 / 422 / 416 (`p2ec`) obj/s. So xen kẽ cùng thời điểm (3 + 3 lần, `p2eb` so `p2ec`): cơ sở 465 / 463 / 418 (p99 1.941 / 1.744 / 1.750), ứng viên 464 / 422 / 416 (p99 1.863 / 1.856 / 2.061): **-3,3% object/s, p99 +6%** so với cơ sở cùng phiên, trong sai số giữa các lần (+-10%). So trực tiếp với số vòng 5 thì cả hai đều thấp hơn 9% (phiên khác, tải máy khác); tiêu chí "không giảm quá 5% so với vòng 5" không thể kiểm chứng sạch, tiêu chí so cùng phiên đạt. HDD ghi 2,0-2,1 IO/object, bận 90-95% (không đổi so với cơ sở).

**Thử lỗi** (`bench/r5-faults.sh`, 256 kết nối không giới hạn nhịp, cấu hình mới): SIGKILL x1: 33.134 key nhận 200, **0 mất, 0 sai**, 0 WAL mồ côi sau tắt êm; SIGSTOP 90 s x1: 69.962 key, **0 mất, 0 sai**, 0 WAL mồ côi. Kiểm: `go vet ./...`, `go vet -tags integration ./...`, `go test -count=1 -race ./...` đạt, test tích hợp (`-tags integration`) đạt.

### 19.4 Kết luận, giới hạn, chưa đo

- **Giữ `wal.flush_bytes: 2097152`**. G2 W2 GET p99 từ 96-108 xuống 67,8 / 72,9 ms (RGW cùng phiên 76,3 / 67,6): **ngang RGW** (C2 đạt theo ngưỡng 15%, chưa thể nói thấp hơn). Đổi lại HDD ghi nhiều IO hơn mỗi object (3,1 so với ~1,8 ở P4 W2; 5,0 so với 4,0 ở WMIX) và HDD bận 69-71% ở nhịp 80% (trước 31-52%); vẫn ít hơn RGW (98%) và dư >= 20% cho LC. PUT p99 không xấu đi (thấp hơn ~10%).
- Đã bỏ: tắt `balance_reads` (xấu hơn), `flush_parallel` 1-2 (không tác dụng), đọc hedge (hạ ít, mã đã gỡ), `flush_max_bytes` nhỏ (P2 -28%). "Đọc header + dữ liệu một lần" không áp dụng (GET đã một lần đọc).
- **Chưa đo lại với cấu hình mới**: L1/L2 (hết hạn, HDD bận nền cao hơn có thể làm p99 PUT trong lúc xoá thay đổi), G1, P1, P3, P4 các tải W5/W30/WMIX, WMIX GET p99 ở nhiều lần hơn (2 lần, dao động 121-149). Mỗi ô thử chỉ 3 phút 1 lần (dao động +-4 ms ở cùng cấu hình), kiểm nghiệm cuối 2 lần x 5 phút.
- Suy đoán chưa kiểm chứng: (1) cơ chế chính xác vì sao lần ghi HDD ngắn hơn rút ngắn đuôi đọc (hàng đợi đọc phía sau lần ghi trên cùng OSD là giải thích khả dĩ nhất; tương quan cấp gateway không thấy); (2) vì sao hedge chỉ giúp ít (bản sao thứ hai cũng có thể đang bận ghi, hoặc lần đọc chậm do HDD giả lập chứ không do hàng đợi); (3) trên HDD thật 7200 vòng, chi phí IO thêm của khối flush nhỏ có thể khác (HDD giả lập có iocost/trễ 9 ms).
- Sự cố công cụ trong vòng: một lần bước đổi cấu hình của ô mới chồng lên ô `t7` còn đang dọn (số đo `t7` đã xong trước đó, không ảnh hưởng), và một lần ô `t8` khởi động khi lần P2 trước chưa khôi phục `deploy/dev/packgw.yaml`; ô `t8` bị dừng, dữ liệu dọn, đo lại sạch (số trong bảng là số đo lại). Các OSD HDD khởi động lại một lần do bước thu hồi đĩa của khung đo (bình thường). Các ô P2 vòng 7 lệch nhau tới 10% giữa các lần nên ngưỡng 5% của việc 3 chỉ kiểm được bằng so xen kẽ.

## 20. Vòng 8: kiểm hồi quy với cấu hình vòng 7, bảng nghiệm thu cuối cùng một cấu hình (2026-12-19)

Mục đích: vòng 7 đổi `wal.flush_bytes` 8 -> 2 MiB (`flush_max_bytes` 32 MiB giữ). Vòng 8 **không đổi mã hay cấu hình**, chỉ đo lại các ô còn dùng số của cấu hình cũ (r5/r6) để bảng nghiệm thu cuối chỉ có một cấu hình. Gateway chạy `deploy/dev/packgw.yaml` của commit `9b63670` (`ack: ssd`, 16 lane, `flush_bytes` 2 MiB); các ô thử `flush_bytes` 4/8 MiB đổi tạm bằng `bench/r5-setcfg.py` và khôi phục YAML bằng `git checkout` ngay sau mỗi ô.

Số thô: `bench/results/r8-*.jsonl` (`r8-p2` P2 lượt đầu, `r8-p2c` xác nhận 2 MiB, `r8-p2m4` 4 MiB, `r8-p2m8` 8 MiB, `r8-p4`, `r8-p3`, `r8-p1`, `r8-g1`, `r8-g1c` G1 W30 đo lại có RGW cùng phiên, `r8-lc`), `r8-summary.txt` (bảng từng ô: p50/p99/lỗi/503, HDD IO/object, HDD %bận iostat/iocost, SSD %bận, pending đỉnh, đỉnh `pack.wal`, noisy), `r8-lc-summary.txt`. Điều khiển: `bench/run-r8.sh` (bản sao `run-r7.sh`, tiền tố `r8-`, thêm bước `g1s` và `lcs` chỉ cho S3, `P4_CFGS`, `P3_CFGS`, `P2_LOADS`, `P2_TAG`, `G1_TAG`), `bench/r8-all.sh` (chuỗi lượt chính), `bench/r8-regress.sh` (P2 xác nhận + 4/8 MiB), tổng hợp `bench/r8-summary.py`, `bench/r8-lcsummary.py`. Mọi ô: **0 lỗi, 0 lần 503, `noisy=0`, không ô nào phải đo lại vì nhiễu**. Quy tắc đĩa: mọi lượt ghi qua khung `ensure_disk` (host < 90 GB thì purge + thu hồi trước), purge sau mỗi lượt, ô G1 dùng `ENSURE_GB=60`; host trống thấp nhất quan sát được trong log khung đo: **65 GB** (lúc khung báo "thu hồi đĩa" sau ô L2), watchdog (ngưỡng dừng 60 GB) không kích hoạt lần nào.

Sự cố công cụ trong vòng (không ảnh hưởng số đã ghi): (1) lần chạy đầu của `r8-regress.sh` có lỗi khôi phục cấu hình giữa các vòng lặp (kv "không đổi" nên không khởi động lại gateway); đã dừng sau khi phát hiện, các tiến trình lấy mẫu mồ côi bị dừng tay, ô dở chưa ghi dữ liệu, sửa script (git checkout + restart đầu mỗi vòng) rồi chạy lại từ đầu; (2) lần đầu đo G1 W30 lại (`g1c`) quên `ENSURE_GB=60` nên khung xoá dữ liệu nạp trước, 2.000 lỗi 404 mỗi ô: bỏ, xoá dòng, đo lại sạch.

### 20.1 P4 (80% công suất RGW, 5 phút, 256 kết nối): S trên W5, W30, WMIX (W2 lấy r7)

| Tải | S p50 / p99 ms (nay) | S p99 cấu hình cũ (r5) | RGW p50 / p99 ms (r5) | p99 S so RGW | HDD ghi IO/object: nay / cũ / RGW | HDD bận (iostat): nay / cũ / RGW | SSD bận | pending đỉnh MiB / `pack.wal` đỉnh MiB |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 (r7) | 11,8 / 18,1 | 20 | 199 / 307 (r7) | -94% | 3,1 / 1,84 / 5,1 | 69% / 31% / 98% | 13% | (r7) |
| W5 | 17 / 24 | 28 | 203 / 301 | -92% | 6,40 / 4,53 / 9,74 | 71% / 39% / 96% | 9,0% | 21,6 / 172 |
| W30 | 58 / 73 | 76 | 216 / 373 | -80% | 35,65 / 28,20 / 36,56 | 62% / 41% / 65% | 4,0% | 27,2 / 126 |
| WMIX | 13 / 64 | 65 | 198 / 492 | -87% | 5,56 / 4,35 / 8,61 | 70% / 47% / 95% | 9,3% | 23,2 / 306 |

Đúng nhịp 100%, 0 lỗi, 0 lần 503. **PUT p99 không xấu đi** (24 / 73 / 64 so 28 / 76 / 65 ms, thấp hơn hoặc bằng cũ). Cái giá đã dự đoán ở vòng 7 xuất hiện ở cả bốn tải: ghi HDD mỗi object +26-41% (W5 +41%, W30 +26%, WMIX +28%) và HDD bận gần gấp đôi (62-71% so 39-47%). **W30: 35,65 IO/object gần bằng RGW 36,56** (khối flush 2 MiB gần bằng kích thước một object 3-4 MB, mất lợi thế gom) và HDD bận 62% ngang RGW 65%: lợi thế HDD của gateway ở W30 nhịp 80% gần như biến mất, vẫn thấp hơn RGW về p99 (-80%).

### 20.2 P3 (50% công suất RGW, 3 phút): S trên W2 và WMIX (RGW và W5/W30 giữ số r6, cấu hình cũ)

| Tải (nhịp object/s) | S p50 / p99 ms (nay) | S p99 cũ (r6) | RGW p50 / p99 (r6) | p99 S so RGW | HDD IO/object: nay / cũ / RGW | HDD bận: nay / cũ / RGW | SSD bận | pending đỉnh MiB / `pack.wal` đỉnh MiB |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 (93,72) | 12 / 18 | 18 | 170 / 245 | -93% | 3,26 / 2,05 / 6,93 | 48% / 25% / 95% | 9,0% | 9,1 / 118 |
| WMIX (52,23) | 14 / 66 | 64 | 170 / 309 | -79% | 5,97 / 5,10 / 11,40 | 48% / 38% / 91% | 6,4% | 23,4 / 293 |

Đúng nhịp, 0 lỗi/503. p99 không đổi (18 / 18, 66 / 64: +3% ở WMIX). Ghi HDD W2 +59%, HDD bận gần gấp đôi (48% so 25%). **W5 và W30 ở P3 chưa đo lại** (cấu hình cũ, r6: p99 27 và 76 ms).

### 20.3 P2 (256 kết nối, 60 s, xen kẽ RGW và S, cùng phiên): **lệch so với r5, đã xác nhận, không do `flush_bytes`**

Lượt chính `r8-p2`: 3 lần xen kẽ x bốn tải. Ô bị gắn cờ (object/s của S giảm > 10% so với RGW-chuẩn-hoá của r5): đo lại 1 lần xác nhận (`r8-p2c`, 2 lần xen kẽ, W2/W5/W30), rồi đo đúng các ô đó với `flush_bytes` 4 MiB (`r8-p2m4`) và 8 MiB (`r8-p2m8`, cơ sở cũ), xen kẽ cùng phiên, WMIX đo thêm cả ba (2 lần mỗi cấu hình sau khi thấy WMIX cũng bị cờ). Bảng dưới gộp `r8-p2` + `r8-p2c` (5 lần, trung vị, min-max) cho 2 MiB.

| Tải | RGW object/s (r8, 5 lần) | RGW r5 | S 2 MiB object/s (r8, 5 lần) | S r5 (cấu hình cũ) | S 4 MiB (2 lần) | S 8 MiB (2 lần) | S/RGW: nay / r5 | p99 ms RGW / S (r8) | HDD ghi IO/object RGW / S (S r5) | HDD bận |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | 218,6 (215,1-227,7) | 201,0 | 480,8 (473,4-510,8) | 493,9 | 417,5 (403,5-431,6) | chưa đo | 2,20 / 2,46 (**-11%**) | 6.276 / 1.943 | 4,32 / 1,91 (1,92) | 94% |
| W5 | 110,8 (106,0-113,3) | 95,3 | 182,8 (176,3-187,0) | 196,9 | 174,4 (170,9-177,9) | 189,3 (186,2-192,4) | 1,65 / 2,07 (**-20%**) | 13.210 / 3.190 | 8,14 / 4,95 (4,86) | 93% |
| W30 | 16,4 (16,0-16,5) | 16,1 | 28,0 (26,3-28,8) | 31,1 | 29,0 (27,2-30,7) | chưa đo | 1,71 / 1,93 (**-12%**) | 63.621 / 14.911 | 36,58 / 30,81 (29,41) | 79% / 92% |
| WMIX | 122,3 (111,8-123,7) | 118,6 | 185,6 (177,9-190,8) | 205,6 | 181,5 (163,7-199,4) | 182,8 (181,8-183,8) | 1,52 / 1,73 (**-13%**) | 11.898 / 3.471 | 6,95 / 4,75 (4,52) | 93% |

Đọc: (1) 0 lỗi, 0 lần 503 ở mọi ô; HDD ghi IO/object và HDD bận **không đổi so với r5** (P2 dùng `flush_max_bytes` 32 MiB nên `flush_bytes` không ảnh hưởng), nên không có thêm chi phí HDD ở bão hoà. (2) S so với số r5 của chính nó: W2 -3%, W5 -7%, W30 -10%, WMIX -10%; RGW cùng phiên so với r5: W2 +9%, W5 +16%, W30 +2%, WMIX +3%. Tỉ lệ S/RGW thấp hơn r5 11-20%, vượt ngưỡng 10% của nhiệm vụ. (3) **`flush_bytes` 4 MiB không giúp** (W2 -13%, W5 -5%, W30 +4%, WMIX -2% so với 2 MiB; dao động lớn: WMIX 163,7 và 199,4), **8 MiB (cơ sở cũ) cho số ngang 2 MiB** (W5 +4%, WMIX -1,5%). Vì vậy phần giảm so r5 **không quy được cho `flush_bytes`**; ứng viên là sai khác theo phiên (RGW nhanh hơn r5 ở W5 +16% trong phiên này; vòng 7 đã thấy cơ sở cũ đo ở W2 thấp hơn r5 ~9%), nhưng đây là suy đoán chưa kiểm chứng: không có ô cơ sở cũ cho W2/W30 trong vòng này (8 MiB chỉ W5 và WMIX). (4) C1 vẫn đạt: object/s S cao hơn RGW +120% / +65% / +71% / +52% (r5: +146% / +107% / +93% / +73%), p99 -69% / -76% / -77% / -71%. Số vòng 5 cho thấy chênh lệch này đã có biên độ phiên ~10% (r5 W30 27,1-34,4).

### 20.4 P1 (64 kết nối, 60 s, 2 lần xen kẽ): W2, WMIX (W5/W30 giữ r6)

| Tải | RGW object/s | RGW p50 / p99 ms | S object/s (nay) | S p50 / p99 ms (nay) | p99 S so RGW | S r6 (cấu hình cũ): object/s, p99 | HDD IO/object S / RGW | HDD bận S / RGW |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | 215,8 (211,8-219,8) | 290 / 548 (500-597) | 459,3 (448,8-469,8) | 36 / 894 (869-919) | **+63%** | 454,3, 958 | 2,0 / 4,4 | 95% / 94% |
| WMIX | 120,9 (118,7-123,2) | 467 / 1.576 (1.543-1.609) | 212,4 (212,1-212,8) | 204 / 1.357 (1.312-1.402) | -14% | 215,8, 1.304 | 4,4 / 7,0 | 95% / 94% |

0 lỗi/503. object/s gấp 2,1 lần (W2) và 1,8 lần (WMIX) RGW, không đổi so r6. p99 W2 S 894 ms so RGW 548: **không đạt** C1 như r6 (r6: S 958, RGW 526, +82%; nay +63%). P1 ở bão hoà nên `flush_bytes` không đổi hành vi (pending chạm trần 770 MiB).

### 20.5 G1 (GET nguội, 32 kết nối, 60 s, 2 lần, sau flush và xả cache OSD): S trên W2, W5, W30 (RGW lấy r5)

| Tải | RGW object/s, p50 / p99 ms (r5) | S object/s, p50 / p99 ms (nay) | S r5 (cũ) | p99 S so RGW | HDD bận S / RGW |
| --- | --- | --- | --- | --- | --- |
| W2 | 428,3; 36 / 326 | 602,5; 37 / 180 (177-182) | 546,0; 36 / 253 | **-45%** | 85% / 70% |
| W5 | 258,0; 49 / 601 | 317,7; 47 / 391 (377-404) | 316,9; 57 / 412 | -35% | 76% / 65% |
| W30 | 64,9; 212 / 1.902 | 66,4; 157 / 1.819 (1.800-1.837) | 77,8; 262 / 1.488 | -4% | 56% / 55% |

0 lỗi. Đường GET không đổi mã và không có ghi nên `flush_bytes` không liên quan; W30 của S thấp hơn r5 của chính nó (-15% object/s, p99 +22%) và chỉ còn -4% so với RGW r5. Đo lại **cùng phiên có RGW** (`r8-g1c`, 2 lần xen kẽ): RGW 65,7 / 66,0 object/s, p99 2.307 / 1.777 ms; S 72,2 / 72,7 object/s, p99 2.084 / 1.287 ms: S **+10% object/s, p99 -17%** so RGW cùng phiên (C2 đạt), nên số S W30 thấp hơn r5 là dao động theo phiên, không phải thoái lui.

### 20.6 L1 và L2 (hết hạn, 6 GiB): S trên W2 và WMIX (RGW lấy r5)

| Ô | Job gateway (s) | RGW LC (s) | Thu hồi đĩa pool (s): S / RGW | Tỉ lệ thu hồi | HDD bận cửa sổ xoá (iostat / iocost) S / RGW |
| --- | --- | --- | --- | --- | --- |
| L1 W2 | 1,6 | 92,4 | 7,4 / 57,2 | **7,7 lần (đạt)** | 13 / 3 so 46 / 11 |
| L1 WMIX | 1,7 | 58,6 | 7,4 / 21,3 | **2,9 lần (không đạt 5 lần)** | 14 / 2 so 25 / 6 |

L2 (PUT nhịp 80% + hết hạn; số khoảng 30 s: trung vị p99 PUT trước / trong / sau, ms; HDD bận 69-72%):

| Ô | số khoảng "trong" | PUT p50 ms | p99 trước | p99 **trong** | p99 sau | trong so trước | HDD bận | SSD bận |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| L2 W2 (1 đợt) | 1 | 12 | 19 | 18 | 17 | -5% | 70% | 13% |
| **L2 W2, 3 đợt nối tiếp** | **3** | 11-12 | 18 | **17** | 17 | **-6%** | 70-72% | 13% |
| L2 WMIX | 1 | 14-15 | 65 | 66 | 64 | +2% | 69-70% | 10% |
| RGW r5: W2 / WMIX | 5 / 3 | 200 / 204 | 299 / 472 | 310 / 548 | 310 / 486 | +4% / +16% | 97% / 95% | |

Job gateway chạy 2,2 s (W2), 3,4 s (WMIX), 82,5 s tổng cả 3 đợt gồm nghỉ 40 s. **p99 PUT trong lúc xoá không tăng** (HDD nền nay bận 70%, cao hơn 32-48% cũ, nhưng không ảnh hưởng PUT, mọi ô 0 lỗi/503): C3 đạt về p99 PUT. Lưu ý như các vòng trước: gateway chỉ gửi lệnh xoá rados, OSD xoá nền.

### 20.7 Thử lỗi

Không đo lại trong vòng này (mã đường ghi không đổi). Số hiện hành: vòng 7 với cấu hình mới (SIGKILL x1: 33.134 key, SIGSTOP 90 s x1: 69.962 key, 0 mất, 0 sai, 0 WAL mồ côi) và vòng 5 với cấu hình cũ (SIGKILL x6, SIGTERM x2, SIGSTOP x2, dừng OSD SSD/HDD: 0 mất, 0 sai).

### 20.8 Ô lệch xấu so với cấu hình cũ và số `flush_bytes` 4 MiB

Ngưỡng của nhiệm vụ: p99 PUT nhịp cố định tăng > 20%, object/s P2 giảm > 10% so với RGW-chuẩn-hoá, lỗi/503, p99 PUT lúc xoá tăng > 20%.

| Ngưỡng | Kết quả | Gắn cờ |
| --- | --- | --- |
| p99 PUT nhịp cố định (P4, P3) | -14% ... +3% so cấu hình cũ | không |
| lỗi / 503 | 0 ở mọi ô | không |
| p99 PUT lúc xoá (L2) | -6% (W2 3 đợt), -5% (W2), +2% (WMIX) | không |
| object/s P2 so RGW-chuẩn-hoá | S/RGW giảm 11% (W2), 20% (W5), 12% (W30), 13% (WMIX) | **có**, xác nhận bằng đo lại |

Ô P2 bị gắn cờ: đã đo lại (`r8-p2c`) và đo 4 MiB và 8 MiB (bảng 20.3): **4 MiB không tốt hơn 2 MiB** (-13% / -5% / +4% / -2%), 8 MiB ngang 2 MiB. Quyết định giữ nguyên cấu hình khuyến nghị 2 MiB (không tự đổi); ghi số để người quyết định. Cái giá có thật của 2 MiB nằm ở HDD nhịp cố định (mục 20.1, 20.2), không ở P2.

Bảng chọn `flush_bytes` theo số đo (G2 W2 vòng 7 + HDD nhịp cố định):

| `flush_bytes` | G2 W2 GET p99 (ms) | HDD bận P4 W2 | ghi HDD IO/object P4 W2 | P2 (vòng 8) |
| --- | --- | --- | --- | --- |
| 8 MiB | ~97-100 | 37% | 1,7 | W5 189 obj/s, WMIX 183 (ngang 2 MiB) |
| 4 MiB | ~70 | 57% | 2,2 | W2 418, W5 174, W30 29,0, WMIX 182: không tốt hơn 2 MiB |
| 2 MiB (đang dùng) | ~67 | 70% | 2,7-3,1 | W2 481, W5 183, W30 28,0, WMIX 186 |

### 20.9 Bảng nghiệm thu cuối cùng (một cấu hình duy nhất = cấu hình vòng 7: `ack: ssd`, 16 lane, `flush_bytes` 2 MiB, `flush_max_bytes` 32 MiB)

Nguồn số: r7 (mục 19), r8 (mục này). Số RGW ghi nguồn riêng (r5 mục 17, r6 mục 18, r7, r8). Ô còn dùng số cấu hình cũ ghi rõ "chưa đo lại" (không có ô nào của S trong bảng dùng cấu hình cũ trừ các ô đó). "Đạt" theo ngưỡng của `docs/TEST-PLAN.md` mục 5.

| Kịch bản | C1 PUT vượt trội (object/s cao hơn, p99 thấp hơn >= 50%, 0 lỗi/503) | C2 GET không tệ hơn | C3 hết hạn >= 5 lần, p99 PUT +20% | C4 dùng hết HDD, chừa cho LC | C5 SSD < 70% |
| --- | --- | --- | --- | --- | --- |
| P1 (64 kết nối) | **Không đạt**: object/s gấp 2,1 / 1,8 lần (W2 / WMIX); p99 **+63% (W2)**, -14% (WMIX) so RGW (r8; RGW p99 548 / 1.576). W5 -25%, W30 -75% (r6, **chưa đo lại**) | | | HDD 95% (bão hoà) (r8) | SSD 13-16% (r8) |
| P2 (256 kết nối) | **Đạt**: object/s +120% / +65% / +71% / +52% (r8, 5 lần xen kẽ), p99 -69% / -76% / -77% / -71%, 0 lỗi/503. Lưu ý: tỉ lệ S/RGW thấp hơn r5 11-20%, không do `flush_bytes` (4 và 8 MiB không khác) | | | HDD 91-94%; ghi HDD/object 1,9 / 5,0 / 30,8 / 4,8 so RGW 4,3 / 8,1 / 36,6 / 7,0: đạt (r8) | SSD 8-14%: đạt (r8) |
| P3 (50%) | **Đạt** W2 -93%, WMIX -79% (r8); W5 -89%, W30 -70% (r6, **chưa đo lại**); đúng nhịp, 0 lỗi/503 | | | HDD bận 48% (RGW 91-95%), dư >= 50%: đạt (r8) | SSD 6-9%: đạt (r8) |
| P4 (80%) | **Đạt**: p99 -94% (r7) / -92% / -80% / -87% (r8), đúng nhịp, 0 lỗi/503 | | | HDD bận 62-71% (RGW 65-98%), dư >= 29% cho LC: đạt (>= 20%). Ghi HDD/object W30 gần bằng RGW (35,7 so 36,6) | SSD 4-13%: đạt |
| G1 (GET nguội) | | **Đạt**: p99 -45% (W2), -35% (W5), -4% (W30; cùng phiên -17%), object/s cao hơn RGW (r8 so RGW r5) | | HDD 56-85% | SSD 0,3%: đạt |
| G2 (GET + PUT) | PUT p99 -94% (W2), -88% (WMIX) (r7) | **W2 ngang RGW** (GET p99 70,4 so 72,0 ms, r7 cùng phiên); WMIX GET p99 135 so RGW 193 (r7 / r6): đạt | | HDD bận 69-71% (RGW 98%), dư >= 29%: đạt (r7) | SSD 9,5-12,8%: đạt (r6) |
| L1 (cụm rảnh) | | | job gateway 1,6-1,7 s so RGW 59-92 s; **thu hồi đĩa pool W2 7,7 lần (đạt), WMIX 2,9 lần (không đạt ngưỡng 5 lần)** (r8; RGW r5) | HDD bận 13-14% (RGW 25-46%) | |
| L2 (PUT 80% + xoá) | | | **Đạt**: p99 PUT trong lúc xoá -6% (W2 3 đợt, 3 khoảng), +2% (WMIX 1 khoảng) (r8) | HDD bận 69-72% (RGW 95-97%), dư ~30%: đạt | SSD 10-13%: đạt |
| Độ bền | | | | | 0 mất, 0 sai, 0 WAL mồ côi (r7: SIGKILL x1, SIGSTOP x1 cấu hình mới; r5: ma trận đầy đủ, cấu hình cũ) |

Tổng: **C1** đạt ở P2, P3, P4 (cả bốn tải; P3 W5/W30 là số r6), **không đạt ở P1**: p99 thấp hơn RGW >= 50% chỉ ở W30 (-75%, r6), W2 kém RGW 63%, W5 -25% (r6), WMIX -14%; object/s luôn cao hơn. **C2** đạt ở G1 (cả ba tải) và G2 (W2 ngang, WMIX thấp hơn). **C3** đạt về p99 PUT trong lúc xoá; thu hồi đĩa pool >= 5 lần chỉ ở W2 (7,7 lần), WMIX 2,9 lần không đạt (job gateway nhanh hơn 34-58 lần). **C4** đạt (HDD dư 29-52% ở nhịp cố định, ít IO/object hơn RGW; W30 nhịp 80% chỉ hơn RGW 2,5%). **C5** đạt (SSD tmpfs, <= 16%). Chỗ không đạt: P1 p99 (W2 +63%, W5 và WMIX dưới -50%); thu hồi pool WMIX; thêm một số cần theo dõi: tỉ lệ object/s S/RGW ở P2 thấp hơn r5 11-20% (không do `flush_bytes`).

### 20.10 Chưa đo, giới hạn, suy đoán chưa kiểm chứng

- **Chưa đo lại với cấu hình mới**: P1 W5, W30; P3 W5, W30 (số r6, cấu hình cũ); P4 RGW W2 là số r7; G1 RGW (số r5); L1/L2 RGW (số r5); ma trận thử lỗi đầy đủ (SIGTERM, dừng OSD, WMIX) chỉ có r5 (cấu hình cũ) và r7 (SIGKILL, SIGSTOP). Cấu hình cũ (8 MiB) chỉ đo thêm ở P2 W5 và WMIX, không có P2 W2/W30.
- Giải thích P2 S/RGW thấp hơn r5 (sai khác theo phiên, RGW nhanh hơn trong phiên này) là suy đoán: không có cơ sở cũ cùng phiên cho W2/W30. G2 WMIX RGW không đo lại (r6).
- P4/P3/G2 chỉ 5 (3 với P3) phút; P1/G1 2 lần, P2 5 lần, L2 W2 3 đợt 1 lần.
- SSD là tmpfs, HDD giả lập, cụm một host dùng chung với dự án khác (host trống thấp nhất 65 GB trong log khung); chỉ replica 3. Trên HDD thật 7200 vòng chi phí IO thêm của `flush_bytes` 2 MiB có thể khác.
- Cái giá HDD của 2 MiB ở nhịp cố định (+26-59% IO/object, bận 48-71%) đo trên HDD giả lập có trễ 9 ms; hệ quả với tuổi thọ HDD thật chưa đo.

## 21. Vòng 9: đuôi P1 (lọc nhả ngân sách) và phần B (sàn đo thu hồi đĩa) (2026-12-19)

Số thô: `bench/results/r9-*` (`r9-diag` các ô thử, `r9-p1`, `r9-p2`, `r9-p4`, `r9-g2`, `r9-lc` + `r9-L1b-*.alloc.txt`, `r9-l1b-summary.txt`, `r9-floor-trace.txt`, `r9-log-*.txt` là log điều khiển). Điều khiển: `bench/run-r9.sh` (bản sao `run-r8.sh`, thêm biến thể `SC`, bước `l1b`), `bench/r9-try.sh` (một ô P1 với khoá cấu hình, lấy mẫu 200 ms), `bench/r9-all.sh` (ô chặn), `bench/r9-rel.py` (phân bố nhả credit từ mẫu), `bench/r9-floor.sh`, `bench/r9-alloc.py`, `bench/r9-allocsum.py`. Mọi ô: `noisy=0`, 0 lỗi, 0 lần 503. Gateway chạy cấu hình vòng 8 (S3) hoặc ứng viên (SC) tuỳ ô, cùng phiên, xen kẽ.

### 21.1 Chẩn đoán đuôi P1 W2 (cấu hình vòng 8, `b0`)

P1 W2 lại đo 458 object/s, p50 37, p99 895 ms (vòng 6: 437-489, 856-915). Số đo mới:

- Mỗi gateway nhả 7,2 lần flush/s, mỗi lần trung bình 4,5 MiB (p50 <= 4 MiB, p99 <= 16 MiB), mỗi lần ghi HDD kéo dài trung bình 4,0 s (1.392 lần/60 s). Nghĩa là ~28 lần ghi đang bay mỗi gateway và byte được nhả khá mịn ở mức khối (~20 PUT mỗi lần), **giả thuyết "nhả theo từng đợt 8-32 MiB" không đúng ở cấu hình hiện tại** (`flush_bytes` 2 MiB đã làm khối nhỏ).
- Nhưng ở lưới mẫu 200 ms, 30% số mẫu của mỗi gateway **không nhả byte nào**, có 12-17 khoảng lặng >= 0,4 s mỗi 50 s (dài nhất 0,6-0,8 s). Số PUT đang chờ gate trung bình 17-18 trên 21 kết nối mỗi gateway. `gate_wait`: p50 <= 1 ms, trung bình 113 ms, p99 <= 1 s; PUT nhanh (37 ms) và PUT chờ xen nhau vì cả nhóm được đánh thức cùng lúc rồi quay lại cùng lúc.
- Khoảng lặng của ba gateway **trùng nhau** nhiều hơn ngẫu nhiên (cả ba cùng lặng: 24 mẫu, kỳ vọng độc lập 7,4): nguồn nằm ở cụm, không ở từng gateway. OSD đo cùng ô: `txc_commit` trung bình 530 ms (p95 637, max 677), thời gian thao tác ghi OSD trung bình 4,9 s, HDD bận 94%. BlueStore commit (DB/WAL cũng trên HDD giả lập) theo chu kỳ ~0,5 s nên ghi RADOS xong theo cục theo chu kỳ đó; đây là sàn nhịp của cụm thử, không đổi được bằng cấu hình gateway (không đổi BlueStore).

### 21.2 Bước 1: lưới tham số (P1 W2, 60 s, 64 kết nối, một ô mỗi dòng)

| Ô | cấu hình | object/s | p50 / p99 ms |
| --- | --- | --- | --- |
| b0 | cơ sở (vòng 8) | 458 | 37 / 895 |
| fp1m32 | `flush_parallel` 1 | 320 | 50 / 861 |
| fp2m8 | song song 2, khối tối đa 8 MiB | 393 | 93 / 622 |
| fp4m8 | song song 4, 8 MiB | 427 | 39 / 790 |
| fp0m8 | không giới hạn, 8 MiB | 436 | 40 / 977 |
| fp0m4 | không giới hạn, 4 MiB | 356 | 106 / 907 |

Không ô nào giữ được thông lượng mà hạ p99: ít song song hơn hay khối nhỏ hơn chỉ đổi thông lượng lấy p99 (khớp mục 18.2 và `docs/DESIGN-rep3.md` mục 11). (Lưới `max_pending_bytes` giảm 64/128 không đo lại: mục 11 đã có số, thông lượng -20-45%.)

### 21.3 Bước 2: lọc thông thấp việc nhả ngân sách (`wal.release_smooth`)

Ý tưởng: khoảng lặng do cụm không bỏ được, nhưng gate có thể **không truyền** nó cho PUT. Khi đang có PUT xếp hàng, byte của một lần flush vừa xong không nhả ngay mà vào "held" rồi nhỏ giọt theo hàm mũ (mỗi 5 ms nhả `held x (1 - e^(-dt/tau))`); khi không ai chờ thì nhả hết ngay (ở nhịp cố định gate không bao giờ đầy nên hành vi y như cũ). Tổng thông lượng không đổi (bảo toàn dòng), chỉ giữ lại ~ tốc độ xả x tau byte trong "held" nên trần hiệu dụng giảm đúng chừng đó. Khác pacing vòng 6: không thêm trễ theo từng PUT, không dựa ngưỡng. Độ bền không đổi: chỉ credit (RAM/gate) bị giữ thêm, dữ liệu WAL/HDD và thứ tự flush không đụng tới; credit chỉ nhả sau khi dữ liệu đã bền trên HDD (như cũ), chỉ muộn hơn.

| Ô | tau, `max_pending_bytes` | object/s | p50 / p99 ms |
| --- | --- | --- | --- |
| sm250 / sm500 | 250 ms / 500 ms, 256 MiB | 430 / 460 | 113 / 642; 119 / 479 |
| sm1000 / sm2000 | 1 s / 2 s, 256 MiB | 443 / 444 | 139 / 372; 145 / 371 |
| sm4000 | 4 s, 256 MiB | 405 | 165 / 251 |
| sm4k-mp512 (2 lần) | 4 s, 512 MiB | 527 / 539 | 128 / 293; 121 / 259 |
| sm3k-mp384, sm2k-mp384 | 3 s / 2 s, 384 MiB | 480 / 474 | 137 / 296; 138 / 303 |
| sm4k-mp768, sm6k-mp768 | 4 s / 6 s, 768 MiB | 614 / 603 | 113 / 244; 114 / 311 |

Đọc bảng: (1) tau 4 s ở 256 MiB hạ p99 xuống 251 nhưng mất 12% object/s vì "held" (~130 MiB) ăn nửa trần; tăng trần lên 512 MiB bù lại. (2) **Cảnh báo thiên lệch**: ô 60 s có pha nạp đầy bộ đệm ở ~10 giây đầu (object/s ~770-920, p50 35 ms) rồi mới bão hoà (~430-490 object/s). Trần lớn hơn kéo dài pha nạp nên object/s và p99 toàn ô đẹp hơn một phần vì "pha nạp", không phải vì tốc độ xả bền vững tăng (cột object/s của 512/768 MiB là cả ô; trong các khoảng 10 s sau khi bão hoà là 426-489). Vì vậy chọn mức vừa (512 MiB) chứ không đẩy 768 MiB. (3) p99 từng khoảng 10 s sau khi bão hoà của các ô tau 2-4 s: 168-333 ms (trung vị ~225 ms); khoảng đầu (đang nạp đầy) 488-797 ms kéo p99 cả ô lên ~260-300. (4) tau 6 s kém hơn 4 s.

Ứng viên chọn: **`release_smooth: 4s`, `max_pending_bytes: 512 MiB`** (SC). Mã: `internal/blob/wal.go` (gate), khoá cấu hình mới `wal.release_smooth` (mặc định 0 = hành vi cũ), có test đơn vị (`TestGateSmooth*`, `TestBackpressureSmoothedRelease`: nhiều PUT vượt trần đều qua, dữ liệu đúng, gate về 0), `go vet`, `go test -race ./...` và `go test -tags integration ./...` qua.

### 21.4 P1 (64 kết nối, 60 s), 3 hệ xen kẽ cùng phiên; trung vị (các lần)

| Tải | RGW object/s | RGW p50 / p99 ms | S3 (vòng 8) object/s | S3 p50 / p99 ms | **SC object/s** | **SC p50 / p99 ms** | p99 SC so RGW |
| --- | --- | --- | --- | --- | --- | --- | --- |
| W2 (x3) | 220 (216-220) | 288 / 517 (483-519) | 476 (468-479) | 35 / 903 (879-928) | **542 (505-543)** | 125 / **296 (276-303)** | **-43%** (-39%, -42%, -47%) |
| W5 (x2) | 110 (110-110) | 461 / 1.731 (1.712-1.749) | 202 (200-203) | 216 / 1.395 (1.344-1.445) | **225 (222-227)** | 300 / 872 (806-937) | **-50%** (-53%, -46%) |
| WMIX (x2) | 127 (124-130) | 454 / 1.365 (1.272-1.457) | 211 (209-212) | 199 / 1.305 (1.289-1.321) | **251 (251-251)** | 241 / 775 (768-781) | **-43%** (-47%, -39%) |

0 lỗi, 0 lần 503, `noisy=0` ở cả 21 ô. object/s SC gấp 2,0-2,5 lần RGW. **C1 ở P1: object/s đạt; p99 -43% (W2), -50% (W5, một lần -53%, một lần -46%), -43% (WMIX): chưa đạt ngưỡng -50% ở W2 và WMIX**, nhưng từ +75% (S3 vòng 8 W2 so RGW) xuống -43%. Mục tiêu p99 <= ~270 ms ở W2 chỉ đạt 1/3 lần (276, 296, 303). Một phần cải thiện (object/s, p99) đến từ trần 512 MiB làm pha nạp dài hơn (21.3); p99 khoảng bão hoà ~225 ms (đo ở các ô thử, chưa đo theo khoảng ở 21 ô P1).

### 21.5 Ô chặn hồi quy

P2 (256 kết nối vòng kín, 60 s, S3 và SC xen kẽ; trung vị): 

| Tải | S3 object/s | S3 p50 / p99 ms | SC object/s | SC p50 / p99 ms |
| --- | --- | --- | --- | --- |
| W2 (x3) | 486 (409-508) | 429 / 1.952 | **546** (542-557) | 497 / **1.332** |
| WMIX (x2) | 190 (185-196) | 1.276 / 3.493 | **217** (215-219) | 1.236 / 3.316 |

object/s SC cao hơn S3 +12% / +14% (một phần là pha nạp, mục 21.3), p99 thấp hơn 32% / 5%: **không giảm quá 5%, p99 không xấu hơn: đạt**. HDD bận 93-95%, ghi HDD +6-12% (SC 60-64 nghìn lần so 54-58 nghìn trong 60 s, do ghi nhiều hơn).

P4 (80% công suất RGW, 5 phút, 256 kết nối, S3 và SC): 

| Tải | S3 p50 / p99 ms | SC p50 / p99 ms | HDD bận S3 / SC | ghi HDD IO/object S3 / SC |
| --- | --- | --- | --- | --- |
| W2 (150,0/s) | 12 / 18 | 12 / 18 | 70,1% / 70,7% | 3,03 / 3,05 |
| WMIX (83,6/s) | 13 / 66 | 13 / 64 | 69,2% / 69,3% | 5,66 / 5,65 |

Giống hệt (ở nhịp cố định gate không đầy nên lọc không hoạt động): **đạt**.

G2 W2 (PUT nhịp 80% + 10% GET, 256 kết nối, **3 phút** thay vì 5 phút do đĩa host, 2 lần xen kẽ RGW, S3, SC):

| Lần | RGW GET p99 / PUT p99 ms | S3 GET p99 / PUT p99 | SC GET p99 / PUT p99 | HDD bận RGW / S3 / SC |
| --- | --- | --- | --- | --- |
| 1 | 68,7 / 311,9 | 66,6 / 17,1 | 64,8 / 16,8 | 98% / 70% / 71% |
| 2 | 71,3 / 347,6 | 65,3 / 17,2 | 62,9 / 17,3 | 98% / 72% / 70% |

GET p99 SC thấp hơn RGW 6-12%: **đạt**.

Thử lỗi (SC, `bench/r5-faults.sh`, 256 kết nối bão hoà): SIGKILL một gateway lúc ghi: 39.028 key nhận 200, GET lại **dung=39.028 mat=0 sai=0**, `wal.*` mồ côi sau tắt êm 0 (172 PUT lỗi là các request đang bay lúc giết, chưa nhận 200). SIGSTOP 90 s: 76.500 key 200, **mat=0 sai=0**, mồ côi 0 (86 PUT lỗi/thời gian chờ). Lúc giữ credit, dữ liệu chưa flush vẫn nằm trong WAL nên khôi phục như cũ.

### 21.6 Phần B: thu hồi đĩa L1 WMIX (7,4 s so với 21,3 s)

Giả thuyết: 7,4 s là sàn của phép đo `ceph df`, không phải của BlueStore. Kiểm chứng trực tiếp:

1. **Đối chứng thuần phép đo** (`bench/r9-floor.sh`): ghi 400 object 4 MiB vào `pack.data.rep3` (tên `r9ctl.*`), xoá bằng `rados rm` (xong sau 4,3 s), lấy mẫu mỗi ~2,7 s. `bluestore.allocated` (perf dump 6 OSD HDD, tức thời) và số object **đã về mốc ở mẫu đầu tiên (0,05 s sau khi rm xong)**, trong khi `ceph df` used: 649 MB (0,05 s) -> 305 MB (2,75 s) -> **7,6 MB (5,44 s)**. Chu kỳ báo cáo OSD -> mgr -> mon là 5 s (`osd_mon_report_interval` 5, `mgr_stats_period` 5): `ceph df` luôn chậm 5-6 s so với thực tế cho cả gateway lẫn RGW.
2. **L1 cùng phiên với `bluestore.allocated` thật** (`bench/run-r9.sh l1b`, 6 GiB, `r9-l1b-summary.txt`, mốc = lúc bắt đầu xoá; tính tới khi allocated cả 6 OSD HDD về mốc + 5%):

| Tải | gateway: job / allocated về mốc / `ceph df` | RGW: allocated về mốc / `ceph df` | tỉ số thật | tỉ số theo `ceph df` |
| --- | --- | --- | --- | --- |
| W2 | 1,6 s / **2,3 s** / 7,4 s | **48,3 s** / 53,0 s | **21 lần** | 7,2 lần |
| WMIX | 1,7 s / **1,7 s** / 7,4 s | **16,0 s** / 21,1 s | **9,6 lần** | 2,9 lần |

Kết luận: 7,4 s là sàn của đường thống kê (5,4 s đo trực tiếp ở đối chứng + ~2 s thật), không phải thời gian OSD xoá nền: gateway trả đĩa thật trong 1,7-2,3 s, nhanh hơn RGW 9,6-21 lần, vượt ngưỡng 5 lần ở cả hai tải. Với thước đo `ceph df` (độ phân giải 5 s không đổi được nếu không đổi cấu hình mgr/OSD, nằm ngoài quy tắc) WMIX vẫn là 2,9 lần: đây là **giới hạn của thước đo**, áp dụng như nhau cho RGW. Không thử `expiry.delete_concurrency` hay đổi thứ tự xoá vì job gateway chỉ 1,6-1,7 s và allocated đã về mốc ngay sau job (không còn phần OSD xoá nền để rút ngắn). Cấu hình Ceph, `max_blob_mib` không đổi. (RGW L1 chỉ một lần mỗi tải trong vòng này; số r5 `ceph df` của RGW 21-57 s phù hợp.)

### 21.7 Bảng nghiệm thu cập nhật (chỉ các ô đổi so với mục 18.7/20.9)

| Ô | Kết quả vòng 9 (SC) | Trạng thái |
| --- | --- | --- |
| C1 P1 (64 kết nối) | object/s gấp 2,0-2,5 lần RGW; p99 -43% / -50% / -43% (W2 / W5 / WMIX); W30 không đo lại | **Chưa đạt -50%** ở W2 (1/3 lần <= 270 ms) và WMIX; W5 ở ngưỡng (-46%, -53%); từ +75% xuống -43% |
| C1 P2, P4 | không xấu hơn S3 (P2 +12% / +14% object/s, p99 -32% / -5%; P4 giống hệt) | Đạt |
| C2 G2 W2 | GET p99 63-65 ms so RGW 69-71 | Đạt |
| C3 L1 thu hồi pool | thật (allocated): W2 21 lần, WMIX 9,6 lần; theo `ceph df`: 7,2 / 2,9 lần | **Đạt** theo thước đo thật; `ceph df` WMIX 2,9 lần là sàn đo |
| Thử lỗi (SC) | SIGKILL x1, SIGSTOP x1: 0 mất, 0 sai, 0 mồ côi | Đạt |

### 21.8 Đã đạt, chưa đạt, suy đoán, giới hạn

- **Đo được**: phân bố nhả credit và khoảng lặng, tương quan giữa ba gateway, `txc_commit` ~0,53 s, lưới tham số (không có ô nào hạ p99 mà giữ thông lượng), ảnh hưởng tau và trần pending, các ô chặn, sàn `ceph df` 5,4 s và thời gian trả đĩa thật.
- **Suy đoán**: nguyên nhân khoảng lặng là chu kỳ commit BlueStore (tương quan và `txc_commit` ~0,5 s phù hợp, chưa chứng minh bằng thay đổi cấu hình OSD vì bị cấm); p99 ổn định ~225 ms sau pha nạp chỉ đo ở 3 ô thử (khoảng 10 s), không ở 21 ô P1.
- **Chưa đạt**: P1 p99 -50% ở W2/WMIX (tốt nhất -47% một lần, trung vị -43%); lý do còn lại (đo): pha chuyển sang bão hoà (khoảng 10 s đầu, p99 488-797 ms) và sàn nhịp commit của cụm; muốn hạ thêm phải tăng tau/trần (đổi thông lượng ở pha ngắn, giả tạo ở ô 60 s) hoặc pacing (đã bỏ).
- **Giới hạn**: object/s và p99 cả ô P1/P2 của SC được hưởng pha nạp của trần 512 MiB; WAL pool cần dự phòng thêm (trần cứng 512 MiB x 3 gateway x 3 bản sao ~4,5 GiB raw SSD tmpfs; đo đỉnh chưa lấy riêng); G2 3 phút; thử lỗi 1 lần mỗi kiểu; P4/G2 chỉ S3/SC (RGW G2 cùng phiên, RGW P4 giữ số r8); P1 W30 không đo lại; RGW L1 một lần.
- **Sự cố**: ô G2 RGW đầu tiên (5 phút) đẩy host xuống 57-58 GB (thấp hơn 60 GB; watchdog dừng s3bench lúc 14:15, ô bỏ), đã purge + thu hồi (lên 94 GB) và đo lại G2 3 phút. Mức đĩa thấp nhất: 57 GB. Một lệnh purge chạy bằng `timeout` bị cắt giữa chừng (chạy lại đầy đủ, không hậu quả).

## 22. Vòng 10: P1 ở trạng thái bền, các ô chưa đo với cấu hình cuối, bảng nghiệm thu cuối (2026-12-19)

Số thô: `bench/results/r10-*` (`r10-p1`, `r10-p3`, `r10-p4`, `r10-g1`, `r10-lc`, `r10-l1b-summary.txt`, `r10-L1b-*.alloc`, `r10-f-*.verify.txt`, `r10-p1-summary.txt`, `r10-summary.txt` là bảng từng ô tạo bởi `bench/r10-table.py`, `r10-log-*.txt` là log điều khiển). Điều khiển: `bench/run-r10.sh` (bản sao `run-r9.sh`: biến thể `SC` = cấu hình khuyến nghị đã commit, `CAND` = ứng viên; bước `p1` chọn độ dài ô theo đĩa), `bench/r10-part3.sh` (chuỗi phần 3), `bench/r10-faults.sh` (bản sao `r5-faults.sh` với `DUR`, `KILL_AT` ngắn), `bench/r10-summary.py` (P1 theo từng 10 s và trung vị), `bench/r10-table.py`. Công cụ: `tools/s3bench -warmup 20s` (mới, có `TestAfterWarmup`). Mã gateway **không đổi** trong vòng này (`deploy/dev/packgw.yaml` giữ nguyên giá trị: ack ssd, 16 lane, `flush_bytes` 2 MiB, `flush_max_bytes` 32 MiB, `max_pending_bytes` 512 MiB, `release_smooth` 4 s).

### 22.1 Phép đo trạng thái bền (P1) và vì sao

Vòng 9 cảnh báo ô 60 s chứa pha nạp đầy bộ đệm (~10 s đầu). `s3bench -warmup 20s` vẫn chạy tải đủ thời gian nhưng bỏ mọi request hoàn thành trong 20 s đầu khỏi dòng tổng; dòng `-interval 10s` vẫn tính từ đầu nên nhìn thấy pha nạp. Áp dụng y hệt cho RGW. Xen kẽ RGW và SC cùng phiên, 64 kết nối vòng kín, qua TLS/HAProxy.

**Độ dài ô bị rút ngắn do đĩa (khác yêu cầu 120 s + warmup 20 s)**: host chỉ còn 85-89 GB ngay sau thu hồi (vòng 9: 94 GB; số này giảm dần cả phiên vì máy dùng chung với dự án khác, cuối phiên chỉ còn 65-73 GB), mà SC ghi vật lý ~380-450 MB/s (obj/s x kích thước x 3 bản sao; W2 120 s là ~45 GB). Quy tắc >= 65 GB sau ô chỉ cho ~60 s ở SC. Vì vậy mọi ô P1 dài **60 s, warmup 20 s, tức 40 s đo trạng thái bền** (RGW và SC cùng độ dài). Mỗi cửa sổ 10 s có ~4.300 (W2 SC) tới ~270 (W30) request; p99 mỗi cửa sổ 10 s sau pha nạp ổn định (xem dưới), nhưng mẫu ngắn hơn kế hoạch (100 s). Đây là giới hạn của phép đo.

| Tải | RGW object/s | RGW p50 / p90 / p99 ms | SC object/s | SC p50 / p90 / p99 ms | p99 SC so RGW (từng lần; trung vị) |
| --- | --- | --- | --- | --- | --- |
| W2 (x3) | 222,3 (220,2-226,6) | 281 / 372 / 487 | **430,4** (423,8-456,3) | 146 / 182 / **215** | -55%, -62%, -56%; **-56%** |
| W5 (x2) | 111,0 (108,2-113,8) | 472 / 1.203 / 1.720 | **178,7** (172,3-185,0) | 354 / 448 / **564** | -67%, -68%; **-67%** |
| W30 (x2) | 16,0 (15,6-16,5) | 1.662 / 14.566 / 17.997 | **28,6** (27,8-29,5) | 2.199 / 2.593 / **2.948** | -85%, -83%; **-84%** |
| WMIX (x2) | 127,3 (127,2-127,3) | 450 / 849 / 1.353 | **204,1** (197,7-210,5) | 299 / 466 / **642** | -51%, -54%; **-53%** |

p99 từng cửa sổ 10 s (ms), W2: RGW 429-729 mọi cửa sổ; SC cửa sổ đầu 644 / 857 / 691 (pha nạp, **bị loại khỏi dòng tổng**), các cửa sổ sau 172-292 (trung vị ~200). W5 SC: cửa sổ đầu 1.964-2.282, sau đó 414-623. WMIX SC: đầu 1.318-1.788, sau 568-745. Đầy đủ ở `r10-p1-summary.txt`. 0 lỗi, 0 lần 503, `noisy=0` ở 17/18 ô (ô cuối SC WMIX lần 2 đo xong rồi bị khung dừng vì đĩa 64 GB < 65 GB trước khi ghi dòng nhiễu; kết quả s3bench hợp lệ, 0 lỗi). Phân bố ba gateway ở HAProxy `balance leastconn`: số PUT 200 mỗi instance lệch tối đa ~10% (W2: 10.572 / 9.984 / 9.898; WMIX 4.521 / 4.545 / 5.158); haproxy.cfg đã là `leastconn` từ trước nên bước 1 của phần 2 không còn gì để đổi.

**Kết luận phần 1**: ở trạng thái bền, cấu hình SC **đã đạt C1 ở P1 cả bốn tải**: object/s gấp 1,6-1,9 lần RGW và p99 thấp hơn RGW 53-84% (trung vị), W2 3/3 lần, W5 2/2, WMIX 2/2 đều <= -50%. Kết quả vòng 9 (-43% W2/WMIX) bị bóp méo bởi pha nạp trong ô 60 s: p99 cả ô gồm cả cửa sổ đầu 640-860 ms (và object/s cả ô là 540 thay vì 430 bền vững). Mốc P1 chính thức mới là bảng trên; số vòng 9 không dùng nữa cho P1.

### 22.2 Phần 2: tối ưu tiếp đuôi P1 — không cần

Điều kiện dừng của đề bài (W2/W5/WMIX đều p99 <= 50% RGW ở >= 2/3 lần và trung vị) đã thoả ngay với SC, nên **không thử** bước 2 (lưới `release_smooth` x `max_pending_bytes`), bước 3 (token bucket theo EWMA tốc độ flush) hay bước 4, và **không có ứng viên nào vào `deploy/dev/packgw.yaml`**: cấu hình khuyến nghị giữ nguyên, mã `internal/blob/wal.go` không đổi. Bước 1: `balance leastconn` đã dùng (xem trên). Ô chặn P2/P4/G2 cho "ứng viên cuối" không áp dụng vì ứng viên cuối là chính SC vòng 9; các số P2/P4 W2, WMIX/G2 của SC vẫn là số vòng 9 (mục 21.5, cùng cấu hình và cùng mã), nêu rõ ở bảng nghiệm thu. Phân tích Little (64 kết nối / object/s = trễ trung bình 150 ms ở 430 object/s) cho thấy p99 của SC ở trạng thái bền (215 ms) chỉ gấp 1,4 lần trung bình, tức hàng đợi FIFO ở cổng đã đều; phần "đuôi" còn lại ở vòng 9 chủ yếu là pha nạp.

### 22.3 P3 (50% công suất RGW, 3 phút, 256 kết nối)

Nhịp: W2 93,7, W5 48,2, W30 7,9, WMIX 52,2 object/s (`r6-rates.env`). Đạt đúng nhịp, 0 lỗi, 0 lần 503, `noisy=0`.

| Tải | RGW p50 / p99 ms | SC p50 / p99 ms | p99 SC so RGW | HDD bận RGW / SC (iostat) | ghi HDD IO/object RGW / SC |
| --- | --- | --- | --- | --- | --- |
| W2 | 172 / 241 | 12 / 18 | -93% | 95% / 49% | 6,90 / 3,25 |
| WMIX | 172 / 306 | 14 / 66 | -78% | 91% / 48% | 11,45 / 5,99 |
| W5 | (không đo RGW; r6: 254 ms) | 17 / 25 | -90% (so số r6) | - / 56% | - / 7,41 |
| W30 | (không đo RGW; r6: 250 ms) | 59 / 76 | -70% (so số r6) | - / 43% | - / 36,66 |

(HDD bận ở RGW cao vì ở 50% nhịp RGW vẫn dùng HDD gấp đôi gateway; số lấy từ `iostat` trong `r10-summary.txt`.)

### 22.4 P4 W5 và W30 (80% công suất RGW, cấu hình cuối)

**2 phút thay vì 5 phút do đĩa** (W5 135 MB/s vật lý x 300 s = 40 GB). Nhịp W5 77,1, W30 12,66 object/s. 0 lỗi, 0 lần 503, `noisy=0`.

| Tải | SC p50 / p99 ms | RGW p99 ms (r8, 5 phút; không đo lại) | HDD bận (iostat) | ghi HDD IO/object |
| --- | --- | --- | --- | --- |
| W5 | 17 / 25 | 301 | 71% | 6,49 |
| W30 | 58 / 77 | 373 | 63% | 35,80 |

W30 ở 80%: 35,8 IO/object, gần như bằng RGW (36,6) như đã ghi ở vòng 8 (`flush_bytes` 2 MiB mất lợi thế HDD ở W30).

### 22.5 G1 (GET nguội, 32 kết nối, 60 s, x2, RGW và SC cùng phiên)

Nạp từng hệ rồi GET, xoá dữ liệu giữa hai hệ (đĩa). W2 20.000 object; W5 9.000 (RGW và SC); W30 1.000. `dropcache` trước mỗi ô. **Sự cố khung**: lần chạy đầu W5/W30 bị `ensure_disk` (ngưỡng 66 GB) xoá dữ liệu vừa nạp nên các ô GET trả 100% lỗi; đã bỏ các dòng đó, sửa (`ENSURE_GB=40`, `MINFREE=58` chỉ cho ô GET vì GET không ghi) và chạy lại.

| Tải | RGW object/s, p50 / p99 ms (hai lần) | SC object/s, p50 / p99 ms (hai lần) |
| --- | --- | --- |
| W2 | 403 / 411; 33 / 328 và 35 / 354 | **643 / 639**; 36 / **152** và 35 / **158** |
| W5 | 233 / 241; 46 / 696 và 49 / 647 | **370 / 357**; 63 / **286** và 62 / **321** |
| W30 (1.000 object, mẫu nhỏ) | 59,7 / 60,6; 147 / 3.160 và 373 / 1.646 | 71,3 / 73,9; 246 / 2.392 và 298 / 1.548 |

GET p99 SC thấp hơn RGW 54-55% (W2), 50-59% (W5), 24% và 6% (W30, 1.000 mẫu mỗi lần, p99 dao động mạnh giữa hai lần).

### 22.6 L1 theo `bluestore.allocated` (`bench/r9-alloc.py`): **chỉ x1, 1,5 GiB**

Đĩa: L1 6 GiB (x3 bản sao) không còn chỗ; thử 4,5 GiB lúc host 66 GB làm đĩa xuống 54 GB (sự cố, mục 22.9; ô sau đó cũng bị bỏ vì dọn dở) và bị bỏ; chạy lại 1,5 GiB (W2 6.897 object, WMIX 3.373 object). Lần 2 của mỗi tải bị khung dừng vì đĩa < 65 GB nên **chỉ có một lần mỗi (hệ, tải)**, không đạt yêu cầu x2.

| Tải | RGW: allocated về mốc (+5%) / `ceph df` | gateway: job / allocated về mốc / `ceph df` | tỉ số thật |
| --- | --- | --- | --- |
| W2 | **13,6 s** / 21,2 s | 1,3 s / **0,83 s** / 7,3 s | **16 lần** (`ceph df`: 2,9 lần) |
| WMIX | **4,8 s** / 10,5 s | 0,46 s / **0,47 s** / 3,8-11,0 s | **10 lần** (`ceph df`: 0,95-2,8 lần) |

Theo thước thật gateway vượt ngưỡng 5 lần ở cả hai tải (khớp vòng 9: 21 và 9,6 lần). Theo `ceph df` (độ phân giải 5 s) WMIX không đạt vì sàn thước đo (21.6); với kích thước nhỏ hơn thì sàn còn lớn hơn phần xoá thật nên tỉ số theo `ceph df` thấp hơn vòng 9. RGW ở 1,5 GiB nhanh hơn ở 6 GiB (13,6 so 48 s) vì GC ít; tỉ số có thể phụ thuộc kích thước.

### 22.7 Thử lỗi đầy đủ với cấu hình cuối (bão hoà 256 kết nối, `bench/r10-faults.sh`)

Rút ngắn do đĩa: phát tải bão hoà 22 s, lỗi ở giây 15 (SIGKILL/SIGSTOP); OSD: tải 250 object/s 45 s, dừng OSD ở giây 15, 30 s. (Vòng 5-9: 70-150 s.) Mỗi lần sau đó: chờ PG sạch, chờ flush, GET lại mọi key đã nhận 200, tắt êm 3 gateway rồi đếm object `wal.*`.

| Lần | key nhận 200 | đúng | mất | sai | `wal.*` mồ côi sau tắt êm |
| --- | --- | --- | --- | --- | --- |
| SIGKILL gateway 2 | 17.720 | 17.720 | 0 | 0 | 0 |
| SIGKILL gateway 3 | 18.109 | 18.109 | 0 | 0 | 0 |
| SIGSTOP 90 s gateway 2 | 17.855 | 17.855 | 0 | 0 | 0 |
| SIGSTOP 90 s gateway 3 | 18.173 | 18.173 | 0 | 0 | 0 |
| dừng OSD SSD (osd.6) 30 s | 11.249 | 11.249 | 0 | 0 | 0 |
| dừng OSD HDD (osd.0) 30 s | 11.249 | 11.249 | 0 | 0 | 0 |

Sau mỗi lần cụm 9/9 OSD, PG active+clean. Còn 32-48 object `wal.*` sau 4 phút chờ là WAL của blob đang mở trên gateway sống (bình thường). Giới hạn: tải bão hoà chỉ ~22 s nên backlog WAL chưa flush lúc gây lỗi nhỏ hơn các vòng trước (pending đỉnh chưa lấy riêng); SIGSTOP có tải trong 7 s đầu của 90 s dừng. Phần còn lại giống vòng 5-9.

### 22.8 BẢNG NGHIỆM THU CUỐI (cấu hình khuyến nghị duy nhất = SC; nguồn từng số)

C1: object/s cao hơn RGW **và** p99 thấp hơn RGW >= 50%, 0 lỗi, 0 503, cả W2/W5/W30/WMIX.

| Ô | Kết quả (gateway so với RGW cùng phiên) | Nguồn | Đạt |
| --- | --- | --- | --- |
| P1 W2 | 430 / 222 object/s; p99 215 / 487 ms (-56%) | r10, ô 60 s, warmup 20 s, x3 | **Đạt** |
| P1 W5 | 179 / 111; 564 / 1.720 (-67%) | r10, x2 | **Đạt** |
| P1 W30 | 28,6 / 16,0; 2.948 / 17.997 (-84%) | r10, x2 | **Đạt** |
| P1 WMIX | 204 / 127; 642 / 1.353 (-53%) | r10, x2 | **Đạt** (biên: -51%, -54%) |
| P2 (256 kết nối) W2 | SC 546 object/s, p99 1.332 ms; RGW 219 / 6.276 (r8) | **số cũ**: SC r9 (60 s có pha nạp, cùng cấu hình), RGW r8 | Đạt (p99 -79%, object/s gấp 2,5) |
| P2 WMIX | SC 217, p99 3.316; RGW 122 / 11.898 (r8) | số cũ: SC r9, RGW r8 | Đạt (-72%, gấp 1,8) |
| P2 W5, W30 | S3 vòng 8: 183 / 3.190 và 28,0 / 14.911 so RGW 111 / 13.210 và 16,4 / 63.621 | **số cũ r8** (trước `release_smooth`; chưa đo lại với SC) | Đạt theo số cũ |
| P3 (50%) W2, WMIX | p99 18 / 241 và 66 / 306 | r10 | Đạt (-93%, -78%) |
| P3 W5, W30 | p99 25 và 76 ms; RGW chỉ có số r6 (254, 250) | r10 (SC), RGW r6 | Đạt (so số cũ) |
| P4 (80%) W2, WMIX | p99 18 / 307 và 64 / 492 | **số cũ**: SC r9 5 phút, RGW r7 | Đạt |
| P4 W5, W30 | p99 25 và 77 ms (2 phút); RGW r8: 301, 373 | r10 (SC, 2 phút do đĩa), RGW cũ | Đạt (so số cũ) |
| G1 GET nguội W2 / W5 / W30 | p99 152-158 / 286-321 / 1.548-2.392 so RGW 328-354 / 647-696 / 1.646-3.160 | r10, cùng phiên, x2 | Đạt (W30: mẫu nhỏ, hai lần chưa tách hẳn: 24% và 6%) |
| G2 W2 (PUT 80% + 10% GET) | GET p99 63-65 so RGW 69-71 ms | **số cũ r9**, 3 phút | Đạt |
| G2 WMIX | GET p99 149 và 121 so RGW 193 ms | số cũ r7 | Đạt |
| L1 W2 / WMIX (allocated thật) | 16 lần / 10 lần nhanh hơn RGW (0,83 so 13,6 s; 0,47 so 4,8 s) | r10, **x1, 1,5 GiB** | Đạt (>= 5 lần); theo `ceph df`: W2 2,9 lần, WMIX <= 2,8 lần (sàn đo 5 s) |
| L2 (PUT 80% lúc xoá) | PUT p99 không tăng (-6% W2, +2% WMIX) | số cũ r8 | Đạt |
| Thử lỗi | SIGKILL x2, SIGSTOP 90 s x2, OSD SSD 30 s, OSD HDD 30 s: 0 mất, 0 sai, 0 mồ côi | r10, tải bão hoà rút ngắn (22 s) | Đạt |
| Lỗi / 503 | 0 / 0 ở mọi ô r10 | r10 | Đạt |

Chi phí HDD (không đổi): flush_bytes 2 MiB làm ghi HDD mỗi object ở nhịp cố định cao hơn bản 8 MiB (W2 3,25, WMIX 5,99, W5 7,41, W30 36,7 IO/object ở 50%; ở 80%: W5 6,49, W30 35,8), HDD bận 43-71%.

### 22.9 Giới hạn, suy đoán, sự cố, mức đĩa

- **Đo được**: P1 trạng thái bền (40 s/ô), P3, P4 W5/W30 (2 phút), G1 (x2 cùng phiên), L1 thật (x1, 1,5 GiB), thử lỗi (6 lần).
- **Số cũ dùng trong bảng**: P2 (r8, r9), P4 W2/WMIX (r9, RGW r7), G2 (r9, r7), L2 (r8), RGW P3 W5/W30 (r6), RGW P4 W5/W30 (r8).
- **Suy đoán**: p99 bền ổn định ở cửa sổ dài hơn 40 s (chưa đo 100 s); P2 ở trạng thái bền chưa đo lại (p99 và object/s P2 r9 vẫn mang pha nạp 10 s trên ô 60 s, nên bị lạc quan hơn); tỉ số L1 ở 6 GiB (r9) ngoại suy từ 1,5 GiB.
- **Giới hạn**: SSD tmpfs, HDD giả lập, cụm một host (xem FINAL-SUMMARY mục 6). Ô P1 chỉ 60 s; L1 x1; P4 W5/W30 2 phút; thử lỗi tải ngắn. Phần 2 (tối ưu thêm) không chạy vì điều kiện dừng đã đạt.
- **Mức đĩa**: host trống thấp nhất đo được **54 GB** (21:22, L1 RGW W2 4,5 GiB: khung `step_lc` chỉ kiểm tra "còn >= ENSURE_GB" **trước** ô mà không trừ lượng sắp ghi và `lc` không có watchdog; ABORT chạy khi quét thấy < 65 GB). Các lần khác dưới 65 GB: 64 GB lúc P1 WMIX SC lần 2 (18:42), 64 GB hai lần ở L1 RGW W2 (21:59, 23:37). **Thử lỗi không có mẫu đĩa** (`r10-faults.sh` chạy ngoài `run-r10.sh` nên không có bộ lấy mẫu đĩa); mỗi lần ghi ~12-13 GB vật lý từ nền 70-73 GB, ước tính (không đo) còn ~58-61 GB. Quy tắc >= 65 GB bị phạm: 1 lần nặng (54 GB đo được), 3 lần 1 GB, và thử lỗi (ước tính). Nền host sau thu hồi giảm dần 89 -> 65 GB suốt phiên (dự án khác dùng chung ổ); `prodlike-reclaim.sh` không trả thêm được vì ảnh đĩa OSD đã gần rỗng.
- **Sự cố khác**: (1) lần đầu G1 W5/W30 bị khung xoá dữ liệu nạp (đã sửa, mục 22.5). (2) Khi dọn L1 bị dừng giữa chừng tôi xoá nhầm 3 bucket `rgw-lcx-*` (do `devseed` tạo); ô L1 tiếp theo ghi vào bucket không tồn tại, 256 kết nối lặp lỗi 404 làm loadavg ~480 trong ~20 phút trước khi tôi nhận ra và dừng (dừng đúng pid; tạo lại bucket bằng `go run ./tools/devseed`; dữ liệu và kết quả các ô khác không bị ảnh hưởng, các ô đo xong trước đó có `noisy=0`). (3) Hai lần dừng chuỗi bằng `kill` pid giữa chừng để lại tiến trình con mồ côi của khung (gc loop), đã dừng đúng pid. (4) Các ô L1 4,5 GiB bị bỏ khỏi kết quả.

## 23. Vòng 11: trần của cụm giả lập và gateway/RGW đạt bao nhiêu phần trăm của trần; P2 bền, P1 cửa sổ dài, đo lại cùng phiên, thử lỗi (2026-12-20)

Số thô: `bench/results/r11-*` (`r11-ceil-*.rados.txt` và `r11-ceil-summary.txt`; `r11-p2`, `r11-p1`, `r11-p4`, `r11-g2`, `r11-lc` + `-noise`/`-osd`/`-gw`; `r11-p2-summary.txt`, `r11-p1-summary.txt`; `r11-f-kill1.verify.txt`, `r11-f-stop1.verify.txt`; `r11-log-*.txt` là log điều khiển). Điều khiển: `bench/run-r11.sh {ceil,p2,p1,p4,g2,l2}` (khung có kiểm đĩa riêng, xem 23.1), `bench/r11-all.sh` (chuỗi sau P2), `bench/r11-faults.sh` (bản sao `r10-faults.sh` có watchdog đĩa), `bench/r11-ceil.py`, `bench/r11-summary.py` (thêm MiB/s và % trần). Mã gateway và `deploy/dev/packgw.yaml` **không đổi** (cấu hình SC: ack ssd, 16 lane, `flush_bytes` 2 MiB, `flush_max_bytes` 32 MiB, `max_pending_bytes` 512 MiB, `release_smooth` 4 s). Mọi ô: 3 gateway sau HAProxy so với 3 RGW, TLS, xen kẽ cùng phiên, cổng nhiễu loadavg < 6 (không ô nào `noisy`), 0 lỗi, 0 lần 503 (trừ thử lỗi 23.6, nơi yêu cầu tới gateway bị kill/stop thất bại có chủ ý).

### 23.1 Quy tắc đĩa và cách áp dụng

Host chỉ trống 66-69 GB (giảm dần vì dự án khác). Trước mỗi ô: `df` thật, ước lượng ghi vật lý = obj/s x kích thước x 3 bản x thời gian (x1,1 pha nạp), chỉ chạy nếu (trống - ước lượng) >= 42 GB; ô nào không đủ thì rút ngắn. Watchdog 2 s (`run-r11.sh`, `r11-faults.sh`) dừng đúng `s3bench`/`waltest`/`rados` của mình nếu host < 40 GB (không kích hoạt lần nào). Khung `run-tls-plan.sh` được gọi với `ENSURE_GB=0` (không tự xoá dữ liệu giữa ô, tránh lỗi vòng 10), `MINFREE=40`, `RECLAIM_BELOW=999` (**purge + thu hồi (`prodlike-reclaim.sh`) sau mỗi ô**, chờ HDD rảnh mới đo ô kế; mỗi lần thu hồi trả đĩa về 63-68 GB, nền không bao giờ tụt dưới 55 GB nên không phải dừng sớm). **Trống thấp nhất đo được: 41 GB** (P1 SC lần 3, 01:24; ước lượng ghi P1 thấp hơn thực tế ~1 GB, vẫn >= sàn 40 GB); thử lỗi SIGKILL xuống 42 GB.

Độ dài ô bị rút vì đĩa (so với yêu cầu): **P1 chỉ 64 s (warmup 20 s, đo 44 s), không phải 80-100 s**: lần chạy đầu tự bỏ ô vì ước lượng 435 MB/s cho phép < 60 s; tôi dừng chuỗi (pid của mình, chưa có ô nào chạy), hạ ước lượng W2 P1 xuống 360 MB/s (P2 SC W2 đo thật: 22 GB trong 60 s) và đặt trần 64 s. P2 giữ 60 s như yêu cầu (không ô nào phải rút). P4/G2 2 phút (đúng yêu cầu), L2 100 s và 1,5 GiB, thử lỗi tải 51-53 s. Không ô nào bị bỏ hẳn ngoài việc không đo RGW cho L2 (không yêu cầu) và không thêm ô trần t64 (không đủ thời gian, trần đã phẳng giữa 16 và 32 luồng).

### 23.2 Trần của cụm giả lập (không qua gateway/RGW): `rados bench` ghi vào `pack.data.rep3` (replica 3, HDD)

`rados bench 25 write -b <cỡ> -t <luồng> --no-cleanup` chạy trong container `ceph`, `rados cleanup` ngay sau ô (0 object `benchmark_data` còn lại), rồi purge và thu hồi. MiB/s logic trung bình giây 6-25 (bỏ 5 s đầu); ghi vật lý = x3.

| Ô | MiB/s logic (bền) | tổng cả ô | ghi vật lý | độ trễ TB | HDD bận (iostat, TB các giá trị khác 0) |
| --- | --- | --- | --- | --- | --- |
| 4 MiB, 16 luồng | 66,6 | 66,0 | ~200 MB/s | 0,96 s | 73% |
| 4 MiB, 32 luồng | 67,0 | 63,3 | ~201 MB/s | 1,94 s | 72% |
| 16 MiB, 16 luồng | **123,2** | 124,2 | ~370 MB/s | 1,99 s | 69% |
| 16 MiB, 32 luồng | 120,8 | 124,1 | ~362 MB/s | 3,81 s | 68% |

Nhận xét: (1) trần phụ thuộc cỡ object, không tăng khi thêm luồng (16 -> 32 chỉ làm tăng độ trễ), nên là trần thật của HDD giả lập (trễ 9 ms, iocost) chứ không phải do thiếu song song. (2) Gateway ghi blob 16 MiB (gom 4 MiB x nhiều lane, flush 32 MiB), nên **trần tham chiếu là 16 MiB: ~122 MiB/s logic (~365 MB/s ghi vật lý)**; trần 4 MiB (~67) thấp hơn thông lượng gateway ở P2 (157-164%) vì ghi object 4 MiB đơn lẻ trả 1 lần trễ mỗi object. (3) Ghi vật lý ~365 MB/s trùng với mức khung đo được ở P2 SC (~370 MB/s), tức gateway SC ở P2 đã chạm trần HDD.

### 23.3 P2 trạng thái bền (256 kết nối, 60 s, `-warmup 20s`, đo 40 s; RGW và SC xen kẽ cùng phiên)

Nguồn: `r11-p2.jsonl`, `r11-p2-summary.txt`. % trần = MiB/s logic (obj/s x kích thước TB của tải; s3bench `mb_per_s` đổi từ 10^6 sang MiB) chia cho 122 MiB/s (trần 16 MiB). Ô W30 SC/RGW "seconds" > 40 vì request chậm hoàn thành sau mốc 60 s.

| Tải | Hệ | lần | object/s | MiB/s | % trần 16 MiB | p50 ms | p99 ms | 503 | lỗi |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| W2 | RGW | 1, 2 | 210,1 / 223,6 | 46,8 / 49,8 | 38% / 41% | 346 / 334 | 7.014 / 5.974 | 0 | 0 |
| W2 | SC | 1, 2 | 467,1 / 476,5 | 104,0 / 106,1 | 85% / 87% | 538 / 532 | 800 / 729 | 0 | 0 |
| WMIX | RGW | 1, 2 | 129,0 / 125,7 | 58,2 / 57,5 | 48% / 47% | 536 / 538 | 11.514 / 12.462 | 0 | 0 |
| WMIX | SC | 1, 2 | 190,6 / 191,7 | 87,0 / 88,3 | 71% / 72% | 1.287 / 1.325 | 2.061 / 1.934 | 0 | 0 |
| W5 | RGW | 1 | 106,9 | 59,4 | 49% | 478 | 13.667 | 0 | 0 |
| W5 | SC | 1 | 196,5 | 109,4 | **90%** | 1.294 | 1.680 | 0 | 0 |
| W30 | RGW | 1 | 15,3 | 50,7 | 42% | 6.951 | 64.125 | 0 | 0 |
| W30 | SC | 1 | 26,1 | 86,9 | 71% | 9.294 | 12.650 | 0 | 0 |

Trung vị theo tải (con số quan trọng nhất của vòng):

| Tải | SC MiB/s (% trần 16 MiB) | RGW MiB/s (% trần) | SC so RGW: object/s, p99 |
| --- | --- | --- | --- |
| W2 | 105,0 (**86%**) | 48,3 (40%) | gấp 2,18; p99 765 so 6.494 ms (-88%) |
| W5 | 109,4 (**90%**) | 59,4 (49%) | gấp 1,84; 1.680 so 13.667 (-88%) |
| W30 | 86,9 (71%) | 50,7 (42%) | gấp 1,71; 12.650 so 64.125 (-80%) |
| WMIX | 87,6 (72%) | 57,8 (47%) | gấp 1,50; 1.998 so 11.988 (-83%) |

Kết luận: ở bão hoà, **gateway đạt 71-90% trần HDD của cụm (W2 86%, W5 90%), RGW chỉ 40-49%**. Phần còn thiếu tới trần (10-29%) chưa tách nguyên nhân; suy đoán: ghi index/omap và đọc-rồi-ghi nhỏ trên HDD, và với W30/WMIX hàng đợi 256 kết nối trên object 3-4 MiB (p50 9 s ở W30). So số cũ: SC W2 546 -> 472 object/s (p99 1.332 -> 765 ms) và WMIX 217 -> 191 do số r9 còn pha nạp bộ đệm (ô 60 s không warmup); W5/W30 SC trước đây là cấu hình vòng 8 (183 / 28,0) nên số mới (196,5 / 26,1) là số đầu tiên của cấu hình cuối. RGW giống r8 (219 / 111 / 16,4 / 122 so 217 / 107 / 15,3 / 127).

### 23.4 P1 cửa sổ dài hơn (64 kết nối, W2; 64 s, warmup 20 s, đo 44 s)

Ô bị rút từ 80-100 s xuống 64 s vì đĩa (23.1). Thứ tự SC, RGW, SC. `r11-p1-summary.txt`.

| Ô | object/s | MiB/s (% trần) | p50 | p90 | p99 (44 s) | p99 mỗi 10 s (cửa sổ đầu 0-10 s và 10-20 s là warmup; cuối chỉ 4 s) |
| --- | --- | --- | --- | --- | --- | --- |
| SC lần 1 | 434,8 | 96,9 (79%) | 136 | 192 | **322** | 586 238 172 182 269 364 361 |
| RGW | 222,9 | 49,6 (41%) | 286 | 375 | 477 | 508 467 472 494 438 497 513 |
| SC lần 2 | 495,2 | 110,2 (90%) | 126 | 162 | **208** | 685 167 218 204 174 214 149 |

p99 bền **không giữ ổn định**: lần 2 ngang ô 40 s vòng 10 (215 ms; -56% so RGW), nhưng lần 1 có hai cửa sổ cuối 364 và 361 ms (p99 cả ô 322, -33% so RGW) cùng object/s thấp hơn 12%. Với 2 lần SC trung vị p99 265 ms (-44% so RGW, ngang ngưỡng 50% ở một nửa số lần), object/s gấp 2,1 lần RGW. Kết luận thận trọng: ở cửa sổ 44 s p99 W2 của SC trong khoảng 208-322 ms, không phải một con số 215; ô 40 s của vòng 10 (x3: 215/215/218) có thể hơi lạc quan. Cửa sổ 100 s vẫn chưa đo được (đĩa). Chỉ một lần RGW.

### 23.5 Đo lại cùng phiên các ô còn dùng số cũ

**P4 (nhịp cố định 80% công suất RGW, 256 kết nối, 120 s; 4 ô; nhịp 149,96 và 83,56 object/s)**

| Tải | Hệ | object/s | p50 | p99 |
| --- | --- | --- | --- | --- |
| W2 | SC | 150,0 | 12 | **18** |
| W2 | RGW | 149,8 | 197 | 303 |
| WMIX | SC | 83,6 | 14 | **66** |
| WMIX | RGW | 83,5 | 201 | 485 |

p99 thấp hơn RGW 94% (W2) và 86% (WMIX), trùng số cũ (SC 18 và 64 / RGW 307 và 492 của r9/r7), 0 lỗi, 0 lần 503. Mỗi ô một lần, 2 phút (không phải 5-10).

**G2 W2 (PUT 80% + 10% GET, nhịp tổng 166,6 object/s, nạp 10.000 object trước, 120 s, x1)**

| Hệ | PUT object/s | PUT p99 | GET n | GET p50 | GET p95 | GET p99 |
| --- | --- | --- | --- | --- | --- | --- |
| SC | 150,3 | 17,3 | 1.957 | 24,2 | 46,0 | **62,1** |
| RGW | 150,1 | 499,5 | 1.959 | 25,9 | 55,9 | 107,3 |

GET p99 của SC 62 ms khớp số cũ (63-65). Lần này RGW 107 ms cao hơn số cũ (69-71 ms); với một lần 2 phút (~1.960 GET, p99 là mẫu thứ ~20) không loại được nhiễu, nên **chỉ kết luận GET p99 của SC không tệ hơn RGW**, không khẳng định -42%.

**L2 W2 (SC; PUT nhịp 80% = 150 object/s, 100 s, một đợt hết hạn lúc 40 s, 6.897 object / 1,5 GiB = 110 blob)**: job hết hạn 729 ms (xoá 110 blob + 200 object index, còn lại 0). PUT p99 theo cửa sổ 30 s: 0-30 s 21 ms, 30-60 s (chứa đợt xoá) 18 ms, 60-90 s 17 ms, 90-100 s 17 ms; cả ô 19 ms, p50 12 ms, 0 lỗi, 0 lần 503. PUT p99 không tăng lúc xoá (lượng dữ liệu nhỏ nên "trong" chỉ ~1,4 s; số r8 với 6 GiB: -6%). RGW không đo lại (không yêu cầu; số r8 +4%).

### 23.6 Thử lỗi với tải bão hoà dài hơn (256 kết nối, không giới hạn nhịp; `bench/r11-faults.sh`, x1 mỗi kịch bản)

| Kịch bản | Tải | key nhận 200 | GET lại | object `wal.*` mồ côi (sau tắt êm 3 gateway) | PG / OSD |
| --- | --- | --- | --- | --- | --- |
| SIGKILL gateway 2 lúc 15 s | 53 s (kéo dài 63,8 s), PUT p50 525 / p99 1.357 ms, 177 yêu cầu lỗi phía client lúc kill (không có key nào được ack) | 31.151 | 31.151 đúng, 0 mất, 0 sai | **0** (32 object `wal.*` của blob đang mở trước khi tắt êm) | 306 active+clean, 9/9 |
| SIGSTOP gateway 2 trong 90 s (> `lock_ttl` 30 s) từ 15 s | 51 s (kéo dài 60,5 s), PUT p50 390 / p99 1.115 ms, 86 yêu cầu lỗi | 31.877 | 31.877 đúng, 0 mất, 0 sai | **0** (39 `wal.*` của blob đang mở) | 306 active+clean, 9/9 |

Tải gấp ~2,4 lần thời gian vòng 10 (22 s), nhưng vẫn ngắn hơn plan; x1 mỗi kịch bản; không thử OSD (không yêu cầu).

### 23.7 BẢNG NGHIỆM THU CUỐI cập nhật (cấu hình duy nhất = SC; nguồn từng số)

C1: object/s cao hơn RGW **và** p99 thấp hơn RGW >= 50%, 0 lỗi, 0 503.

| Ô | Kết quả (gateway so với RGW cùng phiên) | Nguồn | Đạt |
| --- | --- | --- | --- |
| **Trần cụm** | 16 MiB ~122 MiB/s logic (365 MB/s vật lý); 4 MiB ~67 | **r11** rados bench | -- |
| P2 W2 (256 kết nối, bền) | 472 / 217 object/s (86% / 40% trần); p99 765 / 6.494 ms (-88%) | **r11**, x2 cùng phiên | **Đạt** |
| P2 W5 | 196,5 / 106,9 (90% / 49%); 1.680 / 13.667 (-88%) | **r11**, x1 | **Đạt** |
| P2 W30 | 26,1 / 15,3 (71% / 42%); 12.650 / 64.125 (-80%) | **r11**, x1 | **Đạt** |
| P2 WMIX | 191 / 127 (72% / 47%); 1.998 / 11.988 (-83%) | **r11**, x2 | **Đạt** |
| P1 W2 (44 s bền) | SC 435 và 495, p99 322 và 208 so RGW 223, 477 (-33%, -56%) | **r11** x2 SC, x1 RGW, 64 s | Đạt về object/s (gấp 2,0-2,2); p99 -50% chỉ ở 1/2 lần |
| P1 W2 (40 s, vòng 10) | 430 / 222; p99 215 / 487 (-56%), x3 | r10 | Đạt (lạc quan hơn r11, xem 23.4) |
| P1 W5, W30, WMIX | 179 / 111 (564 / 1.720, -67%); 28,6 / 16,0 (2.948 / 17.997, -84%); 204 / 127 (642 / 1.353, -53%) | r10 | Đạt |
| P3 (50%) cả bốn tải | p99 18 / 25 / 76 / 66 ms; RGW W2/WMIX 241 / 306 | r10 | Đạt |
| P4 (80%) W2 | SC 18 / RGW 303 ms (-94%) | **r11**, 2 phút | **Đạt** |
| P4 WMIX | 66 / 485 ms (-86%) | **r11**, 2 phút | **Đạt** |
| P4 W5, W30 | p99 25 và 77 ms (SC); RGW r8 301, 373 | r10 (SC), RGW cũ r8 | Đạt (so số cũ) |
| G1 W2 / W5 / W30 | p99 152-158 / 286-321 / 1.548-2.392 so RGW 328-354 / 647-696 / 1.646-3.160 | r10 x2 | Đạt (W30 mẫu nhỏ) |
| G2 W2 | GET p99 62 / 107 ms; PUT p99 17 / 500 | **r11**, 2 phút, x1 | Đạt (GET: không tệ hơn; cỡ chênh chưa chắc) |
| G2 WMIX | GET p99 149 và 121 so RGW 193 ms | **số cũ r7** | Đạt theo số cũ |
| L1 W2 / WMIX | 16 / 10 lần nhanh hơn RGW (allocated thật) | r10, x1, 1,5 GiB | Đạt |
| L2 W2 | PUT p99 21 / 18 / 17 / 17 ms (trước / trong / sau); job 0,73 s | **r11**, SC, 1,5 GiB (RGW r8: +4%) | Đạt |
| L2 WMIX | PUT p99 +2% khi xoá | **số cũ r8** | Đạt theo số cũ |
| Thử lỗi | SIGKILL x1, SIGSTOP 90 s x1 tải 51-53 s: 0 mất, 0 sai, 0 mồ côi (r11); OSD SSD/HDD 30 s, x2 SIGKILL/SIGSTOP tải 22 s (r10) | r10, **r11** | Đạt |
| Lỗi / 503 | 0 / 0 ở mọi ô đo r11 (không tính thử lỗi) | r11 | Đạt |

### 23.8 Giới hạn, sự cố, mức đĩa

- **Đã đo lại ở r11**: P2 bền (W2 x2, WMIX x2, W5 x1, W30 x1), P1 W2 64 s (SC x2, RGW x1), P4 W2/WMIX, G2 W2, L2 W2 SC, SIGKILL x1, SIGSTOP x1. **Còn số cũ**: P1 W5/W30/WMIX (r10, 40 s), P3 (r10), P4 W5/W30 (r10, RGW r8), G1 (r10), G2 WMIX (r7), L2 WMIX (r8), L1 (r10 x1), thử lỗi OSD (r10).
- **Ô rút ngắn vì đĩa**: P1 (64 s thay vì 80-100 s); L2 100 s / 1,5 GiB thay vì 6 GiB; thử lỗi tải 51-53 s (đề bài 45-60 s, đạt). **Ô bỏ**: không có (hai ô trần t64 và RGW L2 không thuộc yêu cầu bắt buộc).
- **Trần là của một loại ghi**: `rados bench` ghi object mới theo cỡ cố định, không gồm đọc, index hay WAL; "% trần" là tỉ số payload logic so với trần HDD đó, không phải hiệu suất đĩa theo byte vật lý của gateway (gateway ghi thêm WAL SSD và index). Trần 4 MiB thấp hơn gateway (không phải lỗi đo: object 4 MiB đơn lẻ trả trễ mỗi object).
- **Mức đĩa thấp nhất 41 GB** (P1 SC lần 3, ước lượng ghi thấp 1 GB so với thực tế nên dưới lề 42 GB, trên sàn 40 GB); 42 GB ở SIGKILL; 44-46 GB ở các ô P2 W2/W30, G2. Nền sau thu hồi 62-69 GB, không bao giờ dưới 55 GB. Watchdog không phải dừng ô nào.
- **Sự cố**: (1) lần chạy chuỗi đầu bỏ cả ba ô P1 do ước lượng ghi quá cao, đã dừng chuỗi (pid của mình) khi p4 mới vào cổng nhiễu, chưa có ô nào chạy; không mất dữ liệu. (2) Mỗi ô tốn 5-7 phút vì thu hồi sau ô (~2 phút), nên tổng thời gian ~2 giờ 50 phút. Không đụng container khác, không xoá bucket nào ngoài dữ liệu thử của chính bộ khung (`purge_all` chỉ xoá bucket `obj-*` và `rgw-obj-*` đã dùng ở các vòng trước).
