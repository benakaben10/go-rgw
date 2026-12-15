# Báo cáo: benchmark packgw và RGW trên cụm dev giả lập cụm prod

Ngày đo: 2026-12-15. Cụm: dev 1 máy, `CLUSTER_PROFILE=prodlike` (`dev/cluster/disks.sh`, `dev/cluster/start.sh`).
Số liệu thô: `bench/results/prodlike-*`, bảng tổng hợp sinh tự động: `bench/results/prodlike-summary.txt` (`python3 bench/prodlike-summary.py`).
Chạy lại toàn bộ: `bench/run-prodlike-all.sh` (từng bước: `bench/run-prodlike-all.sh m4put getcold ...`).

## 1. Mục tiêu

Các số đo trước đây (`docs/RESULTS.md`) dùng cụm dev với HDD giả lập "nhanh" (trễ đọc 4 ms, ghi 1 ms), DB/WAL của OSD HDD trên NVMe riêng,
failure domain `osd` và cấu hình RGW mặc định. Cụm prod khác ở những điểm ảnh hưởng trực tiếp tới kết quả: DB/WAL nằm ngay trên HDD,
failure domain `host`, pool dữ liệu RGW là replica 3, và RGW chạy cấu hình riêng (257 shard index, ...). Mục tiêu:

1. Dựng lại cụm dev cho giống prod nhất có thể trên một máy, có thể tái lập bằng script.
2. Chạy lại mọi kịch bản (PUT, GET nguội, tải trộn 90/10, hết hạn, số object/omap) để so packgw với RGW trên cụm giống prod.
3. Thêm kịch bản tải camera thực tế: object 2–4 MB, mỗi camera một object mỗi 30 s.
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
| Gateway, EC 4+2 **stripe 4 KiB** (`pack.data.ec42`, bucket `cam-45d-trust`) | 1 | 223 | 289 ms | 399 ms | 160 | 2,5 |

RGW với 11 shard chỉ đạt 119 object/s, gần đúng số của cụm cũ (112): **chênh lệch RGW giữa cụm cũ và mới chủ yếu do 257 shard index của prod.**

### 4.2 GET nguội (xem lại video cũ)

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
| Đã đo trên | bucket `cam-45d-su`: 248.397 object (200.000 bằng `tools/packbench` + phần còn lại từ bài trộn) | `rgw-r3`: 27.978 object; `rgw-ec`: 47.554 object |
| Object RADOS dữ liệu | 473 blob (≤ 64 MiB) | 1 object RADOS cho mỗi object S3 (≤ 4 MiB head) |
| Object RADOS index | 1.000 (số cố định, không tăng theo số object) | 257 shard |
| omap index (một bản sao, logic) | 22,8 MiB, **96 B/entry** | **330 B/entry** (khoá 40 B) |
| **Quy ra 1 triệu object** | ~1.900 blob + 1.000 index ≈ **2.900 object RADOS**; omap **~92 MiB** | **1.000.000 object RADOS** + 257 shard; omap **~315 MiB** |
| Quy ra 10 triệu object | ~20.000 object RADOS; omap ~0,9 GiB | 10 triệu object RADOS; omap ~3,1 GiB (~39.000 entry mỗi shard) |

- Số blob quy ra dùng tỉ lệ đo được: byte blob / byte dữ liệu = 1,147 (căn lề 256 KiB trên su64, `packbench` quét 353 blob, CRC sai 0).
- Lần ghi 200.000 object của `packbench` (1 tiến trình, 64 đồng thời): 220 object/s, p99 399 ms; 2,49 IO ghi HDD và ~180 KiB ghi HDD mỗi object (khớp 4.1).
- Số omap là logic (một bản sao); pool index replica 3 nên dung lượng thực ×3, cộng chi phí RocksDB.

## 5. Tải camera thực tế (2–4 MB / 30 s)

Người dùng cho biết mỗi camera ghi **một object 2–4 MB mỗi 30 giây** (~0,1 MB/s mỗi camera), không phải 100 KB. Các kịch bản 100 KB ở trên giữ lại để so sánh.

### 5.1 Giới hạn kích thước object của packgw

`limits.max_object_size` mặc định là 4 MiB (4.194.304 byte); PUT lớn hơn bị trả **400 `EntityTooLarge`** (đã thử: object 9 MB bị từ chối, 5 MB được nhận sau khi nâng).
Object camera tới 4 MB (4.000.000 byte) vừa lọt dưới 4 MiB nhưng không có dư; đã nâng lên **8 MiB** trong `deploy/dev/packgw.yaml` và `deploy/test/packgw.yaml`,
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

