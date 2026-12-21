# Tóm tắt cuối: gateway `packgw` so với RGW cho object 200-267 KB / 5 s / 30 s

Dành cho người chưa theo dõi các vòng đo. Chi tiết: `docs/REPORT-prodlike.md` (mục 16-23; **bảng nghiệm thu cuối ở mục 23.7**, trần cụm ở mục 23.2), thiết kế `docs/DESIGN-rep3.md` (mục 11), plan `docs/TEST-PLAN.md`.

## 1. Gateway là gì và đã làm gì

`packgw` nhận S3 PUT/GET, **gói nhiều object nhỏ (200 KB-4 MB) vào blob 16 MiB** trên pool replica 3 của Ceph (ít thao tác ghi HDD hơn RGW: 1,8-28 so với 4,5-37 lần ghi HDD mỗi object). Với bucket `ack: ssd`, PUT được trả lời sau khi dữ liệu commit vào **WAL trên pool SSD replica 3**, rồi flush xuống blob HDD theo khối lớn. Hết hạn bằng job xoá blob của cửa sổ (không dùng LC của RGW). Chỉ replica 3.

## 2. Cấu hình khuyến nghị (`deploy/dev/packgw.yaml`)

```yaml
rados:
  index_pool: pack.index        # replica 3 trên SSD
  balance_reads: true
  max_ops: 256
  op_timeout: 30s
  inflight_op_bytes: 1073741824 # 1 GiB; mặc định Ceph 100 MiB làm thao tác SSD nhỏ xếp sau flush HDD lớn
limits:
  max_object_size: 8388608
  max_inflight_puts: 1024
  max_inflight_bytes: 1073741824
blob:
  batch_bytes: 4194304
  lanes: 16
  lane_policy: pack
  pack_spill_bytes: 1
  replica_align: 4096
wal:
  pool: pack.wal                # replica 3, crush rule class ssd, 32 PG
  flush_bytes: 2097152          # vòng 7: 8 MiB -> 2 MiB; hạ GET p99 G2 W2 từ ~100 xuống ~70 ms; flush_max_bytes giữ 32 MiB nên P2 không đổi
  flush_interval: 1s
  flush_max_bytes: 33554432
  max_pending_bytes: 536870912  # vòng 9: 256 -> 512 MiB mỗi gateway (bù phần ngân sách giữ trong bộ lọc release_smooth)
  release_smooth: 4s            # vòng 9: lọc nhả ngân sách khi có PUT chờ; P1 W2 p99 ~900 -> ~290 ms, không mất thông lượng (DESIGN-rep3.md mục "Lọc nhả ngân sách")
  pending_wait: 30s             # PUT xếp hàng tối đa 30 s trước khi 503; mặc định mã 5 s
  lock_ttl: 30s
  recover_interval: 30s
buckets:                        # mỗi cỡ object một bucket; blob 16 MiB, replica 3
  - bucket: obj-w2-ssd
    window: day
    retention_days: 45
    data_pool: pack.data.rep3
    max_blob_mib: 16
    ack: ssd
```

Ba gateway sau HAProxy (TLS kết thúc ở HAProxy). `ack: hdd` giữ nguyên hành vi cũ (tắt bằng cách bỏ `ack: ssd`).

## 3. Số chính so với RGW (cụm thử, 3 gateway so với 3 RGW, TLS, 0 lỗi, 0 lần 503; **một cấu hình duy nhất = cấu hình mục 2**, đo vòng 7 và 8)

