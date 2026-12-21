# Báo cáo kết luận: gateway `packgw` so với RGW cho object nhỏ (200 KB đến 4 MB)

Ngày: 2026-12-21. Nguồn số: `docs/REPORT-prodlike.md` (mục 17-23), `docs/FINAL-SUMMARY.md`, `docs/TEST-PLAN.md`.
Đây là bản kết luận cho người quyết định; chi tiết từng vòng đo nằm ở các tài liệu trên.

## 1. Kết luận một đoạn

Với tải object nhỏ (90% ghi, 10% đọc, nguồn ghi gửi theo nhịp cố định), gateway **hơn RGW rõ ở độ trễ PUT, công suất PUT và hết hạn (LC)**; **ngang RGW ở GET**. Cái giá: HDD bận hơn ở cấu hình `flush_bytes` 2 MiB, SSD phải ghi 3 bản sao mỗi byte, gateway không hỗ trợ lifecycle theo prefix/tag, và dữ liệu đã trả lời 200 nhưng chưa flush sẽ mất nếu mất điện cả pool SSD WAL. Mọi số đo ở **cụm thử** (6 HDD giả lập + 3 SSD tmpfs, một host), **chưa đo trên cụm production**.

## 2. Phạm vi và cách đo

- So sánh 3 gateway (HAProxy đứng trước, kết thúc TLS) với 3 RGW (TLS trực tiếp cổng 443), cùng cụm, cùng khối lượng byte, các ô xen kẽ trong cùng phiên.
- Bốn tải theo dung lượng object: W2 (200-267 KB), W5 (500-667 KB), W30 (3-4 MB), WMIX (trộn ba cỡ trên theo tỉ lệ 15 : 6 : 1).
- Pool dữ liệu replica 3; pool WAL replica 3 trên SSD; chỉ xét replica 3 (không EC).
- Tiêu chí do người dùng đặt: PUT p99 thấp hơn RGW ít nhất 50% và rps cao hơn; LC nhanh hơn (trả đĩa nhanh hơn ít nhất 5 lần, p99 PUT lúc xoá tăng không quá 20%); dùng hết hiệu năng HDD/SSD có chừa phần cho LC.

## 3. Kết quả

### 3.1 PUT

| Phép đo | W2 | W5 | W30 | WMIX |
| --- | --- | --- | --- | --- |
| Nhịp 80%: p99 RGW / gateway (ms) | 307 / 18 | 301 / 24 | 373 / 73 | 492 / 64 |
| Nhịp 50%: p99 RGW / gateway (ms) | 241 / 18 | 254 / 25 | 250 / 76 | 306 / 66 |
| Công suất tối đa, 256 kết nối: object/s RGW / gateway | 219 / 481 | 111 / 183 | 16,4 / 28,0 | 122 / 186 |
| Công suất tối đa: p99 RGW / gateway (ms) | 6.276 / 1.943 | 13.210 / 3.190 | 63.621 / 14.911 | 11.898 / 3.471 |
| 64 kết nối, trạng thái bền: p99 RGW / gateway (ms) | 487 / 215 | 1.720 / 564 | 17.997 / 2.948 | 1.353 / 642 |

- Nhịp cố định (đúng kiểu tải thật): p99 thấp hơn 70-94%, vượt ngưỡng 50%.
- Công suất tối đa gấp 1,5-2,2 lần RGW.
- 64 kết nối, trạng thái bền: object/s gấp 1,6-1,9 lần, p99 thấp hơn 53-84%.
- 0 lỗi, 0 lần 503 ở mọi ô nghiệm thu.

### 3.2 GET

| Phép đo | Kết quả |
| --- | --- |
| GET nguội (G1), p99 RGW / gateway | W2 328-354 / 152-158 ms; W5 647-696 / 286-321 ms; W30 1.646-3.160 / 1.548-2.392 ms (chỉ nhỉnh hơn 5-25%) |
| GET lúc đang ghi (G2), p99 | W2 gateway 63-70 ms so RGW 69-76 ms (ngang); WMIX gateway 121-149 ms so RGW 193 ms (thấp hơn 23-37%) |

Kết luận: GET ngang hoặc hơn nhẹ, không phải điểm mạnh. Tỉ lệ đọc 10% nên ảnh hưởng thấp.

### 3.3 LC (hết hạn)

**L1: xoá một ngày dữ liệu lúc cụm rảnh (6 GiB logic)**

| Tải | Job xoá: gateway / RGW LC | Trả đĩa thật (`bluestore.allocated`): gateway / RGW | Nhanh hơn | Theo `ceph df` |
| --- | --- | --- | --- | --- |
| W2 | 1,6 s / 92,4 s | 2,3 s / 48,3 s | 21 lần | 7,7 lần |
| WMIX | 1,7 s / 58,6 s | 1,7 s / 16,0 s | 9,6 lần | 2,9 lần |
| W2, 1,5 GiB | 1,3 s | 0,83 s / 13,6 s | 16 lần | 2,9 lần |
| WMIX, 1,5 GiB | 0,46 s | 0,47 s / 4,8 s | 10 lần | 0,95-2,8 lần |

