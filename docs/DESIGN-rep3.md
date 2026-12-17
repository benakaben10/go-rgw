# Thiết kế packgw chỉ dùng replica 3

Ngày chốt: 2026-12-16 (cập nhật số đo clip 2 s/5 s/30 s cùng ngày). Người dùng chọn chỉ chạy pool dữ liệu replica 3, không dùng EC.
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

Giả định: camera ghi 3 MB / 30 s (2.880 object/ngày = 8,64 GB/ngày), lấp đầy tối đa 75% dung lượng thô,
chưa trừ dữ liệu RGW đang có trên cùng HDD.

- Thô 7,2 PB → dùng được 5,4 PB thô → **1,8 PB dữ liệu thật** sau replica 3.
- Mỗi camera tốn 25,9 GB thô/ngày.

| Thời gian lưu | Số camera tối đa |
| --- | --- |
| 1 ngày | 208.000 |
| 3 ngày | 69.400 |
| 7 ngày | 29.800 |
| 15 ngày | 13.900 |
| 30 ngày | 6.900 |
| 45 ngày | 4.600 |

**80.000 camera chỉ giữ được ~2,6 ngày** trên toàn bộ cụm. Công thức để tính lại:
`camera = dung_lượng_thô × 0,75 / (MB_mỗi_object × 2.880 × 3 × số_ngày)`.

## 4. Băng thông ghi trên prod

- 80.000 camera = 8 GB/s (64 Gbps) dữ liệu vào; HDD phải ghi 24 GB/s thô = **~67 MB/s liên tục mỗi HDD**, chưa kể DB/WAL trên cùng đĩa.
- Đo trên cụm giả lập: 58 MB/s cho 6 HDD rep3 → quy lên 360 HDD ≈ 3,5 GB/s ≈ **35.000 camera ở 100% tải, ~24.000 ở 70%**.
- `osd bench` của prod ghi nhanh hơn HDD giả lập ~3 lần, nên con số thật có thể cao hơn, nhưng chưa đo. Cần đo trên prod trước khi hứa 80.000 camera.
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
      max_object_size: 8388608        # clip 30 s nặng 2–4 MB
      max_inflight_puts: 1024         # số PUT đồng thời
      max_inflight_bytes: 1073741824  # RAM đệm body tối đa 1 GiB mỗi instance, cấp theo kích thước clip
    blob:
      lanes: 4                        # 8/16 làn không nhanh hơn, tốn nhiều lần ghi HDD hơn (mục 8)
      batch_bytes: 4194304            # lô 4 MiB (mặc định của code: 1 MiB), đo ở mục 8
    buckets:
      - bucket: ...
        data_pool: pack.data.rep3
        max_blob_mib: 16

HAProxy: `maxconn` mỗi gateway 256 cho bucket clip 2 s/5 s, 64 cho bucket clip 30 s (`deploy/test/haproxy.cfg`).
Bộ nhớ: `max_inflight_bytes` chỉ tính bộ đệm body; RSS đo được lúc cao điểm ≈ 2,2 lần giá trị này (2.218 MiB với 256 clip 30 s cùng lúc trên một instance),
nên giới hạn bộ nhớ của container đặt ≥ 2,5 GiB khi `max_inflight_bytes` là 1 GiB.

Không đổi BlueStore.

## 6. Kích thước blob

- 16 MiB: đã đo, GET p99 object 100 KB thấp hơn RGW 35%. Với object 3 MB, mỗi blob chứa ~5 object:
  80.000 camera tạo ~41 triệu blob/ngày (RGW: 230 triệu object/ngày).
- 64 MiB: ~10 triệu blob/ngày, ít object và ít thao tác xoá hơn 4 lần. Đã đo với clip 30 s (2–4 MB): PUT không đổi (55,2 so với 56,9 MB/s),
  nhưng GET nguội p99 2.236 ms so với 1.708 ms của blob 16 MiB (+31%, gần bằng RGW 2.406 ms). **Giữ 16 MiB cho cả ba cỡ clip.**

## 7. Clip 2 s, 5 s và 30 s

Cùng bitrate (2–4 MB / 30 s ≈ 0,1 MB/s), độ dài clip chỉ đổi kích thước và số object, không đổi số byte ghi:

| Clip | Kích thước | Object / camera / ngày | PUT/s cho 10.000 camera | Object mỗi blob 16 MiB | Khoá index / camera / ngày |
| --- | --- | --- | --- | --- | --- |
| 2 s | 130–270 KB | 43.200 | 5.000 | ~80 | 43.200 |
| 5 s | 330–670 KB | 17.280 | 2.000 | ~32 | 17.280 |
| 30 s | 2–4 MB | 2.880 | 333 | ~5 | 2.880 |

Thiết kế xử lý từng cỡ như sau:

