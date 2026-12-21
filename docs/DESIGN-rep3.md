# Thiết kế packgw chỉ dùng replica 3

Ngày chốt: 2026-12-16 (cập nhật số đo object 200-267 KB/5 s/30 s cùng ngày). Người dùng chọn chỉ chạy pool dữ liệu replica 3, không dùng EC.
Số đo lấy từ `docs/REPORT-prodlike.md` (cụm dev giả lập prod, 6 HDD). Tài liệu này thay mọi khuyến nghị EC trước đó.

## 1. Tóm tắt

- Pool dữ liệu: replica 3 trên HDD, `size 3`, `min_size 2`, failure domain `host`. Pool index: replica 3 trên SSD (không đổi).
- Không cần sửa code. Trên pool replica, `Alignment()` trả "không căn lề" nên gateway **không đệm byte 0**: blob chỉ tốn thêm header 40 byte + key cho mỗi object.
- Mỗi bucket: `max_blob_mib: 16`, `rados.balance_reads: true` (đọc từ bản sao bất kỳ).
- Code EC (căn lề, `ErrUnaligned`, quét theo `align`) vẫn giữ nhưng không dùng; cấu hình triển khai (`deploy/test/`) đã chuyển sang rep3.

## 2. Số đo replica 3 (cụm giả lập prod, 6 HDD, 1 gateway)

| Kịch bản | packgw rep3 | RGW rep3 |
| --- | --- | --- |
| PUT 100 KB, c=64 | 208 object/s, p99 452 ms | 235 object/s, p99 376 ms |
| GET nguội 100 KB | p99 **222 ms**, 482 object/s | p99 344 ms, 325 object/s |
| PUT 2–4 MB, c=64 | 58 MB/s | 55 MB/s, p99 13,5 s |
| Số lần ghi HDD / object 100 KB | **2,5** | 7,4 |
| Object RADOS / 1 triệu object 100 KB | **~2.900** | 1.000.000 |
| Hết hạn 50.000 × 100 KB | **0,97 s** | 632 s |

Ghi: packgw ngang RGW (object lớn) hoặc chậm hơn ~12% (object 100 KB). Đọc, số object và hết hạn: packgw tốt hơn rõ.
Tải cố định 10 phút của packgw rep3 và blob 64 MiB cho object 2–4 MB đã đo ngày 2026-12-16: xem mục 7 và `docs/REPORT-prodlike.md` mục 11.

## 3. Dung lượng trên prod (360 HDD × 20 TB)

Giả định: nguá»n ghi ghi 3 MB / 30 s (2.880 object/ngày = 8,64 GB/ngày), lấp đầy tối đa 75% dung lượng thô,
chưa trừ dữ liệu RGW đang có trên cùng HDD.

- Thô 7,2 PB → dùng được 5,4 PB thô → **1,8 PB dữ liệu thật** sau replica 3.
- Mỗi nguá»n ghi tốn 25,9 GB thô/ngày.

| Thời gian lưu | Số nguá»n ghi tối đa |
| --- | --- |
| 1 ngày | 208.000 |
| 3 ngày | 69.400 |
| 7 ngày | 29.800 |
| 15 ngày | 13.900 |
| 30 ngày | 6.900 |
| 45 ngày | 4.600 |

**80.000 nguá»n ghi chỉ giữ được ~2,6 ngày** trên toàn bộ cụm. Công thức để tính lại:
`nguá»n ghi = dung_lượng_thô × 0,75 / (MB_mỗi_object × 2.880 × 3 × số_ngày)`.

## 4. Băng thông ghi trên prod

- 80.000 nguá»n ghi = 8 GB/s (64 Gbps) dữ liệu vào; HDD phải ghi 24 GB/s thô = **~67 MB/s liên tục mỗi HDD**, chưa kể DB/WAL trên cùng đĩa.
- Đo trên cụm giả lập: 58 MB/s cho 6 HDD rep3 → quy lên 360 HDD ≈ 3,5 GB/s ≈ **35.000 nguá»n ghi ở 100% tải, ~24.000 ở 70%**.
- `osd bench` của prod ghi nhanh hơn HDD giả lập ~3 lần, nên con số thật có thể cao hơn, nhưng chưa đo. Cần đo trên prod trước khi hứa 80.000 nguá»n ghi.
- Mạng: ngoài 64 Gbps vào gateway, mạng cluster mang thêm 2 bản sao (~128 Gbps).

## 5. Cấu hình khuyến nghị

Pool (đã có trong `deploy/test/ceph-setup.sh`):

    ceph osd crush rule create-replicated packgw-data-rep default host hdd
    ceph osd pool create pack.data.rep3 <PG> <PG> replicated packgw-data-rep
    ceph osd pool set pack.data.rep3 size 3
    ceph osd pool set pack.data.rep3 min_size 2
    ceph osd pool set pack.data.rep3 bulk true      # để autoscaler cấp đủ PG ngay từ đầu

PG: pool này sẽ chiếm phần lớn dữ liệu trên HDD; nhắm ~100 PG mỗi OSD tính chung với pool RGW
(ví dụ 8.192 PG × 3 / 360 OSD ≈ 68 PG/OSD cho riêng pool này). Tính lại theo `ceph osd df` của prod.

Gateway (`packgw.yaml`):

    rados:
      balance_reads: true
    limits:
      max_object_size: 8388608        # object 3-4 MB nặng 2–4 MB
      max_inflight_puts: 1024         # số PUT đồng thời
      max_inflight_bytes: 1073741824  # RAM đệm body tối đa 1 GiB mỗi instance, cấp theo kích thước object
    blob:
      lanes: 4                        # 8/16 làn không nhanh hơn, tốn nhiều lần ghi HDD hơn (mục 8)
      batch_bytes: 4194304            # lô 4 MiB (mặc định của code: 1 MiB), đo ở mục 8
    buckets:
      - bucket: ...
        data_pool: pack.data.rep3
        max_blob_mib: 16

