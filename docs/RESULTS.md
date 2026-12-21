# Kết quả PoC gateway gói blob (Go) so với RGW gốc

Ngày đo: 2026-12-12. Thiết kế: `docs/DESIGN-poc-blob-ceph.md` (bản C, định dạng lưu trữ) và `docs/DESIGN-go-gateway.md` (bản Go).
Số liệu thô: `bench/results/`. Mọi số đo trên **cụm thử 1 máy dev**, không phải cụm thật; dùng để so sánh tương đối gateway với RGW trên cùng phần cứng.

## Đo lại trên cụm giả lập prod (2026-12-15)

Các số dưới đây đo trên cụm dev **cũ** (HDD giả lập 4 ms đọc / 1 ms ghi, DB/WAL trên NVMe, failure domain `osd`, RGW cấu hình mặc định).
Ngày 2026-12-15 cụm dev được dựng lại giống prod (DB/WAL trên HDD, trễ 9 ms, 165 IOPS, 266 MiB/s, 6 host ảo, failure domain `host`,
cấu hình RGW/OSD của prod) và mọi kịch bản được chạy lại, thêm tải nguá»n ghi thật 2–4 MB/30 s: **`docs/REPORT-prodlike.md`**
(số liệu `bench/results/prodlike-*`, chạy lại bằng `bench/run-prodlike-all.sh`). Kết luận thay đổi chính:

- PUT 100 KB: gateway ≈ RGW (EC: 218 so với 200 object/s; replica 3: 208 so với 235), không còn gấp 2,4–3,5 lần (phần lớn vì RGW prod dùng 257 shard index); gateway vẫn ghi ít hơn ~3 lần IO HDD mỗi object.
- GET nguội: replica 3 blob 16 MiB vẫn tốt hơn RGW (p99 −35%); EC 4+2 su64 nay **chậm hơn** RGW (p99 +72%) vì đọc nguyên stripe 256 KiB.
- Hết hạn 50.000 × 100 KB: 0,97 s so với 632 s (lifecycle prod, replica 3); object 3 MB: 1,7 s so với 86 s cho 5.000 object.
- Object 2–4 MB: gateway ≈ RGW về MB/s; EC 4+2 ghi gấp 2,1–2,7 lần replica 3; tải cố định 80% chạy 10 phút không tích hàng đợi.

## Cụm thử

| Thành phần | Cấu hình |
| --- | --- |
| Ceph | 19.2.7 (squid), 1 mon, 1 mgr, 1 RGW, trong container (`compose.yaml`, `dev/cluster/start.sh`) |
| Dữ liệu | 6 OSD trên "HDD 7200 vòng" giả lập (BlueStore mặc định; riêng một phép thử GET dùng `bluestore_max_blob_size_hdd` 524288, đã gỡ) (`dev/cluster/disks.sh`): độ trễ mỗi IO (dm-delay 4 ms đọc, 1 ms ghi) + mô hình iocost của kernel (~150 IOPS ngẫu nhiên, IO tuần tự sau khi gộp rẻ hơn, ~180 MB/s) |
| DB/WAL của OSD HDD | NVMe riêng (giống cụm thật) |
| Index | `pack.index` trên 3 OSD NVMe riêng; index/meta của RGW cũng trên NVMe |
| Pool dữ liệu | `pack.data.ec42` (EC 4+2), `pack.data.rep3`; RGW: `default.rgw.buckets.data` (EC 4+2), placement `rep3` |
| Số đo nền | `rados bench` ghi 4 MB: replica 3 ~94 MB/s, EC 4+2 ~213 MB/s; ghi 64–256 KB trên EC: ~220 IOPS |
| So sánh | 1 gateway với 1 RGW, cùng HAProxy, cùng client (AWS SDK Go v2, `tools/s3bench`) |

Mô phỏng HDD là gần đúng: không có vị trí đầu đọc, vùng trong/ngoài đĩa hay cache của ổ. Cụm 6 OSD trên một máy chỉ tương ứng khoảng 1/60 cụm thật (6 server × 60 HDD).

## Kết quả theo mốc