| Kịch bản | W2 | W5 | W30 | WMIX |
| --- | --- | --- | --- | --- |
| P4, nhịp 80% RGW: p99 RGW so với S3 (ms) | 307 / 18 (r7) | 301 / 24 | 373 / 73 | 492 / 64 |
| P3, nhịp 50%: p99 RGW so với S3 (ms) | 241 / 18 (r10) | 254 (r6) / 25 (r10) | 250 (r6) / 76 (r10) | 306 / 66 (r10) |
| P2, 256 kết nối: object/s RGW so với S3 (5 lần xen kẽ cùng phiên) | 219 / 481 | 111 / 183 | 16,4 / 28,0 | 122 / 186 |
| P2: p99 RGW so với S3 (ms) | 6.276 / 1.943 | 13.210 / 3.190 | 63.621 / 14.911 | 11.898 / 3.471 |
| P1, 64 kết nối, **trạng thái bền** (r10, bỏ 20 s đầu; ô 60 s): p99 RGW so với SC (ms) | 487 / **215** (-56%) | 1.720 / 564 (-67%) | 17.997 / 2.948 (-84%) | 1.353 / 642 (-53%) |
| G1 (GET nguội, r10 cùng phiên, x2): p99 RGW so với SC (ms) | 328-354 / 152-158 | 647-696 / 286-321 | 1.646-3.160 / 1.548-2.392 (1.000 mẫu) | |
| G2 (PUT + 10% GET): GET p99 RGW so với S3 (ms), r7 cùng phiên | 76 và 68 / 68 và 73 | | | 193 / 149 và 121 |

Hết hạn 6 GiB (r8, S; RGW r5): job gateway 1,6-1,7 s so với RGW LC 59-92 s; trả đĩa pool 7,4 s so với 21-57 s (7,7 lần ở W2, **2,9 lần ở WMIX, dưới ngưỡng 5 lần**); PUT p99 lúc xoá không tăng (-6% W2 3 đợt, +2% WMIX; RGW +4% và +16%).
Kết luận: **PUT nhịp cố định (đúng kiểu nguá»n ghi) nhanh hơn RGW 80-94% ở p99 và công suất tối đa gấp 1,5-2,2 lần.** Chỗ không vượt trội: p99 ở vòng kín 64 kết nối bão hoà (P1 W2 kém RGW 63%; W5/WMIX chỉ -25%/-14%). GET p99 W2 trộn PUT ngang RGW (70,4 so 72,0 ms) nhờ `wal.flush_bytes` 2 MiB. Vòng 8 xác nhận cấu hình này không làm xấu p99 PUT ở P3/P4/L2; object/s P2 của S/RGW thấp hơn r5 11-20% (do cả hai: RGW nhanh hơn, S thấp hơn 3-10%), thử 4 MiB và 8 MiB không thay đổi kết quả nên không do `flush_bytes`.

**Cái giá của `flush_bytes` 2 MiB** (ở nhịp cố định, P4/P3): ghi HDD mỗi object tăng 26-59% (W2 1,8 -> 3,1; W5 4,5 -> 6,4; W30 28,2 -> 35,7; WMIX 4,4 -> 5,6 IO/object) và HDD bận tăng gần gấp đôi (31-47% -> 62-71% ở 80%; 25-38% -> 48% ở 50%); vẫn thấp hơn RGW (65-98% ở 80%) và dư >= 29% cho LC. W30 ở 80% không còn lợi thế HDD (35,7 so 36,6 IO/object, bận 62% so 65%). P2 bão hoà không đổi (ghi HDD/object như r5, vì `flush_max_bytes` 32 MiB).

Lựa chọn `flush_bytes` theo số đo (G2 W2 nhịp 80% + 10% GET; HDD ở P4 W2):

| `flush_bytes` | GET p99 | HDD bận | ghi HDD IO/object | ghi chú |
| --- | --- | --- | --- | --- |
| 8 MiB | ~97-100 ms | 37% | 1,7 | GET p99 W2 kém RGW 40-55% (vòng 6) |
| 4 MiB | ~70 ms | 57% | 2,2 | GET ngang 2 MiB; P2 không tốt hơn (vòng 8) |
| **2 MiB (đang dùng)** | ~67 ms | 70% | 2,7-3,1 | GET ngang RGW; đắt nhất về HDD |

Nếu HDD prod nhạy với IO nhỏ, 4 MiB là phương án trung gian (cùng GET p99, HDD bận 57%); chưa đo 4 MiB trên toàn bộ các ô nghiệm thu. Đây là quyết định của người vận hành, chưa đổi.