HAProxy: `maxconn` mỗi gateway 256 cho bucket object 200-267 KB/5 s, 64 cho bucket object 3-4 MB (`deploy/test/haproxy.cfg`).
Bộ nhớ: `max_inflight_bytes` chỉ tính bộ đệm body; RSS đo được lúc cao điểm ≈ 2,2 lần giá trị này (2.218 MiB với 256 object 3-4 MB cùng lúc trên một instance),
nên giới hạn bộ nhớ của container đặt ≥ 2,5 GiB khi `max_inflight_bytes` là 1 GiB.

Không đổi BlueStore.

## 6. Kích thước blob

- 16 MiB: đã đo, GET p99 object 100 KB thấp hơn RGW 35%. Với object 3 MB, mỗi blob chứa ~5 object:
  80.000 nguá»n ghi tạo ~41 triệu blob/ngày (RGW: 230 triệu object/ngày).
- 64 MiB: ~10 triệu blob/ngày, ít object và ít thao tác xoá hơn 4 lần. Đã đo với object 3-4 MB (2–4 MB): PUT không đổi (55,2 so với 56,9 MB/s),
  nhưng GET nguội p99 2.236 ms so với 1.708 ms của blob 16 MiB (+31%, gần bằng RGW 2.406 ms). **Giữ 16 MiB cho cả ba cỡ object.**

## 7. object 200-267 KB, 5 s và 30 s

Cùng bitrate (2–4 MB / 30 s ≈ 0,1 MB/s), độ dài object chỉ đổi kích thước và số object, không đổi số byte ghi:

| object | Kích thước | Object / nguá»n ghi / ngày | PUT/s cho 10.000 nguá»n ghi | Object mỗi blob 16 MiB | Khoá index / nguá»n ghi / ngày |
| --- | --- | --- | --- | --- | --- |
| 2 s | 130–270 KB | 43.200 | 5.000 | ~80 | 43.200 |
| 5 s | 330–670 KB | 17.280 | 2.000 | ~32 | 17.280 |
| 30 s | 2–4 MB | 2.880 | 333 | ~5 | 2.880 |

Thiết kế xử lý từng cỡ như sau:

- **Bộ nhớ đệm PUT cấp theo kích thước object** (`internal/s3api/putbuf.go`): lớp luỹ thừa 2 từ 64 KiB tới `max_object_size`.
  object 200-267 KB chiếm 256 KiB, object 500-667 KB chiếm 512 KiB–1 MiB, object 3-4 MB chiếm 4 MiB. Trước đây mọi PUT chiếm nguyên `max_object_size` (8 MiB),
  nên 1 GiB RAM chỉ nhận được 128 PUT cùng lúc; nay nhận được 4.096 object 200-267 KB hoặc 256 object 3-4 MB.
  Giới hạn bằng `limits.max_inflight_bytes`; vượt thì trả 503 SlowDown.
- **Gom lô** (`blob.batch_bytes` 4 MiB hoặc 2 ms): object 200-267 KB và 5 s được gom nhiều object vào một lần ghi HDD khi hàng đợi đủ dài
  (tải cao: 4,6–11 object 200-267 KB mỗi lần ghi; tải 50%: chỉ 1–2,3, xem bảng dưới); object 3-4 MB mỗi object là một lần ghi, giống RGW.
- **Index**: mỗi nguá»n ghi mỗi ngày một object omap. object 200-267 KB tạo 43.200 khoá/ngày, dưới ngưỡng cảnh báo 200.000 khoá của Ceph.
  Dung lượng index ~100 MiB cho mỗi triệu object mỗi bản sao: 10.000 nguá»n ghi object 200-267 KB lưu 30 ngày ≈ 1,3 TiB mỗi bản sao (3,9 TiB thô trên SSD);
  object 3-4 MB cùng điều kiện ≈ 84 GiB mỗi bản sao.
- **Key**: `{source}/{yyyymmddhhmmss}/{rest}` phân biệt được object 200-267 KB vì thời gian tính tới giây. Hai object trùng nguá»n ghi và trùng giây bắt đầu
  phải khác phần `{rest}`.
- **Bucket**: nên tách mỗi độ dài object một bucket (thời gian lưu, kích thước blob và số liệu theo dõi riêng). Chung một bucket vẫn chạy được.

Số đo trên cụm giả lập prod (6 HDD, 3 gateway, 2026-12-16; đầy đủ ở `docs/REPORT-prodlike.md` mục 11):

| | object 200-267 KB | object 500-667 KB | object 3-4 MB |
| --- | --- | --- | --- |
| PUT c=64: packgw / RGW rep3 (object/s) | 170 / **201** | 112 / 121 | 19,1 / 18,4 |
| PUT c=64: p99 packgw / RGW | 570 / **478 ms** | **943** / 1.160 ms | **7,4** / 12,3 s |
| PUT c=256, batch 4 MiB: packgw / RGW (object/s) | **299** / 230 | **130** / 121 | 19,0 / 18,6 (batch 1 MiB) |
| PUT c=256: p99 packgw / RGW | **1,6** / 3,9 s | **4,3** / 7,9 s | **19,9** / 48,0 s |
| Lần ghi HDD mỗi object, c=256: packgw / RGW | **2,44** / 4,29 | **5,17** / 6,68 | 34,3 / 31,6 |
| GET nguội p99: packgw / RGW | **282** / 356 ms | **525** / 693 ms | **1.708** / 2.406 ms |
| GET nguội object/s: packgw / RGW | **408** / 338 | **248** / 194 | **63,5** / 58,2 |
| Tải cố định 10 phút, 50%: nhịp, p99 từng phút | 150 /s, 513–537 ms | 65 /s, 498–836 ms | 9,75 /s, 323–364 ms |
| Tải cố định 10 phút, 80%: nhịp, p99 từng phút | 240 /s, 665–817 ms | 104 /s, 725–2.072 ms | 15,6 /s, 617–1.654 ms |
| Lần ghi HDD mỗi object ở 50% / 80% | 5,3 / 3,4 | 12,1 / 7,7 | 36 / 35 |

