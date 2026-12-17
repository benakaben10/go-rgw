# Báo cáo: benchmark packgw và RGW trên cụm dev giả lập cụm prod

Ngày đo: 2026-12-15. Cụm: dev 1 máy, `CLUSTER_PROFILE=prodlike` (`dev/cluster/disks.sh`, `dev/cluster/start.sh`).
Số liệu thô: `bench/results/prodlike-*`, bảng tổng hợp sinh tự động: `bench/results/prodlike-summary.txt` (`python3 bench/prodlike-summary.py`).
Chạy lại toàn bộ: `bench/run-prodlike-all.sh` (từng bước: `bench/run-prodlike-all.sh m4put getcold ...`).
Bổ sung 2026-12-16: clip 2 s, 5 s, 30 s trên replica 3 (mục 11); sau quyết định chỉ dùng replica 3 (`docs/DESIGN-rep3.md`), mục 11 thay cho các khuyến nghị EC ở mục 9.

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

## 11. Clip 2 s, 5 s, 30 s trên replica 3

Ngày đo: 2026-12-16. Người dùng đã chốt **chỉ dùng replica 3** (`docs/DESIGN-rep3.md`) và muốn tối ưu cho camera cắt clip 2 s, 5 s và 30 s.
Cùng bitrate (~0,1 MB/s mỗi camera) nên kích thước object là 130–270 KB (2 s), 330–670 KB (5 s), 2–4 MB (30 s). Mục này chỉ đo replica 3, không đo EC.
Số thô: `bench/results/prodlike-clips*.jsonl`, bảng đầy đủ từng lần chạy: `bench/results/prodlike-clips-summary.txt`
(`python3 bench/prodlike-clips-summary.py`). Chạy lại: `bench/run-prodlike-clips.sh` (các bước và biến ghi ở đầu script).

### 11.1 Phương pháp

- Cụm như mục 2 (không đổi BlueStore/OSD, không dựng lại cụm). Bucket packgw mới trên `pack.data.rep3`: `clip-2s-r3`, `clip-5s-r3`, `clip-30s-r3` (blob 16 MiB),
  `clip-30s-r3b64` (blob 64 MiB); bucket RGW placement `rep3`: `rgw-clip-2s-r3`, `rgw-clip-5s-r3`, `rgw-clip-30s-r3` (257 shard index như prod).
- Gateway: image build lại từ code có bộ đệm PUT theo lớp kích thước (`c57aab4`); `limits.max_inflight_puts: 1024`, `max_inflight_bytes: 1 GiB`;
  HAProxy dev `maxconn 1024` mỗi server (trước: 64) để 256 kết nối tới được gateway. Mặc định 3 gateway sau HAProxy.
- Client: `tools/s3bench` (thêm `-maxsize`: kích thước ngẫu nhiên đều trong khoảng; `-rate`: nhịp cố định; đếm riêng lỗi 503). Mỗi lần PUT 60 s.
  Số 503 lấy ở cả hai phía: client và `packgw_requests_total{code="503"}` của từng instance. RSS lấy mẫu `VmRSS` của từng tiến trình packgw mỗi 2 s.
- Các cột HDD/OSD như mục 3 (`measure` của `bench/prodlike-lib.sh`). "Object/append" = số PUT thành công chia số lần append RADOS của gateway (cỡ lô thực tế).
- GET nguội: xoá cache mọi OSD, mỗi key đọc một lần, 32 đồng thời, 3 gateway; 5.000 key (2 s), 3.000 key (5 s), 1.000 key (30 s); 3 lần xen kẽ.
- Tải cố định: `s3bench -rate`, 10 lần 60 s liên tiếp (mỗi phút một dòng kết quả). Mỗi request có một ô thời gian `bắt đầu + i/rate`; chậm hơn lịch thì gửi ngay,
  tối đa 256 request cùng lúc (64 với clip 30 s). Khi chưa chạm trần này thì đây là tải mở (nhịp không phụ thuộc độ trễ). Độ trễ tính từ lúc gửi.