**Vòng 9 (2026-12-19, `docs/REPORT-prodlike.md` mục 21)**: thêm `wal.release_smooth: 4s` và `max_pending_bytes` 512 MiB. P1 (64 kết nối, 60 s, cùng phiên với RGW), trung vị: W2 RGW 220 object/s, p99 517 ms; S (vòng 8) 476 / 903; **S mới 542 / 296 (-43% so RGW)**; W5 RGW 110 / 1.731, S mới 225 / 872 (-50%); WMIX RGW 127 / 1.365, S mới 251 / 775 (-43%). 0 lỗi, 0 lần 503. **Vẫn chưa đạt ngưỡng p99 -50% ở W2 (1/3 lần <= 270 ms) và WMIX**; object/s gấp 2,0-2,5 lần RGW. P2 (object/s +12-14%, p99 -5-32% so vòng 8), P4 (giống hệt), G2 W2 (GET p99 63-65 so RGW 69-71 ms), SIGKILL/SIGSTOP (0 mất, 0 sai, 0 mồ côi) không xấu đi. Cảnh báo: trần 512 MiB kéo dài pha nạp đầy bộ đệm nên số P1/P2 ô 60 s đẹp hơn một phần so với tốc độ bền vững. **Thu hồi đĩa L1**: `ceph df` chậm 5,4 s so với thực tế (đối chứng trực tiếp), nên 7,4 s là sàn thước đo; theo `bluestore.allocated` thật gateway trả đĩa trong 1,7-2,3 s so RGW 16-48 s (**9,6 lần WMIX, 21 lần W2**, đạt ngưỡng 5 lần); theo `ceph df` WMIX vẫn 2,9 lần.

**Vòng 10 (2026-12-19, `docs/REPORT-prodlike.md` mục 22)**: phép đo P1 trạng thái bền (`s3bench -warmup 20s`, ô 60 s vì đĩa host) cho thấy cấu hình trên **đã đạt C1 ở P1 cả bốn tải**: object/s gấp 1,6-1,9 lần RGW, p99 thấp hơn RGW 56% (W2, x3), 67% (W5), 84% (W30), 53% (WMIX; -51%, -54%); số -43% của vòng 9 do pha nạp đầy bộ đệm (~10 s đầu) nằm trong ô. Không đổi cấu hình hay mã. Đo thêm với cấu hình cuối: P3 (50%) cả bốn tải (p99 18 / 25 / 76 / 66 ms; RGW W2/WMIX 241 / 306), P4 W5/W30 2 phút (p99 25 / 77 ms), G1 cùng phiên (p99 thấp hơn RGW 50-59% ở W2/W5), L1 thật (16 lần W2, 10 lần WMIX, chỉ x1, 1,5 GiB), thử lỗi đầy đủ ngắn (SIGKILL x2, SIGSTOP 90 s x2, OSD SSD và HDD 30 s: 0 mất, 0 sai, 0 mồ côi). Giới hạn: đĩa host chỉ còn 65-89 GB nên ô ngắn hơn plan; đĩa xuống thấp nhất 54 GB (vi phạm quy tắc 65 GB, mục 22.9).

**Vòng 11 (2026-12-20, `docs/REPORT-prodlike.md` mục 23)**: chỉ đo, không đổi mã hay cấu hình. **Trần cụm giả lập** (`rados bench` vào `pack.data.rep3`, replica 3 HDD, bền, 16 và 32 luồng): object 16 MiB ~122 MiB/s logic (~365 MB/s ghi vật lý), object 4 MiB ~67 MiB/s; không tăng khi thêm luồng. **P2 bền** (256 kết nối, warmup 20 s, RGW và SC xen kẽ cùng phiên): gateway đạt **W2 86%, W5 90%, W30 71%, WMIX 72% của trần 16 MiB**, RGW 40% / 49% / 42% / 47%; object/s SC gấp 2,18 / 1,84 / 1,71 / 1,50 lần RGW, p99 thấp hơn 88% / 88% / 80% / 83%; 0 lỗi, 0 lần 503. **P1 W2 cửa sổ 44 s bền** (ô 64 s, đĩa không cho 80-100 s): SC 435 và 495 object/s, p99 322 và 208 ms so RGW 223 / 477 (-33%, -56%): p99 bền **không ổn định** quanh 215 ms. Đo lại cùng phiên: P4 W2 p99 18 so 303 ms, WMIX 66 so 485 (2 phút); G2 W2 GET p99 62 so 107 ms (số cũ RGW 69-71); L2 W2 PUT p99 không tăng lúc xoá (21 / 18 / 17 ms); SIGKILL và SIGSTOP 90 s với tải 51-53 s: 0 mất, 0 sai, 0 mồ côi. Đĩa host thấp nhất 41 GB (ô nào không đủ chỗ bị rút ngắn, mục 23.1).