| Mốc | Tiêu chí | Kết quả |
| --- | --- | --- |
| M1 / G1 | 1 triệu object vào blob trên EC 4+2, căn 16 KB, đọc lại đúng crc, blob đóng ở 64 MB | **Đạt.** 1.000.000 object (1–8 KB, 1.000 nguá»n ghi) ghi trong 6 phút 35 giây; quét 76 blob: 1.000.000 bản ghi, 0 sai crc, mọi blob là bội 16 KB, blob lớn nhất 64,0 MiB; 20.000 GET ngẫu nhiên đúng nội dung. Byte blob / byte dữ liệu = 1,052 (header + key + đệm). |
| M2 / G2 | PUT trùng key bị từ chối đúng; hai tiến trình ghi song song không mất entry | **Đạt.** md5 trùng → 200, khác → 412. Hai instance cùng ghi 480 key: đúng 480 entry, đọc lại đúng, trên cả EC 4+2 và replica 3. |
| M3 / G3 | Kill ở mọi bước của PUT và của job mà không mất object đã xác nhận | **Đạt.** SIGKILL tại 4 điểm của PUT (trước/sau append, sau append trước index, sau index), mỗi điểm 3 lần: 0 object đã xác nhận bị mất, mọi PUT chưa có trả lời gửi lại đều thành công. Job hết hạn chết giữa chừng, chạy lại xoá nốt. Xoá một object index rồi `rebuild` dựng lại đủ 21/21 object. |
| G4 | Hành vi S3 giống RGW | **Đạt.** 35 trường hợp (SigV2/SigV4, header/presigned, lỗi), backend RADOS: 0 khác biệt về chấp nhận/từ chối và mã lỗi. `aws-chunked` (4 trường hợp, `tools/chunkdiff`): khác RGW đúng 1 chỗ, có chủ ý (xem dưới). |
| M4 / G5 | Benchmark so với RGW | Xem dưới. |
| M5 (bản Go) | Bucket bật gói chạy qua S3; bucket không bật gói vẫn như RGW gốc | **Đạt.** Bản Go thay filter SAL bằng HAProxy chia theo bucket (dòng đầu `DESIGN-go-gateway.md`); người dùng đã xác nhận ngày 2026-12-13 không làm filter SAL C++. Qua một endpoint: bucket nguá»n ghi PUT/GET vào gateway; bucket thường PUT/GET/LIST/multipart/DELETE và ListBuckets vào RGW, đều thành công (`bench/results/m5-routing.txt`, HAProxy ghi 2 request vào `be_packgw`, 8 vào `be_rgw`). |

## Benchmark so với RGW (M4 / G5)

### Hết hạn một ngày dữ liệu (chỉ số chính)

50.000 object 100 KB của một ngày, EC 4+2:

| | Gateway (job hết hạn) | RGW (lifecycle) |
| --- | --- | --- |
| Object RADOS phải xoá | 280 (80 blob + 200 object index) | 50.255 |
| Thời gian | **0,8 s** (1,65 s khi đang có tải GET) | **1.954 s** (32,5 phút, ~26 object/s) |
| Tỉ lệ | nhanh hơn ~2.400 lần | |

Ngưỡng "nhanh hơn ít nhất 10 lần": **đạt**. RGW xoá từng object (6 mảnh EC trên HDD mỗi object), gateway xoá blob 64 MB. Quy ra 10 triệu object: gateway ~16.000 blob + object index (obj-ngày), RGW 10 triệu object; với tốc độ đo được RGW cần ~4,5 ngày trên cụm thử, gateway vài phút.

Ảnh hưởng tới client khi job chạy: GET nguội 40 s, không job p50 97 ms / p99 1.060 ms, trong lúc job chạy p50 88 ms / p99 805 ms: **không thấy tăng** (ngưỡng ≤ 20%). Job chỉ kéo dài 1–2 s nên đây là phép đo ngắn.

### PUT object 100 KB, 64 PUT đồng thời, 60 s

| | object/s | MB/s | p50 | p99 | p99,9 |
| --- | --- | --- | --- | --- | --- |
| Gateway, EC 4+2 | **389** | 39,9 | 158 ms | 281 ms | 343 ms |
| RGW, EC 4+2 | 112 | 11,5 | 557 ms | 1.128 ms | 1.390 ms |
| Gateway, replica 3 | **313** | 32,0 | 201 ms | 324 ms | 392 ms |
| RGW, replica 3 | 130 | 13,4 | 491 ms | 886 ms | 1.020 ms |

Ngưỡng "không thấp hơn RGW": **đạt**, gấp 3,5 lần (EC) và 2,4 lần (replica 3). Lý do: gateway gom nhiều PUT vào một lần append ~1 MB, RGW ghi từng object (mỗi object một lần ghi ngẫu nhiên lên 6 hoặc 3 HDD).

### GET ngẫu nhiên nguội (xem lại object cũ)