- Thứ tự đo và phiên bản code: 11.2, 11.3, 11.6 đo **trước** khi merge `write-lc-opt` (làn ghi chọn xoay vòng); 11.4, 11.5, 11.7 đo **sau** khi merge (`c31c8a3`: chọn làn ít việc nhất, job hết hạn mỗi giờ).
- Dữ liệu được xoá sau mỗi nhóm lần chạy; khi máy còn dưới ngưỡng thì chạy `bench/prodlike-reclaim.sh` (khởi động lại lần lượt 6 OSD HDD), nên một số lần đo bắt đầu với cache OSD nguội.

### 11.2 PUT, 60 s, 3 gateway (trước khi merge `write-lc-opt`, 4 làn)

Mỗi ô là trung bình 2 lần (từng lần trong ngoặc). Mọi lần chạy: **0 lỗi, 0 lần 503**. "batch" = `blob.batch_bytes`.

| Clip | c | Target | object/s | MB/s | p50 | p99 | IO ghi HDD / object | Object/append |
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

- **Clip 2 s**: ở c=64 RGW nhanh hơn gateway ~18% (201 so với 170 object/s) và p99 thấp hơn; số lần ghi HDD mỗi object gần như nhau (4,8 so với 4,5):
  64 PUT chia cho 12 làn (3 gateway × 4 làn) chỉ gom được 2,7 object mỗi lần append. Ở c=256 gateway vượt RGW: +14% (batch 1 MiB) tới +30% (batch 4 MiB),
  p99 thấp hơn 1,8–2,5 lần, và với batch 4 MiB chỉ 2,44 lần ghi HDD mỗi object so với 4,29.
- **Clip 5 s**: gateway ≈ RGW về thông lượng (−8% tới +7%), p99 thấp hơn RGW ở cả hai mức (906–943 ms so với 1.160 ms; 3,5–4,3 s so với 7,9 s).
  Batch 4 MiB chỉ có tác dụng ở c=256 (8 object mỗi append, 5,17 lần ghi HDD so với 7,04).
- **Clip 30 s**: gateway ≈ RGW (55–57 MB/s, mỗi object một lần append), như mục 5.2. Cả hai đã quá tải ở c=64 (p99 7–12 s); c=256 chỉ làm hàng đợi dài thêm.
  p99 của gateway thấp hơn RGW 40–60% nhưng p50 cao hơn 2–3 lần (gateway chia đều thời gian chờ, RGW có đuôi dài).
- **Blob 64 MiB so với 16 MiB (clip 30 s)**: PUT không khác trong sai số (55,2 so với 56,9 MB/s ở c=64).
- Sai số giữa hai lần của cùng một ô lên tới 10–25% với clip 2 s (lần 1 chạy ngay sau khi thu hồi đĩa, lần 2 thì không), nên chênh lệch dưới ~15% giữa các cấu hình không có ý nghĩa.

### 11.3 GET nguội (3 gateway, 32 đồng thời, trung bình 3 lần)

| Clip | Target | object/s | MB/s | p50 | p99 (từng lần) | IO đọc HDD / GET |
| --- | --- | --- | --- | --- | --- | --- |
| 2 s | packgw, blob 16 MiB | **408** | 82 | 54 ms | **282 ms** (337, 256, 253) | 2,01 |
| 2 s | RGW rep3 | 338 | 68 | 37 ms | 356 ms (337, 369, 363) | 1,78 |
| 5 s | packgw, blob 16 MiB | **248** | 124 | 81 ms | **525 ms** (561, 512, 501) | 3,16 |
| 5 s | RGW rep3 | 194 | 97 | 42 ms | 693 ms (573, 720, 787) | 2,92 |
| 30 s | packgw, blob 16 MiB | **63,5** | 191 | 344 ms | **1.708 ms** (1.639, 1.542, 1.943) | 11,3 |
| 30 s | packgw, blob 64 MiB | 59,1 | 179 | 332 ms | 2.236 ms (2.384, 1.671, 2.654) | 12,0 |
| 30 s | RGW rep3 | 58,2 | 177 | 231 ms | 2.406 ms (2.263, 2.133, 2.820) | 10,5 |

- Gateway với blob 16 MiB cho p99 thấp hơn RGW ở cả ba cỡ: **−21% (2 s), −24% (5 s), −29% (30 s)**, thông lượng +21%, +28%, +9%. p50 của gateway cao hơn (thêm một lần đọc index trên SSD).
- **Blob 64 MiB cho clip 30 s kém blob 16 MiB**: p99 2.236 ms so với 1.708 ms (+31%), thông lượng −7%, gần bằng RGW. Blob nhỏ trải tải đọc đều hơn trên các OSD (như đã thấy với object 100 KB).