## 4. Điều kiện triển khai

- **Pool WAL**: replica 3 (size 3, min_size 2) trên SSD, **không** EC. Caps của user gateway thêm `allow rwx pool=pack.wal`. Mất 2 bản sao SSD cùng lúc làm WAL chưa flush không đọc được.
- **Lượng ghi SSD**: mọi byte của bucket `ack: ssd` ghi **3 bản sao** lên SSD một lần. Đo: ghi vật lý SSD = 3,2 x lượng ghi logic (gồm index). Mỗi nguá»n ghi W2 (43.200 object/ngày, ~233 KB): 10 GB/ngày logic, ~32 GB/ngày vật lý; W5 17.280 object ~600 KB: 10 GB/ngày; W30 2.880 object ~3,5 MB: 10 GB/ngày. Với N nguá»n ghi: SSD ghi vật lý/ngày ~ 32 GB x N (đã bao gồm hệ số 3,2). Ví dụ đo: 35 MB/s logic -> 111 MB/s vật lý = 9,6 TB/ngày. Phải so với DWPD/TBW của SSD prod và số OSD SSD.
- **Dung lượng SSD**: object WAL của blob đang mở giữ dữ liệu tới khi blob roll. Cận trên ~ số lane (16) x số bucket ssd x số gateway x 16 MiB x 3 (3 bucket, 3 gateway: ~6,9 GiB raw). Đo: đỉnh 3,3-5,7 GiB raw ở bão hoà, 0,12-0,45 GiB ở nhịp cố định. Chừa thêm chỗ cho index và `pack.index`.
- **`rados.inflight_op_bytes` = 1 GiB**: mặc định Ceph (100 MiB) làm ghi WAL/index nhỏ trên SSD xếp sau các lần flush HDD lớn (p99 thao tác SSD 2-4 s so với 32-64 ms).
- **`wal.pending_wait`** = 30 s ở dev: ở vòng kín W30 cần ~8 s chờ; mặc định mã 5 s sinh 503 `SlowDown`. Với nguá»n ghi gửi theo nhịp cố định, pending chỉ 23-43 MiB nên không chờ; 503 chỉ là biểu hiện của quá tải thật. Đặt theo timeout phía client.
- Ít nhất 3 gateway (khôi phục WAL sau SIGKILL ~38 s: `lock_ttl` + chu kỳ quét). Đồng hồ các nút chạy cùng tốc độ.
- Giữ 16 lane, `lane_policy: pack`, `replica_align: 4096` (bắt buộc cho `ack: ssd`).

## 5. Các lần thử lỗi đã qua và các cách đã thử rồi bỏ

- Thử lỗi (vòng 4, 5): SIGKILL x6 và SIGTERM x2 lúc đang ghi; SIGSTOP 90 s (> `lock_ttl`) x2; dừng OSD SSD và OSD HDD 30 s lúc ghi bão hoà; hơn 320.000 key nhận 200: **0 mất, 0 sai nội dung, 0 object WAL mồ côi** sau tắt êm. GET ngay sau PUT đọc từ WAL đúng md5.
- Đã sửa trên đường: `Stat` blob HDD nằm trên đường găng của lane (đuôi 10-20 s) -> bỏ; lỗi `ret=-110` ở WMIX -> `blob.InstanceUnique`; `objecter_inflight_op_bytes` -> 1 GiB; gate FIFO nghiêm ngặt.
- Vòng 8 (kiểm hồi quy, không đổi mã/cấu hình): xem mục 3 và `docs/REPORT-prodlike.md` mục 20; thử `flush_bytes` 4 và 8 MiB ở P2 không khác 2 MiB.
- Vòng 7 (GET p99 G2 W2): chẩn đoán cho thấy đuôi nằm trong một lần đọc HDD (index 0,1 ms, 1 lần đọc HDD mỗi GET). Giữ `flush_bytes` 2 MiB. Đã thử, không giữ: tắt `balance_reads` (p99 114), `flush_parallel` 1-2 (không tác dụng), đọc hedge sang bản sao khác (p99 88-92, mã đã gỡ), `flush_max_bytes` 2 MiB (GET p99 63 nhưng P2 -28%).
- Vòng 9: lưới `flush_parallel` 1/2/4 x khối 4/8/32 MiB không hạ p99 P1 mà giữ thông lượng (1: 320 object/s, 2: 393, 4: 427, p99 622-977); giữ lọc nhả ngân sách (mục 3, 21.3).
- Đã thử, không giữ: giảm `max_pending_bytes` (128/64/32 MiB: thông lượng -20-45%, p99 không tốt hơn); khối flush nhỏ 2-4 MiB; **pacing ở ngưỡng mềm** (vòng 6: p99 P1 W2 856-915 -> 416 ms nhưng object/s -22-30% ở P1 và -30% ở P2, nên bỏ; `docs/DESIGN-rep3.md` mục 11).