Xoá cache mọi OSD trước mỗi lần, 5.000 key chọn ngẫu nhiên, mỗi key đọc một lần, 32 đồng thời, 3 gateway sau HAProxy.
Số dưới là trung bình 3 lần đo xen kẽ gateway/RGW.

**Cấu hình khuyến nghị** (người dùng chọn ngày 2026-12-13): bucket trên EC 4+2 dùng pool EC `stripe_unit` 64 KiB, blob 64 MiB; bucket trên replica 3 dùng blob 16 MiB (`max_blob_mib: 16`) và đọc cân bằng; **không** đổi thông số BlueStore của cụm.
Với cấu hình này GET p99: EC 4+2 **876 ms so với 976 ms của RGW (−10%)**, replica 3 **282 ms so với 378 ms (−25%)**, cả hai thấp hơn RGW ở mọi lần đo. Index không ghi tên pool (pool lấy từ cấu hình bucket), nên bucket đã có dữ liệu không đổi pool được. Trên cụm dev, bucket `obj-45d` (chỉ chứa dữ liệu benchmark) đã được xoá dữ liệu và chuyển sang `pack.data.ec42su64` ngày 2026-12-13 theo yêu cầu người dùng; các số đo `obj-45d` ở trên là của pool cũ.

Bảng dưới là các cấu hình đã đo theo thứ tự.

| Cấu hình | object/s | p50 | p90 | p99 (từng lần) | p99 so với RGW |
| --- | --- | --- | --- | --- | --- |
| Gateway EC 4+2, blob 64 MiB, BlueStore mặc định | 140 | 98 ms | 631 ms | **973 ms** (796, 1.052, 1.071) | **−3%**, dao động mạnh |
| RGW EC 4+2 (cùng đợt đo) | 200 | 79 ms | 581 ms | 1.003 ms (997, 1.047, 964) | |
| Gateway replica 3, blob 16 MiB, đọc cân bằng | 417 | 44 ms | 197 ms | **282 ms** (275, 284, 288) | **−25%** |
| RGW replica 3 | 245 | 59 ms | 319 ms | 378 ms (380, 383, 371) | |

Với pool `stripe_unit` 4 KiB mặc định, p99 trên EC 4+2 chỉ ngang RGW (trung bình −3%, một lần cao hơn); pool `stripe_unit` 64 KiB (dưới) đạt rõ. Thông lượng GET của gateway trên EC thấp hơn RGW 30% (không phải tiêu chí của thiết kế); trên replica 3 cao hơn 70%.

**Phương án pool EC `stripe_unit` 64 KiB** (chỉ đổi pool của gateway, không đụng cụm; `bench/results/ec-su64.jsonl`, `m1-ec42su64-200k.txt`):

| | object/s | p50 | p90 | p99 (từng lần) | p99 so với RGW |
| --- | --- | --- | --- | --- | --- |
| Gateway EC 4+2, `stripe_unit` 64 KiB, blob 64 MiB | 150 | 70 ms | 682 ms | **876 ms** (876, 872, 881) | **−10%**, cả 3 lần thấp hơn |
| RGW EC 4+2 (cùng đợt đo) | 200 | 80 ms | 605 ms | 976 ms (1.016, 993, 920) | |

PUT 100 KB 364 object/s (pool `stripe_unit` 4 KiB: 389). Căn lề append thành 256 KiB thay vì 16 KiB; kiểm 200.000 object 1 KB – 200 KB: 364 blob căn đúng, 0 sai crc, 5.000 GET mẫu đúng.
Cái giá: byte blob / byte dữ liệu 1,17 thay vì 1,05 (mỗi lô ~1 MB đệm tới bội 256 KiB), tức tốn thêm ~12% dung lượng EC. 4,76 IO HDD mỗi GET (pool 4 KiB: 5,48; RGW: 4,00).

Phương án không chọn: nâng `bluestore_max_blob_size_hdd` lên 512 KiB trên OSD HDD cho EC p99 931 ms (−5%, ổn định cả ba lần) và thông lượng 161 op/s (−20%); xem dưới.

Trước khi điều chỉnh (để so): EC blob 64 MiB, BlueStore mặc định: 140 op/s, p99 trung bình 973 ms (dao động 796–1.071 ms) so với RGW 1.003 ms; replica 3 blob 64 MiB: 224 op/s, p99 428 ms (+13%), thêm đọc cân bằng: 243 op/s, p99 396 ms (+6%).
Số liệu: `bench/results/m4-get-cold*.jsonl`, `r3-blob16.jsonl`, `ec-blob16.jsonl`, `ec-bluestore-blob.jsonl`.