### 11.4 Tải cố định 10 phút của packgw rep3 (sau khi merge, 3 gateway, 4 làn, batch 4 MiB)

Mức 100% lấy từ thông lượng lớn nhất đo ở 11.2 và 11.5: 300 object/s (clip 2 s), 130 object/s (clip 5 s), 19,5 object/s (clip 30 s). Mỗi ô 1 lần 10 phút; p50/p99 là khoảng min–max của 10 phút.

| Clip, mức | Nhịp đặt | Đạt | MB/s | p50 từng phút | p99 từng phút | Phút 1 → phút 10 (p99) | IO ghi HDD / object | Object/append | commit `ceph osd perf` (TB / p95 / max) | Lỗi / 503 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 s, 50% | 150 /s | 149,2–149,3 | 29,8 | 363–379 ms | 513–537 ms | 537 → 520 ms | 5,34 | 2,3 | 155 / 167 / 179 ms | 0 / 0 |
| 2 s, 80% | 240 /s | 238,2–238,7 | 47,6 | 445–480 ms | 665–817 ms | 783 → 690 ms | 3,35 | 4,6 | 185 / 204 / 256 ms | 0 / 0 |
| 5 s, 50% | 65 /s | 64,6–64,8 | 32,3 | 327–374 ms | 498–836 ms | 565 → 560 ms | 12,13 | 1,0 | 158 / 172 / 206 ms | 0 / 0 |
| 5 s, 80% | 104 /s | 103,1–103,5 | 51,6 | 459–578 ms | 725–2.072 ms | 2.072 → 725 ms | 7,66 | 2,2 | 191 / 220 / 434 ms | 0 / 0 |
| 30 s, 50% | 9,75 /s | 9,72–9,73 | 29,1 | 232–265 ms | 323–364 ms | 364 → 329 ms | 36,3 | 1,0 | 139 / 152 / 167 ms | 0 / 0 |
| 30 s, 80% | 15,6 /s | 15,4–15,6 | 46,5 | 316–374 ms | 617–1.654 ms | 1.128 → 1.052 ms | 35,4 | 1,0 | 187 / 242 / 428 ms | 0 / 0 |

- **Cả sáu lần theo kịp nhịp đặt suốt 10 phút, không lỗi, không 503, không có backlog tăng dần** (object/s phẳng, p50 không tăng theo thời gian).
- Ở 50%, p99 phẳng với cả ba cỡ (dao động ≤ ±7%, riêng clip 5 s có một phút 836 ms). Ở 80%, p99 của clip 2 s vẫn phẳng (665–817 ms);
  clip 5 s và 30 s có đỉnh rời rạc (2.072 ms ở phút đầu của clip 5 s, 1.654 ms ở phút 3 của clip 30 s) nhưng không tăng dần.
- So với RGW rep3 ở mục 5.3 (clip 30 s, đo hôm trước): RGW 50% p99 260–858 ms, 80% p99 383–1.558 ms; gateway 323–364 ms và 617–1.654 ms. Ở 50% gateway phẳng hơn; ở 80% tương đương.
  Tải cố định của RGW với clip 2 s và 5 s **chưa đo**.
- **Ở tải vừa, gateway gom được ít**: 50% clip 5 s mỗi object là một lần append riêng và tốn **12,1 lần ghi HDD mỗi object** (RGW ở vòng kín c=64: 6,7);
  50% clip 2 s gom 2,3 object, 5,3 lần ghi (RGW: 4,5). Chỉ khi tải cao (80% clip 2 s: 4,6 object, 3,35 lần ghi) gateway mới ghi ít hơn RGW.
  Lợi thế "ít lần ghi HDD" của gateway với clip nhỏ vì vậy chỉ có khi hàng đợi đủ dài; xem 11.5 và giới hạn ở 11.9.
- Quy đổi thô như mục 5.3 (0,1 MB/s mỗi camera, 6 HDD giả lập, write cache tắt): mức 80% tương ứng ~480 camera clip 2 s (240 object/s), ~520 camera clip 5 s, ~470 camera clip 30 s.

