# Thiết kế packgw chỉ dùng replica 3

Ngày chốt: 2026-12-16. Người dùng chọn chỉ chạy pool dữ liệu replica 3, không dùng EC.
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
Chưa đo: tải cố định 10 phút của **packgw rep3** (báo cáo chỉ có gw EC và RGW rep3), và blob 64 MiB cho object 2–4 MB.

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
      max_object_size: 8388608     # object 2–4 MB
      max_inflight_puts: 64        # RAM đệm tối đa ~512 MiB mỗi instance
    blob:
      lanes: 4
    buckets:
      - bucket: ...
        data_pool: pack.data.rep3
        max_blob_mib: 16

Không đổi BlueStore.

## 6. Kích thước blob

- 16 MiB: đã đo, GET p99 object 100 KB thấp hơn RGW 35%. Với object 3 MB, mỗi blob chứa ~5 object:
  80.000 camera tạo ~41 triệu blob/ngày (RGW: 230 triệu object/ngày).
- 64 MiB: ~10 triệu blob/ngày, ít object và ít thao tác xoá hơn 4 lần; ảnh hưởng tới GET object 2–4 MB chưa đo.
  Nên đo trước khi chọn cho bucket camera object lớn.

## 7. Khi hỏng

- Mất 1 host: mọi PG còn 2 bản sao ≥ `min_size`, ghi đọc bình thường; recovery chép lại dữ liệu lên các HDD còn lại và làm chậm ghi.
- Mất 2 host cùng lúc: PG có 2 bản sao trên 2 host đó dừng nhận IO. Gateway chờ librados tới `op_timeout` (30 s) rồi trả 500; camera phải gửi lại.
  Nhờ kiểm tra trùng (`dedupe: check`), gửi lại object đã ghi thành công vẫn nhận 200.
- So với EC 4+2: rep3 chịu được mất 1 host mà không cần host dự phòng, và đọc không phải ghép mảnh.

## 8. Việc tiếp theo

1. Đo trên prod bằng pool `pack.test.data.rep3` riêng (`docs/DEPLOY.md`), nhất là ghi liên tục 10 phút ở 50%/80% tải.
2. Đo tải cố định 10 phút cho packgw rep3 trên cụm dev, và so blob 16 MiB với 64 MiB cho object 2–4 MB.
3. Chốt số camera và số ngày lưu theo bảng ở mục 3; nếu cần 80.000 camera lâu hơn ~2,6 ngày thì phải thêm đĩa hoặc giảm bitrate.