- Tải cố định: cả sáu lần theo kịp nhịp suốt 10 phút, 0 lỗi, 0 lần 503, không có backlog tăng dần; ở 80% object 500-667 KB và 30 s có đỉnh p99 rời rạc.
- Ghi: gateway hơn RGW rõ khi nhiều kết nối (object 200-267 KB, c=256: +30% object/s, ít hơn 43% số lần ghi HDD); ở c=64 với object 200-267 KB gateway chậm hơn RGW 15–18%; object 500-667 KB và 30 s ngang RGW.
- Ở tải vừa (50%) gateway gom được ít nên **tốn nhiều lần ghi HDD hơn RGW** với object 200-267 KB và 5 s (RGW: ~4,5 và ~6,7 lần mỗi object). Lợi thế ít lần ghi chỉ có ở tải cao.
- Đọc nguội: gateway p99 thấp hơn RGW 21–29% ở cả ba cỡ. Số object RADOS và hết hạn: gateway tốt hơn như mục 2.
- Mọi số ghi đo trên HDD giả lập với write cache tắt (cận dưới); mỗi ô 1–2 lần chạy, sai số giữa các lần 10–25%.

## 8. Tối ưu luồng ghi và hết hạn

Nhánh `write-lc-opt` (đã merge vào main) đổi hai chỗ; số đo ở `docs/REPORT-prodlike.md` mục 11.5 và 11.7.

**Luồng ghi.** Mỗi instance có `blob.lanes` làn ghi cho mỗi bucket; mỗi làn append nối tiếp, mỗi lần một lô ≤ `blob.batch_bytes`.

- Chọn làn ít việc nhất (`pickLane`) thay cho xoay vòng: ở vòng kín (c=64, c=256) không khác biệt đo được; ở tải vừa PUT vào làn rảnh nên không phải chờ lần append trước.
- Với 4 làn × lô 1 MiB, một gateway tự giới hạn ở ~130 object/s object 200-267 KB và ~58 object/s object 500-667 KB (RGW: 207–243 và 121) dù HDD chưa đầy.
  **Lô 4 MiB gỡ giới hạn này**: 171–278 object/s object 200-267 KB, 102–106 object 500-667 KB trên một gateway, và là cấu hình tốn ít lần ghi HDD nhất ở mọi nhóm đo.
- 8 hoặc 16 làn: thông lượng không hơn 4 làn × 4 MiB ngoài vài ô, p99 xấu đi với object 500-667 KB và 30 s, và mỗi object thành một lần ghi riêng
  (object 200-267 KB, 16 làn: 7,4–7,9 lần ghi HDD mỗi object so với 4,5 của RGW). Ở tải mở 50% object 200-267 KB, 16 làn giảm p50 ~16% (267–325 so với 363–379 ms) nhưng p99 như nhau và HDD ghi nhiều hơn 48% số lần.
- **Mặc định: `lanes: 4`, `batch_bytes: 4194304`** cho cả ba cỡ object.

**Gom vào ít làn (nhánh `opt-round1`, chưa đo).** Ba khoá mới trong `blob`:

- `lane_policy: pack | spread` (mặc định `pack`; `spread` = hành vi `pickLane` ở trên, giữ để so A/B). `pack` duyệt làn theo chỉ số 0..lanes-1 (không xoay vòng)
  và chọn làn đầu tiên có số byte đang chờ (đã gọi Write, lô chưa append xong) < `pack_spill_bytes`; mọi làn đều đầy thì chọn làn ít byte chờ nhất.
  Làn 0 rảnh thì ghi ngay; đang append thì object xếp vào lô kế tiếp của làn 0; chỉ tràn sang làn 1 khi hàng chờ đã đủ một lô.
  Mục tiêu: ở tải vừa, nhiều object chung một lần ghi HDD thay vì mỗi object một lần. Làn cao có thể không bao giờ được tạo.
- `pack_spill_bytes` (mặc định 0 = `batch_bytes`): ngưỡng byte chờ của một làn trước khi tràn.
- `replica_align` (byte, mặc định 0 = tắt; 0 hoặc luỹ thừa 2 trong [4096, 1 MiB]): trên pool replica đệm byte 0 mỗi lô tới bội số của giá trị này,
  để lần append sau bắt đầu ở ranh giới block (tránh đọc-sửa-ghi block dở). Đổi lại tốn thêm tới `replica_align` byte mỗi lô. Pool EC giữ căn lề của pool.
  `Scan` (và `tools/rebuild`) dò magic theo lưới 4096 khi pool không có căn lề, nên vẫn quét đúng blob có vùng đệm.

Ngoài ra bộ đệm lô được tái dùng theo lớp kích thước. Số đo mới ở `/_packgw/metrics`: `packgw_blob_appends_total`, `_objects_total`, `_data_bytes_total`, `_pad_bytes_total`,
`packgw_blob_batch_objects_total{upto}` (không cộng dồn theo ngưỡng), `packgw_blob_queue_wait_seconds_total`/`_count_total`, `_append_seconds_total`/`_count_total`,
`_index_seconds_total`/`_count_total`, `packgw_blob_lanes_active`, `packgw_blob_lane_spills_total`. **Chưa đo**: chưa biết `pack` giảm lần ghi HDD và `replica_align` thay đổi gì trên cụm thật.

**Đọc dedupe song song với append (nhánh `opt-round2`, chưa đo).** Với `dedupe: check`, `Put` khởi động một goroutine `OmapGet` (index trên SSD) ngay trước `Blobs.Write`;
lần thử đầu của `putIfAbsent` dùng kết quả đó, không đọc lại, nên sau append chỉ còn một lượt `OmapSetIf`. `ErrConflict` thì quay về vòng đọc lại + ghi như cũ (tối đa 20 lần).
Đọc song song lỗi thì PUT không hỏng: đọc lại tuần tự. Kênh có đệm 1 nên goroutine luôn kết thúc dù `Write` lỗi hay ctx bị huỷ. `dedupe: trust` không đọc.
Ngữ nghĩa giữ nguyên (cùng MD5 là thành công, khác MD5 là `ErrPreconditionFailed`, bản ghi thừa trong blob khi PUT lặp là chấp nhận được);
`put.after_append` và `put.after_index` giữ vị trí cũ.