## 6. Giới hạn của phép đo

- **SSD là tmpfs trên RAM** (commit 0-3 ms, không có độ trễ đuôi, không hao mòn, mất theo cụm khi mất điện). SSD NVMe thật có thể chậm và có độ trễ đuôi riêng.
- **HDD giả lập** bằng file ảnh có iocost/trễ 9 ms (ghi lớn chậm hơn đĩa prod ~3 lần theo `osd bench`): số ghi là cận dưới, so tương đối vẫn dùng được.
- **Cụm một host**, 6 OSD HDD + 3 OSD SSD trong một container; CPU, mạng, đĩa host dùng chung với dự án khác (host trống thấp nhất 60-95 GB); cổng nhiễu loadavg < 6, mọi ô `noisy=0`.
- P4/G2 chỉ 5 phút/ô (P4 W5/W30 vòng 10 chỉ 2 phút; P3 3 phút; plan: 10 phút); P2 60 s x 5 lần (vòng 8, số P2 W2/WMIX của SC là vòng 9, còn pha nạp); P1 60 s (đo 40 s sau warmup) x 2-3 lần; G1 2 lần; L1 thật x1 (1,5 GiB); L2 một lần (vòng 8); thử lỗi mỗi kịch bản 1-2 lần, tải bão hoà chỉ ~22 s ở vòng 10.
- Vòng 11 đã đo lại với cấu hình cuối: P2 bền cả bốn tải, P4 W2/WMIX, G2 W2, L2 W2 (SC), P1 W2 64 s, thử lỗi tải dài hơn. Còn số cũ: P3 và P1 W5/W30/WMIX (r10, 40 s), P4 W5/W30 (r10), G2 WMIX (r7), L2 WMIX (r8). P1 100 s chưa đo (đĩa); mọi số "% trần" so với trần `rados bench` một loại ghi (mục 23.8).
- Chưa đo: SSD thật, mất điện cả cụm, mất OSD SSD kéo dài, EC, nhiều nguá»n ghi thật (tải là bộ phát đều), pool WAL đầy.
- Máy chủ prod: số OSD, DWPD, mạng khác nên hệ số tuyệt đối không chuyển nguyên.

## 7. Việc cần đo lại trên cụm thật

1. SSD NVMe thật: độ trễ commit WAL (`packgw_wal_write_ms`), p99 đuôi, mức bận, hao mòn thực (SMART) sau vài ngày tải thật.
2. Mất điện/khởi động lại cả pool WAL (WAL không còn: dữ liệu ack nhưng chưa flush mất); quyết định chính sách (SSD có PLP, hay giảm `flush_interval`).
3. P1/G2 W2 trên HDD thật 7200 vòng (đuôi do gate nhả theo đợt và GET tranh HDD có thể khác); chạy lại P2/P4 với số nguá»n ghi và nhịp thật.
4. LC/hết hạn ở quy mô 45 ngày thật (số blob, thời gian OSD xoá nền) và L3 (độ trễ xoá theo `window`), chưa đo.
5. Quy mô gateway (3 hay nhiều hơn), HAProxy `maxconn`, và `pending_wait` theo timeout client thật.