Quy đổi thô (tuyến tính, write cache tắt, chưa tính mạng/RGW/scrub): 6 HDD giả lập chịu được ~102 MB/s ≈ **1.000 camera** (0,1 MB/s) trên gateway EC 4+2,
~42 MB/s ≈ **420 camera** trên RGW replica 3 (pool của prod). 360 HDD ở prod là ×60 nếu tải trải đều; đây chỉ là ước lượng bậc độ lớn, phải đo lại trên prod (10).

### 5.4 Hết hạn với object 3 MB

Số lượng nhỏ cho vừa đĩa: gateway 5.000 × 3 MB (EC 4+2 su64, `tools/expirybench`), RGW 5.063 × 3 MB (replica 3, lifecycle prod).

| | Gateway (job hết hạn) | RGW lifecycle, replica 3 |
| --- | --- | --- |
| Object RADOS phải xoá | 440 (240 blob 64 MiB + 200 object index) | 5.063 (object 3 MB nằm trọn trong head 4 MiB) |
| Thời gian | **1,74 s** | **86 s** (~59 object/s, ~176 MB/s dữ liệu) |
| IO ghi HDD trong lúc xoá | (gộp với lúc ghi, không tách được) | 12.704 |

Với object lớn khoảng cách nhỏ lại (~50 lần thay vì ~650 lần) vì RGW chỉ phải xoá 1 object RADOS cho mỗi 3 MB. Quy ra một ngày camera:
mỗi camera 2.880 object/ngày (1 object/30 s). Với 1.000 camera = 2,88 triệu object/ngày; ở tốc độ đo được (~60–80 object/s cho một bucket),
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
còn **replica 3 GET**, **hết hạn** và **số object/omap** vẫn nghiêng hẳn về gateway. Với tải camera thật (2–4 MB) gateway và RGW ghi ngang nhau.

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
Quy ra prod: mỗi ngày camera tạo N object, lifecycle RGW phải làm N lần xoá như vậy mỗi ngày, cùng lúc với tải ghi.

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

1. **Pool dữ liệu của packgw cho tải camera thật (2–4 MB/object): EC 4+2, `stripe_unit` 64 KiB.** Với object lớn, EC 4+2 ghi được gấp ~2,2 lần replica 3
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
5. **packgw**: `limits.max_object_size: 8388608` (8 MiB). Mặc định 4 MiB (4.194.304 B) sẽ trả 400 `EntityTooLarge` cho object > 4 MiB, tức camera ghi 4–4,2 MB bị từ chối;
   đã đổi trong `deploy/dev/packgw.yaml` và `deploy/test/packgw.yaml`. Giữ `max_inflight_puts: 64`: bộ nhớ đệm PUT tối đa ~64 × 8 MiB = 512 MiB mỗi instance
   (HAProxy `maxconn 64` mỗi server khớp với giá trị này). Số instance không phải nút thắt trên cụm này (thông lượng do HDD quyết định).
6. **RGW**: cấu hình prod (257 shard index, `rgw_lc_max_wp_worker` 64) làm RGW tốt hơn đáng kể so với mặc định; giữ nguyên.

## 10. Bước tiếp theo: đo trên prod bằng pool riêng

1. Kiểm trạng thái write cache của HDD prod (`sdparm --get=WCE /dev/sdX` hoặc `smartctl -g wcache`): quyết định số ghi ở đây là cận dưới hay gần đúng.
2. Tạo pool riêng bằng `deploy/test/ceph-setup.sh` (EC 4+2 su64 trên hdd, index 32 PG trên ssd), chạy một packgw thử sau HAProxy (`docs/DEPLOY.md`), bucket thử riêng cho RGW (placement replica 3 như prod).
3. Chạy tải thấp rồi tăng dần, theo dõi `ceph -s`, `ceph osd perf`: `rgwbench` object 2–4 MB, rate cố định theo số camera thật (mỗi camera 1 object/30 s), 10–30 phút; so p99 và commit latency với các bảng trên.
4. Đo hết hạn trên prod bằng bucket thử nhỏ (vài nghìn object) với lifecycle thật của RGW và job của packgw (`retention_days` nhỏ trong `deploy/test/packgw.yaml`).
5. Không chạy benchmark ghi vào pool/bucket đang phục vụ; xoá dữ liệu thử khi xong.