- `blob.dedupe_peek` (duration, mặc định 0 = tắt): chờ kết quả đọc tối đa khoảng này trước khi append; nếu key đã tồn tại thì bỏ qua append (PUT lặp không để lại bản ghi thừa). Hết hạn mà chưa có kết quả thì append như thường.
- Số đo mới: `packgw_blob_index_get_seconds_total`/`_count_total`, `packgw_blob_index_set_seconds_total`/`_count_total`, `packgw_blob_index_conflicts_total` (số lần `OmapSetIf` xung đột phải thử lại),
  `packgw_put_register_seconds_total`/`_count_total`. Metric tổng `packgw_blob_index_*` giữ nguyên (nay là thời gian từ sau append tới khi xong index, nên không còn gồm lượt đọc chạy song song).

**Hết hạn.**

- Job chạy mỗi giờ cho mọi bucket (trước: bucket `window: day` chạy mỗi ngày). Khoảng đệm trước khi xoá blob là min(cửa sổ, 1 giờ) (trước: một cửa sổ).
- Blob của cửa sổ W bị xoá ở lần chạy đầu tiên sau (kết thúc W + thời gian lưu + 1 giờ), tức 1–2 giờ sau khi object cuối cùng của cửa sổ hết hạn.
- **Dữ liệu sống tối đa** (chiếm đĩa) tính từ lúc ghi: **thời gian lưu + ~26 giờ** với `window: day` (24 giờ cửa sổ + 1 giờ đệm + tối đa 1 giờ chờ lần chạy),
  **thời gian lưu + ~3 giờ** với `window: hour`. Trước đây với `window: day` là thời gian lưu + tới 3 ngày. GET vẫn trả 404 đúng khi object quá thời gian lưu.
  Khi tính dung lượng (mục 3) cộng thêm ~1 ngày vào số ngày lưu nếu dùng `window: day`; bucket lưu ngắn (1–3 ngày) nên dùng `window: hour`.
- Kiểm tra: `TestExpiryGrace` (cửa sổ ngày và giờ, trước mốc 1 phút blob còn, tại mốc blob bị xoá). Job xoá 229 blob 64 MiB + 200 object index trong 2,16 s;
  PUT object 200-267 KB trong lúc đó không đổi (p99 576 ms so với 610 ms khi không có job).

## 9. Khi hỏng

- Mất 1 host: mọi PG còn 2 bản sao ≥ `min_size`, ghi đọc bình thường; recovery chép lại dữ liệu lên các HDD còn lại và làm chậm ghi.
- Mất 2 host cùng lúc: PG có 2 bản sao trên 2 host đó dừng nhận IO. Gateway chờ librados tới `op_timeout` (30 s) rồi trả 500; nguá»n ghi phải gửi lại.
  Nhờ kiểm tra trùng (`dedupe: check`), gửi lại object đã ghi thành công vẫn nhận 200.
- So với EC 4+2: rep3 chịu được mất 1 host mà không cần host dự phòng, và đọc không phải ghép mảnh.

## 10. Việc tiếp theo

1. Đo trên prod bằng pool `pack.test.data.rep3` riêng (`docs/DEPLOY.md`), nhất là ghi liên tục 10 phút ở 50%/80% tải.
2. Đo `blob.batch_wait` dài hơn 2 ms ở tải vừa (gom được nhiều object hơn mỗi lần ghi HDD, đổi lại thêm độ trễ), và tải cố định của RGW với object 200-267 KB/5 s để so trực tiếp.
3. Chốt số nguá»n ghi và số ngày lưu theo bảng ở mục 3; nếu cần 80.000 nguá»n ghi lâu hơn ~2,6 ngày thì phải thêm đĩa hoặc giảm bitrate.

## 11. Chế độ ack trên SSD

Đo ở tải vừa: độ trễ PUT của gateway và RGW đều bằng một lần commit HDD (~150–190 ms), còn commit SSD chỉ 1–3 ms.
Chế độ `ack: ssd` (tuỳ chọn theo bucket, mặc định `ack: hdd` giữ nguyên hành vi cũ từng byte) trả lời client sau khi dữ liệu đã bền
trên SSD replica 3, rồi ghi xuống HDD sau theo khối lớn tuần tự. Không đổi định dạng bản ghi blob và entry index.

### Cấu hình

```yaml
wal:
  pool: pack.wal            # pool replica 3 trên SSD (crush rule class ssd)
  flush_bytes: 2097152      # flush khi một blob có ngần này byte chờ (mặc định mã 8 MiB; cấu hình dev/khuyến nghị 2 MiB từ vòng 7)
  flush_interval: 1s        # hoặc khi dữ liệu chờ lâu nhất quá ngưỡng này
  max_pending_bytes: 268435456   # trần byte đã ack chưa flush của mỗi gateway (256 MiB)
  pending_wait: 5s          # PUT chờ áp lực ngược (hàng đợi FIFO) tối đa bao lâu trước khi trả 503 SlowDown
  flush_max_bytes: 33554432 # mỗi lần ghi HDD tối đa (32 MiB)
  flush_parallel: 0         # số lần ghi HDD đồng thời tối đa mỗi gateway (0 = không giới hạn)
  release_smooth: 0         # hằng số thời gian lọc nhả ngân sách khi có PUT chờ (0 = nhả ngay; khuyến nghị 4s với max_pending_bytes 512 MiB, mục "Lọc nhả ngân sách")
  lock_ttl: 30s             # thời hạn khoá RADOS trên object WAL (gia hạn mỗi lock_ttl/3)
  recover_interval: 30s     # chu kỳ quét wal.* để khôi phục
buckets:
  - bucket: obj-w2-ssd
    ack: ssd                # hdd (mặc định) | ssd
```