### 11.5 Tối ưu luồng ghi: chọn làn, số làn, cỡ lô (sau khi merge `write-lc-opt`)

Bối cảnh: mỗi instance có `blob.lanes` làn ghi cho mỗi bucket; mỗi làn append nối tiếp, mỗi lần append một lô ≤ `blob.batch_bytes`.
Với 4 làn × lô 1 MiB, **một gateway tự giới hạn ở ~130 object/s clip 2 s** dù c=64 hay c=256 (đo trước khi merge: 128 và 131 object/s; iocost busy chỉ 23–25%).

**Chọn làn ít việc nhất (`pickLane`) so với xoay vòng**, cùng 4 làn (trước → sau khi merge, object/s):

| Kịch bản | Xoay vòng (trước) | `pickLane` (sau) |
| --- | --- | --- |
| Clip 2 s, 1 gateway, c=64, batch 1 MiB | 128 (1 lần) | 132 (1 lần) |
| Clip 2 s, 1 gateway, c=256, batch 1 MiB | 131 (1 lần) | 134 (1 lần) |
| Clip 2 s, 1 gateway, c=256, batch 4 MiB | 272 (1 lần) | 278 (1 lần) |
| Clip 2 s, 3 gateway, c=64, batch 1 MiB | 170 (161, 179) | 162 (1 lần) |
| Clip 2 s, 3 gateway, c=256, batch 1 MiB | 262 (228, 296) | 275 (1 lần) |
| Clip 2 s, 3 gateway, c=256, batch 4 MiB | 299 (305, 292) | 309 (1 lần) |
| Clip 5 s, 3 gateway, c=64, batch 1 MiB | 112 (112, 111) | 111 (1 lần) |
| Clip 5 s, 3 gateway, c=256, batch 4 MiB | 130 (131, 129) | 133 (1 lần) |

Ở vòng kín, `pickLane` **không tạo khác biệt đo được** (mọi chênh lệch nằm trong sai số giữa các lần chạy): khi mọi làn đều bận thì chọn làn nào cũng phải chờ.
Clip 5 s với 1 gateway trước khi merge chưa đo.

**Quét `lanes` 4/8/16 × `batch_bytes` 1/4 MiB** (60 s, mỗi ô **1 lần**, 0 lỗi và 0 lần 503 ở mọi ô; RGW đo lại đầu mỗi nhóm):

| Clip | Gateway | c | lanes | batch MiB | object/s | p50 ms | p99 ms | IO ghi HDD / object | Object/append | RSS lớn nhất 1 instance (MiB) |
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

Clip 30 s (3 gateway, c=64, batch 1 MiB, 1 lần mỗi ô): 4 làn 18,7 object/s, p50 3.373 ms, p99 5.534 ms; 16 làn 20,4 object/s, p50 2.103 ms, p99 11.340 ms; RGW 18,0 object/s, p50 1.412 ms, p99 12.483 ms.

Nhận xét:

- **Một gateway**: 4 làn × 1 MiB là cấu hình tệ nhất (132–134 object/s clip 2 s, 58 object/s clip 5 s, tức chưa bằng nửa RGW với clip 5 s).
  Tăng lô lên 4 MiB hoặc tăng số làn đều gỡ được giới hạn này: clip 2 s c=256 đạt 219–318 object/s (RGW 243), clip 5 s đạt 89–123 object/s (RGW 121); riêng 4 làn × 4 MiB: 278 và 102–106.
- **4 làn × 4 MiB tốn ít lần ghi HDD nhất** ở mọi nhóm (2,05–4,86 với clip 2 s; 4,96–7,02 với clip 5 s) vì lô lớn nhất; 16 làn chia PUT ra nhiều lô nhỏ
  (clip 2 s, 3 gateway, c=64: 1,0 object mỗi append, 7,4 lần ghi HDD mỗi object, nhiều hơn RGW 65%).
- **Nhiều làn hơn chỉ nhanh hơn ở vài ô** (clip 2 s 3 gateway c=64: 185 so với 160 object/s; clip 5 s 1 gateway c=256: 122 so với 106) và làm p99 xấu đi ở ô khác
  (clip 5 s 3 gateway: 1.241–1.275 ms so với ~900 ms ở c=64, 5,5–8,3 s so với 3,0–3,6 s ở c=256; clip 30 s: 11,3 s so với 5,5 s).