### Tìm nguyên nhân GET

Đếm IO đọc trên 6 ổ HDD (`/sys/block/loop*/stat`) trong lúc GET:

| | IO/GET | KiB/GET | Phân bố IO theo osd.0–5 |
| --- | --- | --- | --- |
| Gateway replica 3, blob 64 MiB | 1,69 | 103 | 739 374 358 **2026** 799 858 |
| RGW replica 3 | 2,00 | 100 | 1112 554 150 1894 1518 772 |
| Gateway EC 4+2, BlueStore mặc định | **5,48** | 113 | 2970 3090 2781 2534 1769 3299 |
| Gateway EC 4+2, `bluestore_max_blob_size_hdd` 512 KiB | 4,18 | | |
| RGW EC 4+2 | 4,00 | 112 | 2606 1941 1878 1519 2137 1919 |

1. **Replica 3: tải dồn vào ít ổ.** 5.000 key ngẫu nhiên nằm trong ~30 blob 64 MiB, tức ~30 PG; ổ nóng nhất nhận 39% IO. Hai điều chỉnh:
   `rados.balance_reads` (đọc từ bất kỳ bản sao nào, chỉ cho pool replica, an toàn vì dữ liệu đã xác nhận có trên mọi bản sao) và
   `max_blob_mib: 16` cho bucket trên replica 3 (tham số mới theo bucket; dữ liệu trải trên gấp 4 số blob). PUT không đổi (307 so với 313 object/s).
   Blob 16 MiB trên EC 4+2 thì **không** giúp (p99 1.091 ms), nên EC giữ 64 MiB.
2. **EC 4+2: đọc vắt qua ranh giới khối BlueStore** (đã đo, không đưa vào cấu hình khuyến nghị theo lựa chọn của người dùng). Trên HDD, BlueStore cắt dữ liệu mỗi shard thành khối tối đa 64 KiB (`bluestore_max_blob_size_hdd`).
   Object RGW 100 KB nằm ở đầu object RADOS nên mỗi shard (25 KB) chỉ nằm trong một khối: 4 IO. Object trong blob của gateway nằm ở offset bất kỳ,
   khoảng 40% lần đọc mỗi shard vắt qua ranh giới: 5,48 IO. Nâng lên 512 KiB trên các OSD HDD: 4,18 IO, p99 thấp hơn RGW.
   Thông số chỉ áp cho dữ liệu ghi sau khi đổi. Đây là thông số của OSD, áp cho mọi pool trên OSD đó.

Ảnh hưởng của `bluestore_max_blob_size_hdd` 512 KiB lên pool khác (đo trên cụm thử, `bench/results/bluestore-impact-rgw.jsonl`):

| | 64 KiB (mặc định) | 512 KiB |
| --- | --- | --- |
| RGW EC 4+2, PUT 100 KB, 64 đồng thời | 112 object/s, p99 1.128 ms | 127 object/s, p99 885 ms |
| RGW EC 4+2, GET nguội (trung bình 3 lần) | 200 object/s, p99 999 ms | 195 object/s, p99 970 ms |
| `rados bench` ghi 4 MB, replica 3 HDD | 94 MB/s | 144 MB/s |

Không thấy ảnh hưởng xấu: PUT và ghi object lớn không chậm đi, GET của RGW ngang nhau (−3% thông lượng, nằm trong dao động giữa các lần đo).

### Các chỉ số khác