Kiểm tra hợp lệ: `ack: ssd` đòi `wal.pool` và `blob.replica_align ≥ 4096`. Pool dữ liệu phải là replica (pool EC không bật ghi đè,
nên PUT bị từ chối lúc chạy với lỗi rõ ràng; cấu hình không biết loại pool nên không bắt được lúc nạp).

### Luồng ghi

1. Lane gom lô như cũ. Với bucket `ack: ssd`, writer tự theo dõi offset của blob; mỗi lô (đã đệm tới `replica_align`) được ghi vào
   object `wal.<tên blob>` trong pool WAL **đúng tại offset mà lô sẽ nằm trong blob** (ghi theo offset tường minh, không append).
2. WAL commit xong (đủ 3 bản sao đã commit khi PG khoẻ) và khoá WAL còn chắc chắn còn thuê → ghi index như cũ (entry trỏ vị trí cuối cùng
   trong blob HDD) → trả 200.
3. Lỗi ghi WAL: lô đó (và PUT của nó) lỗi, blob được roll như lỗi append hiện tại; vùng đó là lỗ không có index.
4. Flusher (mỗi blob) giữ các lô đã commit WAL trong bộ nhớ (chính bộ đệm lô từ pool đệm, không chép thêm) và ghi xuống blob HDD theo thứ tự,
   liên tục từ mốc đã flush, **một lần ghi lớn mỗi đợt** (tối đa 32 MiB mỗi lần ghi). Blob HDD vì thế luôn có kích thước đúng bằng mốc đã flush.
   Lỗi ghi HDD: thử lại với backoff 100 ms → 5 s, không mất dữ liệu (WAL còn). Blob đã roll và flush hết thì xoá object WAL.
5. Áp lực ngược: tổng byte đã ack chưa flush không vượt `max_pending_bytes`; vượt thì PUT chờ (tôn trọng ctx), quá `pending_wait` thì trả 503 SlowDown
   (cùng đường `s3api.ErrBusy` hiện có). Ngân sách tính theo byte mã hoá của bản ghi (chưa tính phần đệm).

### Luồng đọc

GET đọc blob HDD như cũ. Chỉ với bucket `ack: ssd`: nếu HDD thiếu byte, chưa có blob, hoặc sai crc32c thì đọc cùng offset từ `wal.<tên blob>`;
nếu WAL không còn (vừa flush xong và bị xoá) thì đọc lại HDD một lần. Kiểm crc32c như hiện tại là điều kiện cuối cùng. Chưa có tối ưu
"trả thẳng từ bộ nhớ của gateway đang giữ".

### Bảo đảm độ bền

- Client nhận 200 khi dữ liệu đã commit trên pool WAL (replica 3 trên SSD). Khi PG suy giảm (còn `min_size` bản sao) thì bằng số bản sao đang hoạt động,
  đúng như mọi ghi RADOS khác.
- Mất gateway: dữ liệu đã ack nằm trong WAL, được khôi phục sang HDD (bên dưới). Index đã trỏ đúng vị trí cuối cùng; GET qua WAL cho tới khi khôi phục xong.
- Chủ sở hữu WAL giữ khoá độc quyền RADOS (`LockExclusive`, TTL `lock_ttl`, gia hạn mỗi TTL/3). Gateway chỉ ack lô khi hạn thuê (tính từ lúc BẮT ĐẦU lần
  gia hạn gần nhất, trừ 20% TTL) còn hiệu lực, kiểm sau khi WAL commit. Nhờ đó gateway bị treo/cách ly quá hạn không ack thêm, và mọi lô đã ack đều đã commit
  trước khi người khôi phục có thể lấy khoá, nên người khôi phục luôn thấy chúng. Mất hạn thuê → PUT đó lỗi, writer roll sang blob mới (khoá và WAL mới).
  Gặp EBUSY khi gia hạn (khoá bị lấy thật sự) → flusher bỏ phần chưa flush của blob đó và KHÔNG xoá WAL (người khôi phục đã/đang xử lý).
- Giả định: đồng hồ các nút chạy cùng tốc độ (sai lệch tốc độ ≪ 20% TTL).

### Khôi phục sau crash

Mỗi gateway khi khởi động và mỗi `recover_interval`: liệt kê `wal.*`; với mỗi object lấy được khoá (chủ đã chết hoặc hết hạn; cookie khác chủ nên chủ sống
trả EBUSY), đọc WAL, ghi phần từ **kích thước hiện tại của blob HDD** đến hết WAL xuống blob đúng offset (cùng byte, cùng offset nên idempotent, tiếp tục được nếu
crash giữa chừng), rồi xoá WAL. Hai gateway không khôi phục cùng một WAL vì khoá loại trừ. WAL của bucket không có trong cấu hình thì bỏ qua (cảnh báo);
WAL của cửa sổ đã quá hạn lưu thì chỉ xoá, không tạo lại blob.

Đuôi WAL có thể chứa lô của PUT đã bị từ chối (ghi WAL xong nhưng mất hạn thuê trước khi ack): lô đó cũng được ghi xuống blob nhưng không có index,
y như vùng rác của một append lỗi hiện nay; `tools/rebuild` sẽ nhặt nó nếu key chưa có entry. Đây là hành vi sẵn có của thiết kế blob (xem mục giới hạn của `tools/rebuild`).

### Tắt êm, hết hạn, rebuild

- `Close()` flush hết xuống HDD và xoá WAL (tối đa 25 s trong `packgw`; quá hạn thì bỏ, nhả khoá để người khác khôi phục ngay).
- Job hết hạn xoá `wal.<blob>` (nếu còn) trước khi xoá blob của cửa sổ hết hạn.
- `tools/rebuild` từ chối chạy (trừ `-allow-unflushed-wal`) khi còn object `wal.*` của bucket `ack: ssd`: dữ liệu chưa flush chưa có trong blob HDD, phải
  để gateway khôi phục WAL trước khi quét.

### Metric (`/_packgw/metrics`)