- Thông lượng cao nhất của cụm này gần như không đổi theo cấu hình (clip 2 s ~300 object/s ≈ 60 MB/s; clip 5 s ~125–133 object/s ≈ 65 MB/s; clip 30 s ~57 MB/s): giới hạn là HDD (3 bản sao), không phải gateway, một khi lô đủ lớn.

**Tải mở ở 50% (clip 2 s, 150 object/s, 3 gateway, batch 4 MiB, 10 phút mỗi cấu hình):**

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
| Clip 2 s, c=256, batch 1 MiB | 131 | **306 MiB** | 0 | bộ đệm cũ: 256 × 8 MiB = 2.048 MiB chỉ riêng phần đệm |
| Clip 2 s, c=256, batch 4 MiB | 272 | 662 MiB | 0 | lô lớn hơn giữ thêm bản sao của lô đang ghi |
| Clip 2 s, c=64, batch 1 MiB | 128 | 295 MiB | 0 | |
| Clip 30 s, c=256, batch 1 MiB | 15,0 | **2.218 MiB** | 0 | 256 × 4 MiB = đúng 1 GiB ngân sách; p50 16,6 s (quá tải) |

- Với clip 2 s ở c=256, RSS là 306 MiB (batch 1 MiB) hoặc 662 MiB (batch 4 MiB), **thấp hơn 3–7 lần** so với 2 GiB mà cách cấp cũ cần cho riêng bộ đệm; không có 503 do hết ngân sách.
  Với 3 gateway (mỗi instance ~85 kết nối) RSS mỗi instance 182–366 MiB (clip 2 s), 285–514 MiB (clip 5 s), ~970 MiB (clip 30 s).
- **`max_inflight_bytes` không phải trần RSS.** Ngân sách chỉ tính bộ đệm body; khi ghi, gateway chép body vào bộ đệm của lô, nên lúc cao điểm RSS ≈ 2,2 lần ngân sách
  (2.218 MiB với 256 clip 30 s đồng thời trên một instance). Khi đặt giới hạn bộ nhớ cho container, tính ~2,2 × `max_inflight_bytes` + ~100 MiB.
- Không lần chạy nào trong toàn bộ mục 11 có 503, nên đường trả 503 khi vượt ngân sách chưa được kiểm trên cụm (chỉ có unit test `internal/s3api/putbuf_test.go`).

### 11.7 Hết hạn sau khi merge `write-lc-opt`

- Thay đổi: job hết hạn chạy **mỗi giờ** cho mọi bucket (trước: bucket `window: day` chạy mỗi ngày); khoảng đệm trước khi xoá blob là **min(cửa sổ, 1 giờ)** (trước: nguyên một cửa sổ).
- Kiểm tra: test tích hợp mới `TestExpiryGrace` (`internal/packstore/packstore_integration_test.go`, pool `pack.data.rep3`) với `window: day` và `window: hour`:
  chạy job ở thời điểm (kết thúc cửa sổ + thời gian lưu + 1 giờ − 1 phút) thì blob **còn**; ở đúng (kết thúc cửa sổ + thời gian lưu + 1 giờ) thì blob **bị xoá**. Cả hai đạt.
  `TestExpiry` cũ (cửa sổ giờ, chết giữa chừng rồi chạy lại) vẫn đạt mà không phải sửa.
- Hệ quả: blob của cửa sổ W bị xoá ở lần chạy đầu tiên sau (kết thúc W + N ngày + 1 giờ), tức **trong 1–2 giờ** sau (kết thúc W + N ngày). Trước đây với `window: day` là 1–2 **ngày**.
  Dữ liệu sống tối đa tính từ lúc ghi: N ngày + ~26 giờ với `window: day` (object ghi đầu ngày), N ngày + ~3 giờ với `window: hour`. GET trả 404 đúng sau N ngày như cũ.