| Chỉ số | Kết quả |
| --- | --- |
| Đọc 1 giờ của 1 nguá»n ghi | Tra index 1.040 entry: **15 ms** (một lần đọc omap theo khoảng). Đọc 1.040 object 5 KB: 6,7 s với 8 đồng thời, vì dữ liệu của một nguá»n ghi nằm rải trong blob chung với 999 nguá»n ghi khác (mỗi object một lần đọc HDD). Định tuyến PUT theo nguá»n ghi (bước tối ưu sau PoC trong thiết kế) sẽ biến việc này thành vài lần đọc tuần tự. |
| Số object RADOS (đo, 10 triệu object) | `tools/packbench` ghi 10.000.000 object 512–1.536 byte, 1.000 nguá»n ghi, EC 4+2 trong 50 phút 49 giây (3.280 object/s, PUT p99 271 ms); quét 192 blob, 10.000.000 bản ghi, 0 sai crc; 20.000 GET mẫu đúng. `tools/indexsize`: **1.194 object RADOS** (192 blob + 1.000 object index + 2) cho 10 triệu object S3; RGW cần 10 triệu. Byte blob / byte dữ liệu = 1,25 (object ~1 KB: header + key chiếm phần lớn). Số blob tỉ lệ với dung lượng: với object 100 KB, 10 triệu object ≈ 15.000 blob (tính, không đo vì cần ~1 TB). `bench/results/m1-ec42-10M.txt`, `indexsize-10M.txt`. |
| Dung lượng index (đo, 10 triệu object) | Logic (cộng byte khoá + giá trị omap): 877 MiB, **87,7 MiB mỗi triệu object** mỗi bản sao, trung bình 92 B/entry (khoá 18, giá trị 74). Vật lý trên OSD NVMe: mỗi OSD tăng từ 942 MiB lên 1,6–1,7 GiB, tức **~77 MiB mỗi triệu object** mỗi bản sao (RocksDB nén). Pool index replica 3 nên nhân 3. Cột OMAP của `ceph df` chỉ cập nhật khi deep scrub, không dùng. |
| Chế độ chống ghi đè (G5) | PUT 100 KB, 64 đồng thời, 1 gateway, EC 4+2, 2 lần mỗi chế độ: `check` (đọc index trước khi ghi) 378 và 390 object/s, p99 270 và 264 ms; `trust` (bỏ bước đọc) 383 và 381 object/s, p99 271 và 265 ms. Không khác biệt vì bước đọc chạy trên NVMe, nút thắt là HDD. **Chọn `check`**: an toàn hơn (PUT trùng key khác nội dung trả 412) mà không tốn thông lượng. `bench/results/g5-dedupe.jsonl`. |
| EC 4+2 hay replica 3 | Gateway trên EC 4+2: PUT nhanh hơn replica 3 (389 so với 313 object/s), GET p99 đạt ngưỡng; cùng phần cứng chứa gấp đôi. Theo tiêu chí của thiết kế, **chọn EC 4+2**. |

### Ngưỡng deferred write của BlueStore (`bluestore_prefer_deferred_size_hdd`)

Gateway ghi mỗi mảnh EC ~256 KiB, lớn hơn ngưỡng mặc định 64 KiB nên BlueStore ghi thẳng xuống HDD; RGW ghi mảnh ~28 KiB nên đã đi deferred (WAL trên NVMe trước). Thử nâng ngưỡng lên 1 MiB (B) so với mặc định 64 KiB (A): PUT 100 KB, 64 đồng thời, 60 s, `obj-45d` (EC 4+2 su 64 KiB) và `rgw-ec`, mỗi ô 2 lần chạy xen kẽ A/B, nghỉ 30 s giữa các lần. Bộ đếm lấy từ `perf dump` của osd.0–5 và `/sys/block` của HDD/NVMe DB giả lập (`bench/run-deferred-threshold.sh`, `bench/results/deferred-threshold.txt`). Chạy xong đã trả về mặc định (`ceph config rm`).

| | object/s | p50 | p99 | Deferred (MiB) | WAL lên NVMe (MiB) | IO HDD mỗi object | Commit OSD trung bình |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Gateway, 64 KiB | **335** | **186 ms** | **303 ms** | 0 | 294 | 3,99 | 67 ms |
| Gateway, 1 MiB | 270 | 219 ms | 479 ms | 3.625 | 3.857 | 2,34 | 76 ms |
| RGW, 64 KiB | 116 | 535 ms | 1.034 ms | 1.152 | 1.345 | 5,99 | 53 ms |
| RGW, 1 MiB | 116 | 535 ms | 1.020 ms | 1.143 | 1.335 | 6,00 | 54 ms |

Kết luận: **giữ mặc định 64 KiB.** Với 1 MiB, gateway ít IO HDD hơn (2,3 thay vì 4,0 mỗi object, IO trung bình 98 KiB thay vì 58 KiB) nhưng mọi byte bị ghi hai lần (WAL NVMe gấp 13 lần), commit OSD tăng ~10 ms, thông lượng giảm ~19% và p99 tăng ~58%. RGW không đổi (đã deferred sẵn). Trên HDD giả lập, ghi tuần tự 256 KiB không phải nút thắt; trên HDD thật nên đo lại nếu HDD bị bão hoà seek, và phải tính thêm băng thông WAL NVMe (~64 MB/s trên 6 ổ DB ở đây).