`packgw_wal_write_seconds_total`, `packgw_wal_write_count_total`, `packgw_wal_flush_bytes_total`, `packgw_wal_flush_count_total`, `packgw_wal_flush_seconds_total`,
`packgw_wal_flush_errors_total`, `packgw_wal_pending_bytes` (gauge), `packgw_wal_oldest_pending_seconds` (gauge: tuổi dữ liệu chờ flush lâu nhất),
`packgw_wal_recovered_total`, `packgw_wal_recovered_bytes_total`, `packgw_wal_reads_total` (GET phải đọc từ WAL), `packgw_wal_backpressure_total` (PUT bị chặn vì áp lực ngược).
Vòng 7 thêm cho GET: `packgw_get_stat_ms_*` (tra index), `packgw_get_read_ms_*` (đọc blob), `packgw_get_hdd_reads_total` (số lần đọc blob HDD), và gauge `packgw_wal_flush_active` (số lần ghi HDD của flusher đang chạy).

### Áp lực ngược: chẩn đoán đuôi (vòng 5)

Đo bằng ô P2 ngắn (256 kết nối, 40 s, `ack: ssd`, W2 trừ khi ghi khác) qua `bench/r5-diag.sh` (đổi khoá cấu hình, chạy một ô, in histogram chênh lệch bằng `bench/r5-hist.py`). Metric mới: `packgw_wal_gate_wait_ms_*`, `packgw_wal_flush_write_ms_*`, `packgw_wal_flush_write_kib_*`, `packgw_blob_lane_wait_ms_*`, `packgw_blob_roll_ms_*`, `packgw_wal_write_ms_*`, `packgw_wal_gate_waiters`, `packgw_wal_gate_used_bytes`.

1. **`objecter_inflight_op_bytes` (mặc định 100 MiB) của librados dùng chung.** Flush HDD lớn giữ ngưỡng vài giây nên thao tác nhỏ trên SSD (ghi WAL, omap index) xếp sau. Nâng `rados.inflight_op_bytes` lên 1 GiB (mặc định mới, 0 = mặc định Ceph): p99 thao tác SSD từ 2-4 s còn 32-64 ms (số của agent trước, cụm cũ).
2. **Gate FIFO nghiêm ngặt** (`internal/blob/wal.go`): PUT chờ gần như đều nhau thay vì vài PUT chờ rất lâu.
3. **Đuôi 10-20 s: `Exists` trên HDD nằm trên đường găng của làn (đã kiểm chứng ở vòng 5).** Mỗi lần blob đầy (16 MiB, tức vài chục object ở làn nóng) làn gọi `Stat` trên blob HDD sắp tạo; HDD đang bận ghi flush (p50 2-5 s) nên làn đứng 10-20 s. Hai ô cùng điều kiện (cụm mới, 256 kết nối, 40 s, W2): có `prefetchNext` 470 obj/s, p99 1.858 ms, p99,9 15.292 ms, max 19,8 s (11 PUT chờ làn > 10 s); tắt prefetch 517 obj/s, p99 4.342, p99,9 14.288. Prefetch không giúp vì làn nóng đầy blob trong ~0,2 s, kiểm tra ngầm không kịp. Sửa: chỉ kiểm tra tồn tại ở blob đầu của writer (bộ nhớ seq có thể cũ); các lần roll sau seq chỉ do chính writer tăng và ID instance duy nhất mỗi lần chạy nên blob seq+1 không thể có sẵn. `prefetchNext` đã bỏ. Sau sửa: 486 obj/s, p50 416, p99 1.662, p99,9 2.187, max 2,4 s; `packgw_blob_roll_ms` trung bình 18,6 ms, tối đa trong 100 ms.
4. **Giảm ngân sách pending / khối flush: không tốt hơn.** Cùng cụm, W2 P2 40 s, sau sửa (3): `max_pending_bytes` 256 MiB -> 486 obj/s p99 1.662; 128 MiB -> 393 obj/s p99 1.737; 64 MiB -> 316 obj/s p99 2.562 (trước sửa 3) và 280 obj/s p99 2.803 kèm 18 lần 503 (64 MiB + khối 4/8 MiB); 32 MiB -> 279 obj/s p99 1.903; khối flush `flush_bytes 4 MiB / flush_max_bytes 8 MiB` ở 256 MiB: 455 obj/s p99 1.805. Pending nhỏ chỉ đổi thông lượng lấy p99 gần bằng nhau: HDD cần nhiều thao tác ghi song song để no tải, nên giữ 256 MiB. Giả thuyết "khối nhỏ thả ngân sách đều hơn" không đúng: ghi HDD p50 vẫn 4-5 s ở khối 4 MiB vì HDD bão hoà, không phải vì khối lớn.
5. **Hàng đợi chờ là tất yếu ở vòng kín 256 kết nối**: tốc độ nhận = tốc độ xả HDD nên thời gian chờ trung bình = 256 / thông lượng (W2 ~0,5 s, W30 ~7,4 s). Với W30 (~28-35 obj/s) con số này vượt `pending_wait` 5 s nên trước đây trả hàng nghìn 503; nâng `pending_wait` lên 30 s (dev) cho 0 lần 503 và p99 ~20 s so với 56 s của RGW. Mặc định mã vẫn 5 s (503 SlowDown bảo vệ khi quá tải thật).
6. Tham số mới (mặc định không đổi hành vi): `wal.flush_max_bytes` (khối ghi HDD tối đa, mặc định 32 MiB), `wal.flush_parallel` (số lần ghi HDD đồng thời tối đa mỗi gateway, hàng chờ FIFO, mặc định 0 = không giới hạn). Gate dùng chung cho mọi bucket của một gateway (một `Manager`), hàng chờ FIFO toàn cục nên bucket chậm (W30) làm chậm bucket khác ở mức tỉ lệ byte, không chặn hẳn. `ack: hdd` không đổi.
7. **Lỗi 500 ở WMIX và 1 lần 503 ở W30 (nguyên nhân khả dĩ nhất, hết lỗi sau sửa; chưa chứng minh trực tiếp bằng trace thao tác).** Log gateway: `put that bai ... rados: ret=-110, Connection timed out` (thao tác quá `rados_osd_op_timeout` 30 s) ở `obj-w30-ssd`, 2-5 PUT cùng lúc ở một gateway; cùng lúc `ceph health` báo `SLOW_OPS ... osd.5 (HDD) blocked for 43 sec`. Nghi phạm là cũng một `Stat` HDD nhưng ở blob **đầu tiên** của writer (làn mới, ví dụ lúc W30 trong WMIX bắt đầu): HDD đang bận ghi flush của W2/W5 nên Stat đợi quá 30 s. Sửa: `blob.InstanceUnique` (bật khi `instance_id` do gateway tự sinh, tức mặc định): ID duy nhất mỗi lần chạy nên bỏ hẳn Stat HDD ở `ack: ssd`; `instance_id` đặt tay vẫn kiểm tra như cũ. Kiểm chứng: P2 W30 và WMIX lặp lại ba lần sau sửa (`r5-p2b`): 0 lỗi, 0 lần 503 (trước sửa: 3 lỗi 500/503 trong 6 ô). `ack: hdd` không đổi.