- **Bộ nhớ đệm PUT cấp theo kích thước clip** (`internal/s3api/putbuf.go`): lớp luỹ thừa 2 từ 64 KiB tới `max_object_size`.
  Clip 2 s chiếm 256 KiB, clip 5 s chiếm 512 KiB–1 MiB, clip 30 s chiếm 4 MiB. Trước đây mọi PUT chiếm nguyên `max_object_size` (8 MiB),
  nên 1 GiB RAM chỉ nhận được 128 PUT cùng lúc; nay nhận được 4.096 clip 2 s hoặc 256 clip 30 s.
  Giới hạn bằng `limits.max_inflight_bytes`; vượt thì trả 503 SlowDown.
- **Gom lô** (`blob.batch_bytes` 4 MiB hoặc 2 ms): clip 2 s và 5 s được gom nhiều object vào một lần ghi HDD khi hàng đợi đủ dài
  (tải cao: 4,6–11 clip 2 s mỗi lần ghi; tải 50%: chỉ 1–2,3, xem bảng dưới); clip 30 s mỗi object là một lần ghi, giống RGW.
- **Index**: mỗi camera mỗi ngày một object omap. Clip 2 s tạo 43.200 khoá/ngày, dưới ngưỡng cảnh báo 200.000 khoá của Ceph.
  Dung lượng index ~100 MiB cho mỗi triệu object mỗi bản sao: 10.000 camera clip 2 s lưu 30 ngày ≈ 1,3 TiB mỗi bản sao (3,9 TiB thô trên SSD);
  clip 30 s cùng điều kiện ≈ 84 GiB mỗi bản sao.
- **Key**: `{camera}/{yyyymmddhhmmss}/{rest}` phân biệt được clip 2 s vì thời gian tính tới giây. Hai clip trùng camera và trùng giây bắt đầu
  phải khác phần `{rest}`.
- **Bucket**: nên tách mỗi độ dài clip một bucket (thời gian lưu, kích thước blob và số liệu theo dõi riêng). Chung một bucket vẫn chạy được.

Số đo trên cụm giả lập prod (6 HDD, 3 gateway, 2026-12-16; đầy đủ ở `docs/REPORT-prodlike.md` mục 11):

| | Clip 2 s | Clip 5 s | Clip 30 s |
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

- Tải cố định: cả sáu lần theo kịp nhịp suốt 10 phút, 0 lỗi, 0 lần 503, không có backlog tăng dần; ở 80% clip 5 s và 30 s có đỉnh p99 rời rạc.
- Ghi: gateway hơn RGW rõ khi nhiều kết nối (clip 2 s, c=256: +30% object/s, ít hơn 43% số lần ghi HDD); ở c=64 với clip 2 s gateway chậm hơn RGW 15–18%; clip 5 s và 30 s ngang RGW.
- Ở tải vừa (50%) gateway gom được ít nên **tốn nhiều lần ghi HDD hơn RGW** với clip 2 s và 5 s (RGW: ~4,5 và ~6,7 lần mỗi object). Lợi thế ít lần ghi chỉ có ở tải cao.
- Đọc nguội: gateway p99 thấp hơn RGW 21–29% ở cả ba cỡ. Số object RADOS và hết hạn: gateway tốt hơn như mục 2.
- Mọi số ghi đo trên HDD giả lập với write cache tắt (cận dưới); mỗi ô 1–2 lần chạy, sai số giữa các lần 10–25%.

## 8. Tối ưu luồng ghi và hết hạn

Nhánh `write-lc-opt` (đã merge vào main) đổi hai chỗ; số đo ở `docs/REPORT-prodlike.md` mục 11.5 và 11.7.

**Luồng ghi.** Mỗi instance có `blob.lanes` làn ghi cho mỗi bucket; mỗi làn append nối tiếp, mỗi lần một lô ≤ `blob.batch_bytes`.

- Chọn làn ít việc nhất (`pickLane`) thay cho xoay vòng: ở vòng kín (c=64, c=256) không khác biệt đo được; ở tải vừa PUT vào làn rảnh nên không phải chờ lần append trước.
- Với 4 làn × lô 1 MiB, một gateway tự giới hạn ở ~130 object/s clip 2 s và ~58 object/s clip 5 s (RGW: 207–243 và 121) dù HDD chưa đầy.
  **Lô 4 MiB gỡ giới hạn này**: 171–278 object/s clip 2 s, 102–106 clip 5 s trên một gateway, và là cấu hình tốn ít lần ghi HDD nhất ở mọi nhóm đo.
- 8 hoặc 16 làn: thông lượng không hơn 4 làn × 4 MiB ngoài vài ô, p99 xấu đi với clip 5 s và 30 s, và mỗi object thành một lần ghi riêng
  (clip 2 s, 16 làn: 7,4–7,9 lần ghi HDD mỗi object so với 4,5 của RGW). Ở tải mở 50% clip 2 s, 16 làn giảm p50 ~16% (267–325 so với 363–379 ms) nhưng p99 như nhau và HDD ghi nhiều hơn 48% số lần.