## Phát hiện trong lúc làm (đã sửa)

1. **Thông lượng PUT phụ thuộc kích thước lô.** Trên HDD, pool EC chỉ làm ~220 lần ghi/s; object/s của gateway ≈ 220 × số object mỗi lô. Object nhỏ cần nhiều PUT đồng thời để lô đầy. Thêm `blob.lanes` (mặc định 4): nhiều blob mở song song cho mỗi (bucket, cửa sổ) trong một instance, định dạng không đổi (ID làn là hậu tố của ID instance).
2. **ID instance trùng khi khởi động lại nhanh.** ID cũ là `hostname-giây`; khởi động lại trong cùng một giây làm tiến trình mới ghi tiếp vào blob của tiến trình cũ với offset tính từ 0 → GET 500 (sai crc). Sửa: ID gồm nano giây + số ngẫu nhiên, và writer không bao giờ append vào blob đã tồn tại mà nó không tạo.
3. **Liệt kê omap bị cắt ở 1.024 khoá.** OSD trả tối đa `osd_max_omap_entries_per_request` khoá mỗi lần; `rebuild` và job hết hạn (bucket có hơn 1.024 nguá»n ghi mỗi ngày) chỉ thấy một phần. Sửa: lặp theo cờ "còn nữa" của OSD.
4. **Đóng kết nối RADOS khi writer còn chạy làm crash.** Gateway giờ dừng writer, ghi seq/số byte cuối vào manifest rồi mới đóng.
5. **Thêm vào thiết kế:** manifest có thêm khoá `d/<ngày>` cho mỗi ngày có object index, để job hết hạn biết ngày nào cần xoá mà không phải liệt kê cả pool.

## aws-chunked

SDK AWS mới gửi PUT qua HTTPS dạng `aws-chunked` (checksum CRC ở trailer). Gateway giờ hỗ trợ cả ba dạng HMAC:
`STREAMING-UNSIGNED-PAYLOAD-TRAILER`, `STREAMING-AWS4-HMAC-SHA256-PAYLOAD` và `...-PAYLOAD-TRAILER`; kiểm chữ ký từng chunk và trailer,
kiểm checksum `x-amz-checksum-*` (CRC32, CRC32C, CRC64NVME, SHA1, SHA256) ở trailer hoặc header. SigV4a (ECDSA) trả 501.
Kiểm thử: ví dụ chữ ký chunk trong tài liệu AWS, SDK Go mặc định qua TLS với mọi thuật toán và kích thước 0 B – 4 MB.

So với RGW 19.2.7 (`bench/results/chunkdiff.txt`):

| Trường hợp | RGW | Gateway |
| --- | --- | --- |
| Trailer, checksum đúng | 200 | 200 |
| Trailer, checksum sai | **200** (RGW 19.2.7 chưa kiểm `x-amz-checksum-*`, ghi dữ liệu) | **400 BadDigest** |
| Chunk có ký, đúng | 200 | 200 |
| Chunk có ký, chữ ký sai | 400 XAmzContentSHA256Mismatch | 400 XAmzContentSHA256Mismatch |

Khác biệt duy nhất là có chủ ý: gateway không lưu object khi checksum client gửi không khớp.

## Chốt plan

Người dùng chốt plan ngày 2026-12-13 với số đo trên cụm thử: mọi mốc G1–G5, M1–M5 đạt. Đo lại trên cụm thật (6 server × 60 HDD) là bước tiếp theo, ngoài plan: chạy lại `bench/run-m4.sh`, `bench/run-m4-get-cold.sh`, `bench/run-expiry.sh`, `tools/packbench` với tải giới hạn.

## Còn mở (ngoài plan)
- Số liệu tuyệt đối phải đo lại trên cụm thật (6 server × 60 HDD): cụm thử nhỏ hơn ~60 lần và HDD là giả lập.
- Định tuyến PUT theo nguá»n ghi (đọc lại theo khoảng thời gian nhanh hơn), rút gọn ID instance trong entry index.
- Blob 16 MiB cho pool replica 3 mới đo trên cụm thử; cụm thật cần đo lại.
- GET trên EC 4+2 (pool `stripe_unit` 64 KiB): p99 thấp hơn RGW 10%, thông lượng vẫn thấp hơn 25% (4,76 IO HDD mỗi GET so với 4,00 của RGW); tốn thêm ~12% dung lượng EC do đệm 256 KiB. Có thể giảm phần đệm bằng lô lớn hơn (`blob.batch_bytes`), chưa đo.