### Pacing ở ngưỡng mềm (vòng 6): đã thử, đã bỏ

Chẩn đoán P1 W2 (64 kết nối vòng kín, 3 lần xen kẽ RGW/S3, mẫu metric 200 ms): S3 p99 856 / 889 / 915 ms so với RGW 533 / 542 / 547 ms (p50 34-36 so với 288-293 ms, object/s 437-489 so với 210-217). Pending của 3 gateway chạm trần 3 x 256 MiB ngay giây thứ 5 và ở đó suốt ô; histogram `gate_wait` hai đỉnh (57% PUT qua ngay <= 1 ms, 43% chờ 50 ms-2 s, trung bình 104 ms, p99 <= 1 s); mỗi lần flush HDD xong (8-16 MiB, p50 ghi 4-5 s) nhả cho vài chục PUT cùng lúc. Nguyên nhân đuôi là gate nhả theo đợt khi pending chạm trần, không phải đợt hấp thụ ban đầu (chỉ ~5 s).

Thiết kế thử: trước `gate.acquire`, mỗi PUT n byte chờ `(used + sleeping + n - soft) / drain` (tối đa `pace_max_delay`), với `soft = pace_soft_ratio x max_pending_bytes`, `sleeping` = byte các PUT đang pacing (hàng đợi ảo, nên lịch nhận hội tụ về tốc độ xả), `drain` = EWMA byte/s của flusher đo khi gate dùng > soft/2. Gate FIFO vẫn là chặn cứng.

Kết quả (S3 W2, P1 64 kết nối, 60 s, mỗi dòng một ô; không pacing: 437-489 object/s, p99 856-915 ms):

| Ô | cấu hình | object/s | p50 / p99 ms |
| --- | --- | --- | --- |
| t1 | soft 0,5, trần 2 s | 321 / 354 | 88 / 1.548; 81 / 1.523 |
| t2 | soft 0,25, trần 2 s | 313 | 119 / 1.445 |
| t3 | soft 0,75, trần 2 s (ước lượng 500 ms, alpha 0,3) | 387 | 89 / 933 |
| t4 | soft 0,9, trần 2 s | 424 | 82 / 720 |
| t5, t9, t10 | soft 0,9, trần 400 ms | 443 / 338 / 343 | 95 / 416; 168 / 418; 171 / 416 |
| t6 | như t5 + `flush_bytes` 4 MiB, `flush_max_bytes` 4 MiB | 310 | 200 / 418 |
| t7 | soft 0,9, trần 200 ms | 337 | 212 / 653 |
| t8 | soft 0,9, trần 100 ms | 344 | 118 / 903 |
| u1, u2 | soft 0,9, trần 400 ms, P2 (256 kết nối) | 345 / 327 | 678-746 / 1.908-2.079 |

Kết luận: cấu hình tốt nhất (soft 0,9, trần 400 ms) đưa p99 P1 W2 xuống ~417 ms (thấp hơn RGW 23%, chưa đạt -50%) nhưng object/s giảm 22-30% ở P1 và 30% ở P2 (494 -> 327-345, p99 1.772 -> 1.9-2,1 s). Giữ pending quanh ngưỡng mềm làm HDD nhận ít việc song song hơn; ngưỡng thấp (0,25-0,5) xấu hơn cả thông lượng lẫn p99 (p99 chạm trần pacing do ước lượng tốc độ xả nhiễu, vì flush hoàn thành theo cục 8-32 MiB). Khối flush nhỏ (4 MiB) cũng không giúp. Không đạt điều kiện giữ (P2 không giảm quá 5% object/s), nên **bỏ cả mã pacing**; code đường ghi giữ nguyên như vòng 5. Số thô: `bench/results/r6-t*.jsonl`, `r6-u*.jsonl`, `r6-p1d*.jsonl`; công cụ `bench/r6-try.sh`.

### Khối flush và GET p99 (vòng 7)

`wal.flush_bytes` là **ngưỡng kích hoạt** một lần flush (cùng `flush_interval`); `wal.flush_max_bytes` là **trần** byte mỗi lần ghi HDD. Ở nhịp cố định (pending vài chục MiB) kích thước mỗi lần ghi xấp xỉ `flush_bytes`; ở bão hoà (pending đầy) flusher gộp tới `flush_max_bytes`. G2 W2 (PUT nhịp 80% + 10% GET trên key cũ) có GET p99 ~100 ms ở 8 MiB, 70 ms ở 4 MiB, 63-67 ms ở 2 MiB, mà đuôi nằm trọn trong một lần đọc rados trên HDD (index 0,1 ms, 1 lần đọc HDD mỗi GET). Đặt `flush_bytes` 2 MiB và giữ `flush_max_bytes` 32 MiB: P2 W2 không đổi (so cùng phiên -3%), nhưng ở nhịp cố định ghi HDD tăng từ ~1,7-1,9 lên 2,7-3,1 IO/object và HDD bận từ 31-47% lên 69-71%. Đặt cả `flush_max_bytes` 2 MiB làm P2 mất 28%. `flush_parallel` 1-2, tắt `balance_reads` và đọc hedge không giúp (`docs/REPORT-prodlike.md` mục 19). Chưa đo L1/L2 với khối nhỏ.