- **Mặc định: `lanes: 4`, `batch_bytes: 4194304`** cho cả ba cỡ clip.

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
  PUT clip 2 s trong lúc đó không đổi (p99 576 ms so với 610 ms khi không có job).

## 9. Khi hỏng

- Mất 1 host: mọi PG còn 2 bản sao ≥ `min_size`, ghi đọc bình thường; recovery chép lại dữ liệu lên các HDD còn lại và làm chậm ghi.
- Mất 2 host cùng lúc: PG có 2 bản sao trên 2 host đó dừng nhận IO. Gateway chờ librados tới `op_timeout` (30 s) rồi trả 500; camera phải gửi lại.
  Nhờ kiểm tra trùng (`dedupe: check`), gửi lại object đã ghi thành công vẫn nhận 200.
- So với EC 4+2: rep3 chịu được mất 1 host mà không cần host dự phòng, và đọc không phải ghép mảnh.

## 10. Việc tiếp theo

1. Đo trên prod bằng pool `pack.test.data.rep3` riêng (`docs/DEPLOY.md`), nhất là ghi liên tục 10 phút ở 50%/80% tải.
2. Đo `blob.batch_wait` dài hơn 2 ms ở tải vừa (gom được nhiều clip hơn mỗi lần ghi HDD, đổi lại thêm độ trễ), và tải cố định của RGW với clip 2 s/5 s để so trực tiếp.
3. Chốt số camera và số ngày lưu theo bảng ở mục 3; nếu cần 80.000 camera lâu hơn ~2,6 ngày thì phải thêm đĩa hoặc giảm bitrate.

## 11. Chế độ ack trên SSD

Đo ở tải vừa: độ trễ PUT của gateway và RGW đều bằng một lần commit HDD (~150–190 ms), còn commit SSD chỉ 1–3 ms.
Chế độ `ack: ssd` (tuỳ chọn theo bucket, mặc định `ack: hdd` giữ nguyên hành vi cũ từng byte) trả lời client sau khi dữ liệu đã bền
trên SSD replica 3, rồi ghi xuống HDD sau theo khối lớn tuần tự. Không đổi định dạng bản ghi blob và entry index.

### Cấu hình

```yaml
wal:
  pool: pack.wal            # pool replica 3 trên SSD (crush rule class ssd)
  flush_bytes: 8388608      # flush khi một blob có ngần này byte chờ (8 MiB)
  flush_interval: 1s        # hoặc khi dữ liệu chờ lâu nhất quá ngưỡng này
  max_pending_bytes: 268435456   # trần byte đã ack chưa flush của mỗi gateway (256 MiB)
  pending_wait: 5s          # PUT chờ áp lực ngược tối đa bao lâu trước khi trả 503 SlowDown
  lock_ttl: 30s             # thời hạn khoá RADOS trên object WAL (gia hạn mỗi lock_ttl/3)
  recover_interval: 30s     # chu kỳ quét wal.* để khôi phục
buckets:
  - bucket: clip-2s-ssd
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

### Giới hạn đã biết

- **Toàn bộ dữ liệu của bucket `ack: ssd` đi qua SSD một lần** (ghi 3 bản sao): hao mòn SSD (DWPD) và băng thông ghi SSD là điều kiện triển khai. Ví dụ ghi 1 GB/s
  vào bucket này là 3 GB/s ghi vật lý lên SSD và ~86 TB/ngày logic (260 TB/ngày vật lý); phải tính theo TBW của SSD và số OSD SSD.
- Dung lượng SSD cần ≈ số blob đang mở × kích thước blob × 3 (blob đang mở = số lane × số cửa sổ đang ghi × số gateway; WAL xoá ngay khi blob roll và flush xong,
  nên giá trị này là mức tối đa, thường thấp hơn nhiều vì flusher xả mỗi `flush_interval`). Trần cứng theo gateway là `max_pending_bytes × 3`.
- Mỗi blob mở có một object WAL (một lock, một goroutine flusher, một goroutine gia hạn): với `lanes: 16` × số bucket ssd × số gateway là vài chục tới vài trăm object, không đáng kể cho RADOS.
- Chưa hỗ trợ pool EC làm pool dữ liệu; chuyển bucket từ `ssd` về `hdd` khi còn WAL chưa flush sẽ làm GET không còn fallback qua WAL (chờ vài giây cho flusher xả hết, hoặc để khôi phục xử lý).
- Hai pool (index, WAL) và HDD không có giao dịch chung: nếu gateway chết sau khi ghi WAL nhưng trước khi ghi index thì lô đó là rác không có index (như mục 9 hiện nay).
- GET của object vừa ack luôn phải đọc WAL cho tới khi flush (≤ `flush_interval` + thời gian ghi HDD); tối ưu trả từ bộ nhớ chưa làm.