- Theo thước đo thật, gateway đạt ngưỡng 5 lần ở mọi ô (9,6-21 lần).
- Theo `ceph df`, WMIX chỉ 2,9 lần, dưới ngưỡng 5 lần. Nguyên nhân là `ceph df` cập nhật mỗi ~5 s: đối chứng (xoá 400 object rồi đo ngay) cho thấy `bluestore.allocated` về mốc ở mẫu đầu tiên trong khi `ceph df` còn báo chưa xong. Sàn 7,4 s là của phép đo, không phải của OSD.
- Gateway chỉ gửi lệnh xoá rados rồi OSD xoá nền; "job 1,6 s" không phải thời điểm đĩa trống. Số trả đĩa thật mới là số để so.

**L2: xoá trong lúc ghi nhịp 80%**

| Ô | p99 PUT trước | p99 PUT trong lúc xoá | Thay đổi | HDD bận |
| --- | --- | --- | --- | --- |
| Gateway W2 (3 đợt xoá nối tiếp) | 18 ms | 17 ms | -6% | 70-72% |
| Gateway WMIX | 65 ms | 66 ms | +2% | 69-70% |
| RGW W2 | 299 ms | 310 ms | +4% | 97% |
| RGW WMIX | 472 ms | 548 ms | +16% | 95% |

Gateway đạt ngưỡng +20% với biên rộng và còn chừa khoảng 30% HDD cho việc xoá nền; RGW đã bận 95-97%.

### 3.4 Dùng hiệu năng đĩa

- Ghi HDD mỗi object (P2, bão hoà): gateway 1,9 / 4,9 / 28 / 4,6 so RGW 4,5 / 8,7 / 36,6 / 7,1 (W2 / W5 / W30 / WMIX).
- Ở tải bão hoà gateway đạt 71-90% trần cụm giả lập (`rados bench` ~122 MiB/s logic), RGW 40-49%.
- SSD bận 2,5-16%, không phải nút thắt.

### 3.5 Độ bền khi lỗi

SIGKILL gateway, SIGSTOP 90 s, dừng OSD SSD/HDD 30 s lúc ghi bão hoà, cộng các vòng trước: hơn 320.000 key nhận 200, **0 mất, 0 sai nội dung, 0 object WAL mồ côi** sau tắt êm.

## 4. Cái giá và rủi ro

1. **HDD bận hơn ở nhịp cố định**: `wal.flush_bytes` 2 MiB làm HDD bận 62-71% (so 31-47% ở 8 MiB) và ghi HDD/object tăng 26-59%. Đổi lại GET p99 W2 ngang RGW. Phương án 4 MiB: HDD bận 57%, GET p99 tương đương. Quyết định này **để ngỏ cho người vận hành**.
2. **SSD ghi 3 bản sao**: mỗi byte của bucket `ack: ssd` ghi 3 lần lên SSD (~3,2 lần lượng logic gồm index); tải W2 (object 200-267 KB, 43.200 object/ngày mỗi nguồn ghi) khoảng 32 GB/ngày vật lý. Cần SSD có độ bền (DWPD) và PLP phù hợp.
3. **Mất điện cả pool SSD WAL**: dữ liệu đã trả lời 200 nhưng chưa flush xuống HDD sẽ mất. RGW không có kiểu rủi ro này.
4. **Mất tính năng S3**: LC của gateway xoá theo `window` (ngày/giờ) và `retention_days`, không hỗ trợ lifecycle theo prefix, tag hay rule tuỳ ý như RGW.
5. **Cần tối thiểu 3 gateway**: khôi phục WAL sau SIGKILL khoảng 38 s (`lock_ttl` + chu kỳ quét).

## 5. Chưa chứng minh được

- **Cụm production thật**: HDD 7200 vòng thật, SSD NVMe thật (độ trễ commit, đuôi p99, hao mòn), số nguồn ghi và nhịp thật.
- **L3**: độ trễ xoá theo `window` so với lịch LC của RGW (14:00-23:59): dữ liệu hết hạn còn sống tối đa bao lâu.
- **LC ở quy mô 45 ngày thật**: mới đo 1,5-6 GiB; chưa biết thời gian OSD xoá nền và ảnh hưởng lên PUT/GET ở quy mô thật.
- Mất điện cả cụm, mất OSD SSD kéo dài, pool WAL đầy.
- Một số ô chỉ đo một lần do đĩa host hết chỗ (L1 mốc 1,5 GiB, P1 W5/W30/WMIX ở vòng 10).
- Giới hạn của cụm thử: HDD giả lập ghi lớn chậm hơn đĩa prod khoảng 3 lần (số ghi là cận dưới); SSD là tmpfs trên RAM; tải CPU/đĩa host dùng chung dự án khác.

## 6. Việc cần làm tiếp

1. Chạy lại P2/P4, G2, L1/L2 trên cụm production với số nguồn ghi và nhịp thật (gói chạy thử gọn).
2. Chọn `flush_bytes` 2 MiB hay 4 MiB theo mức HDD bận chấp nhận được.
3. Chốt chính sách mất điện SSD: SSD có PLP hoặc giảm `wal.flush_interval`.
4. Đo L3 và LC quy mô thật.
5. Quyết định bỏ hay giữ nhu cầu lifecycle theo prefix/tag (gateway không có).

## 7. Cấu hình đã đo

`deploy/dev/packgw.yaml`: 16 lane, `lane_policy: pack`, `replica_align: 4096`, blob 16 MiB, `wal.flush_bytes` 2 MiB, `max_pending_bytes` 512 MiB, `release_smooth` 4 s, `rados.inflight_op_bytes` 1 GiB, `ack: ssd`, pool dữ liệu `pack.data.rep3`, pool WAL `pack.wal` (replica 3, class ssd).