### Lọc nhả ngân sách `wal.release_smooth` (vòng 9)

Ở vòng kín bão hoà (P1) pending chạm trần; ghi HDD xong theo cục (chu kỳ commit BlueStore ~0,5 s, các khoảng lặng >= 0,4 s trùng nhau giữa ba gateway), nên `gate.release` nhả byte theo đợt và cả nhóm PUT chờ được đánh thức rồi quay lại cùng lúc: PUT hoặc qua ngay (~37 ms) hoặc chờ tới ~900 ms (p99). Lưới `flush_parallel` x `flush_max_bytes` không hạ p99 mà giữ thông lượng (`docs/REPORT-prodlike.md` mục 21.2).

Thiết kế: `gate` có hằng số thời gian `smooth` (`WALParams.ReleaseSmooth`, khoá `wal.release_smooth`, 0 = tắt, mặc định). Khi `release(n)` mà **đang có PUT xếp hàng**, n byte vào `held` (vẫn tính là `used`) và một timer 5 ms nhả `held x (1 - e^(-dt/smooth))` rồi `dispatch()`; khi hàng chờ rỗng (hoặc `held` < 64 KiB) nhả hết ngay, và `acquire` đường nhanh cũng trả `held` về trước. Đây là bộ lọc thông thấp bậc một của quá trình nhả credit: bảo toàn dòng nên thông lượng bền vững không đổi, chỉ giữ lại ~ tốc độ xả x tau byte nên trần hiệu dụng thấp đi chừng đó (bù bằng `max_pending_bytes` 512 MiB). Không thêm trễ theo từng PUT, không có ngưỡng mềm (khác pacing vòng 6). **Bảo đảm độ bền không đổi**: `held` chỉ là ngân sách RAM/gate; credit vẫn chỉ được trả sau khi `flushWrite` thành công trên HDD (`flusher.flushWrite` không đổi), WAL chỉ xoá khi blob flush hết, khôi phục WAL mồ côi không đổi. Chọn `release_smooth: 4s`, `max_pending_bytes: 512 MiB`: P1 W2 p99 ~900 -> ~290 ms (RGW ~520), object/s không giảm; P2/P4/G2/thử lỗi không xấu đi (mục 21). tau 1-2 s: p99 ~370; tau 6 s kém hơn 4 s; tau 4 s ở trần 256 MiB mất 12% object/s. Lưu ý: trần lớn hơn kéo dài pha nạp đầy bộ đệm nên số P1/P2 của ô 60 s đẹp hơn một phần; tốc độ bão hoà bền vững vẫn ~430-490 object/s ở W2.

### Giới hạn đã biết

- **Toàn bộ dữ liệu của bucket `ack: ssd` đi qua SSD một lần** (ghi 3 bản sao): hao mòn SSD (DWPD) và băng thông ghi SSD là điều kiện triển khai. Ví dụ ghi 1 GB/s
  vào bucket này là 3 GB/s ghi vật lý lên SSD và ~86 TB/ngày logic (260 TB/ngày vật lý); phải tính theo TBW của SSD và số OSD SSD.
- Dung lượng SSD cần ≈ số blob đang mở × kích thước blob × 3 (blob đang mở = số lane × số cửa sổ đang ghi × số gateway; WAL xoá ngay khi blob roll và flush xong,
  nên giá trị này là mức tối đa, thường thấp hơn nhiều vì flusher xả mỗi `flush_interval`). Trần cứng theo gateway là `max_pending_bytes × 3`.
- Mỗi blob mở có một object WAL (một lock, một goroutine flusher, một goroutine gia hạn): với `lanes: 16` × số bucket ssd × số gateway là vài chục tới vài trăm object, không đáng kể cho RADOS.
- Chưa hỗ trợ pool EC làm pool dữ liệu; chuyển bucket từ `ssd` về `hdd` khi còn WAL chưa flush sẽ làm GET không còn fallback qua WAL (chờ vài giây cho flusher xả hết, hoặc để khôi phục xử lý).
- Hai pool (index, WAL) và HDD không có giao dịch chung: nếu gateway chết sau khi ghi WAL nhưng trước khi ghi index thì lô đó là rác không có index (như mục 9 hiện nay).
- GET của object vừa ack luôn phải đọc WAL cho tới khi flush (≤ `flush_interval` + thời gian ghi HDD); tối ưu trả từ bộ nhớ chưa làm.

### Kết quả trên Ceph thật (vòng 4, `docs/REPORT-prodlike.md` mục 16)

- Thiết kế chạy đúng như mô tả: PUT trả 200 sau WAL + index (p50 11–16 ms ở W2/W5, WAL ghi trung bình 3,5–5 ms), flush xong sau ~1–2 s, GET ngay sau PUT đọc từ WAL (cả 2.498/2.503 lần), 6 lần giết/dừng gateway không mất key nào, gateway khác thu hồi WAL sau ~38 s (`lock_ttl` + chu kỳ quét).
- Không tìm thấy lỗi trong code WAL, không đổi code. Khác với phần "Giới hạn đã biết": **object WAL của blob đang mở giữ cả dữ liệu đã flush tới khi blob roll**, nên dung lượng SSD cần ≈ số blob mở × 16 MiB × 3, không phải chỉ phần chờ flush (đo: pool `pack.wal` raw đỉnh 126–453 MiB ở nhịp cố định, 4,9 GiB ở vòng kín WMIX).
- Ở tải vòng kín bão hoà HDD (W30), áp lực ngược chờ quá `pending_wait` 5 s và trả 503 `SlowDown` (717–833 mỗi lần chạy 60 s ở S3); ở nhịp cố định không có 503.