- Ảnh hưởng lên ghi (3 gateway, 4 làn, batch 4 MiB): `tools/expirybench` ghi 5.000 × 3 MB vào `pack.data.rep3` (229 blob 64 MiB + 200 object index), rồi job xoá tất cả trong **2,16 s**.
  PUT clip 2 s (c=64, 20 s, 1 lần mỗi ô): không có job 150 object/s, p50 423 ms, p99 610 ms; job bắt đầu ~5 s sau khi PUT chạy: 160 object/s, p50 394 ms, p99 576 ms. **Không thấy ảnh hưởng.**
  Chưa đo với lượng blob lớn hơn (hàng nghìn blob) vì giới hạn đĩa.

### 11.8 Cấu hình khuyến nghị cho từng cỡ clip (replica 3)

| | Clip 2 s | Clip 5 s | Clip 30 s |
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
2. Số lần chạy ít: PUT 11.2 mỗi ô 2 lần; quét 11.5, 11.6 và tải cố định 11.4 mỗi ô **1 lần**. Sai số giữa các lần 10–25% với clip 2 s. Kết luận chỉ dựa trên chênh lệch lớn hơn mức đó hoặc lặp lại ở nhiều ô.
3. 11.2/11.3/11.6 đo trước khi merge `write-lc-opt`, 11.4/11.5/11.7 đo sau; phần so sánh `pickLane` ở 11.5 cho thấy hai phiên bản không khác nhau đo được ở vòng kín, nhưng chưa đo lại GET nguội sau merge (merge không đổi đường đọc).
4. Chưa đo: tải cố định của RGW rep3 với clip 2 s và 5 s; tải cố định với 1 gateway; `lanes` 4 so với 16 ở tải mở cho clip 5 s và 30 s; clip 5 s với 1 gateway trước khi merge; tải trộn PUT/GET cho từng cỡ clip; hết hạn với hàng nghìn blob.
5. Ở tải vừa (50%) gateway gom được ít object mỗi lần ghi (11.4). `blob.batch_wait` (mặc định 2 ms) dài hơn có thể gom tốt hơn ở tải vừa với cái giá thêm độ trễ; **chưa đo**.
6. Tải cố định giới hạn 256 (64 với clip 30 s) request cùng lúc và độ trễ tính từ lúc gửi; ở các mức đã đo trần này không bị chạm (nhịp đạt 99–100% nhịp đặt).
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
  Gateway chạy `deploy/dev/packgw.yaml` không đổi: `lanes: 4`, `batch_bytes: 4 MiB`; bucket `clip-{2s,5s,30s}-r3` trên `pack.data.rep3` với `max_blob_mib: 16`;
  bucket RGW `rgw-clip-{2s,5s,30s}-r3` với placement `rep3` (257 shard index như prod).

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
- Mỗi cỡ của WMIX (vòng kín): p99 gateway 4.417 / 4.476 / 4.034 ms (clip 2 s / 5 s / 30 s) so với RGW 11.458 / 11.463 / 11.610 ms; p50 gateway 2.253 / 1.699 / 1.526 ms so với RGW 667 / 710 / 876 ms.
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
- So với các số đo HTTP trước đây (mục 11.2: gateway 3 instance, batch 4 MiB, c=256: 299–309 object/s clip 2 s), W2 hôm nay chỉ 245 object/s (−18–21%); RGW 217 object/s (3 RGW, TLS) gần bằng 230 object/s của 1 RGW HTTP.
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
- **Không đạt**: ở nhịp cố định (P3, P4), thước đo mà plan coi là chính vì camera gửi theo nhịp, gateway có p50 và p99 **cao hơn** RGW ở cả 16 ô (8 cặp tải × mức, gồm từng cỡ trong WMIX).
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

1. Mỗi ô **1 lần** (công suất tối đa 60 s, P3/P4 10 phút); sai số giữa các lần với clip 2 s trước đây là 10–25%. Chênh lệch dưới 15% coi là ngang nhau. Kết luận chỉ dựa vào chênh lệch lớn hơn hoặc lặp lại ở nhiều ô; chênh lệch p50/p99 ở 12.4 lặp lại ở 16/16 ô và ở phép chẩn đoán 12.6.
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
Chạy script này sẽ khởi động lại `packgw` và xoá dữ liệu trong sáu bucket `clip-*-r3` và `rgw-clip-*-r3` (chỉ dev).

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
