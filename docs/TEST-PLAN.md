# Test plan: gateway (packgw) so với RGW cho object 200-267 KB, 5 s, 30 s

Trạng thái (2026-12-18, vòng 6 ở mục 6.6; vòng 3 ở mục 6.3): **người dùng đã chốt**; **môi trường TLS đã dựng và lượt lấy mốc (mục 8, bước a và b) đã chạy xong** với code gateway hiện tại; số đo ở mục 6.2 và `docs/REPORT-prodlike.md` mục 12.
Chưa làm: tối ưu gateway (mục 7 việc 1–4 và 9) và lượt nghiệm thu (bước c, d); L3 chưa chạy; P1, G1, G2, L1, L2 đã chạy qua TLS ở các vòng sau (mục 6.4-6.6).
Các mục ghi "đề xuất" là do người lập plan tự chọn; các mục ghi "người dùng chốt" là quyết định của người dùng.

## 1. Yêu cầu của người dùng (nguyên văn, đã tách ý)

1. Test các case object **2 s, 5 s, 30 s riêng biệt** và **case trộn lẫn**.
2. Kích thước **suy ra từ file 30 s (3–4 MB)**.
3. So sánh **gateway và RGW** ở hai khía cạnh: **latency PUT/GET** và **LC** (xoá khi hết hạn).
4. Tiêu chí đạt:
   - Latency PUT của gateway **thấp hơn RGW vượt trội**.
   - LC **chạy nhanh hơn**.
   - **Sử dụng hết hiệu năng (tối ưu) của HDD và SSD** theo cấu hình cụm production đã cung cấp.
5. **Mục tiêu là tối ưu với cấu hình phần cứng hiện đang có**: không thêm đĩa, không đổi phần cứng; mọi cải thiện phải đến từ phần mềm và cấu hình gateway.
6. Đường vào của hai hệ:
   - **RGW: 3 tiến trình, tự phục vụ TLS trên cổng 443, không qua HAProxy.**
   - **Gateway: HAProxy đứng trước và kết thúc TLS**, phía sau là các gateway.

## 2. Tải

Bitrate suy ra từ file 30 s: 3–4 MB / 30 s = 100–133 KB/s.

| Tải | Kích thước object | Object mỗi nguá»n ghi mỗi ngày |
| --- | --- | --- |
| W2: object 200-267 KB | 200–267 KB | 43.200 |
| W5: object 500-667 KB | 500–667 KB | 17.280 |
| W30: object 3-4 MB | 3–4 MB | 2.880 |
| WMIX: trộn | cả ba cỡ trên, vào cùng một cụm cùng lúc | theo tỉ lệ dưới |

Kích thước rải đều trong khoảng. Lưu ý: các lần đo trước dùng 2–4 MB cho 30 s (130–270 KB, 330–670 KB), nên số cũ không so trực tiếp được.

**Tỉ lệ trộn của WMIX** (người dùng giao cho người lập plan chọn): số nguá»n ghi bằng nhau cho ba loại, tức tỉ lệ số object 15 : 6 : 1 (2 s : 5 s : 30 s) và lượng byte bằng nhau 1 : 1 : 1. Mỗi cỡ object ghi vào bucket riêng; latency báo riêng cho từng cỡ và gộp chung.

## 3. Môi trường

Giả lập theo cấu hình production đã cung cấp (chi tiết ở `docs/REPORT-prodlike.md` mục 2):

| Hạng mục | Production | Cụm thử |
| --- | --- | --- |
| Ceph | 19.2.7 | 19.2.7 |
| HDD | 6 host × 60 HDD 20 TB SAS 7200 vòng | 6 HDD giả lập, mỗi cái một host ảo: trễ 9 ms, 165 IOPS ngẫu nhiên, 266 MiB/s |
| DB/WAL của OSD HDD | nằm trên HDD | nằm trên HDD giả lập |
| SSD | 2 mỗi host, chứa index/meta | 3 OSD class `ssd` |
| Pool dữ liệu | replica 3, failure domain `host` | replica 3, failure domain `host` |
| BlueStore/OSD | mặc định + thông số OSD của prod | giống prod, **không đổi** |
| Cấu hình RGW | `rgw_lc_max_worker` 6, `rgw_lc_max_wp_worker` 64, shard index 257, ... | giống prod |

- **Chỉ replica 3**, không đo EC.
- **Đường vào (người dùng chốt):**

  | Hệ | Đường đi của request | TLS kết thúc ở |
  | --- | --- | --- |
  | RGW | client → `https://rgwN:443` (3 RGW, không HAProxy) | từng RGW (beast `ssl_port=443`) |
  | Gateway | client → `https://haproxy:443` → `http://packgwN:8080` (3 gateway) | HAProxy |

  - Client chia đều kết nối cho 3 địa chỉ RGW (xoay vòng theo kết nối), vì không có bộ cân bằng tải phía trước.
  - Cả hai hệ dùng cùng một CA nội bộ, cùng loại khoá và cùng cấu hình TLS (TLS 1.3, giữ kết nối keep-alive), để chi phí TLS so được với nhau.
  - Cổng 443 chỉ mở trong mạng Docker của cụm thử, không publish ra máy host (cổng 80/443 của host đang có dịch vụ khác dùng).
  - Hệ quả cần nhớ khi đọc kết quả: gateway có thêm một chặng HAProxy, RGW thì tự gánh CPU của TLS. Cả hai đều được tính vào latency đo ở client, đúng như triển khai thật.
  - Các lần đo trước dùng HTTP thường, 3 gateway so với 1 RGW, nên số cũ không so trực tiếp được.
- Gateway dùng cấu hình khuyến nghị hiện tại: `lanes: 4`, `batch_bytes: 4 MiB`, `max_blob_mib: 16`, `window: hour` hoặc `day` (ghi rõ ở từng lần chạy).
- Giới hạn đã biết: HDD giả lập ghi lớn chậm hơn đĩa prod khoảng 3 lần (`osd bench` 54 so với 165 MiB/s). Kết quả ghi là cận dưới; so sánh tương đối gateway/RGW vẫn dùng được.
- Tắt scrub trong lúc đo. Giữa các nhóm: xoá dữ liệu, thu hồi đĩa, chờ cụm `HEALTH_OK` (trừ hai cảnh báo có sẵn).

## 4. Kịch bản

Mỗi kịch bản chạy cho cả **gateway** và **RGW**, với từng tải W2, W5, W30, WMIX.

### 4.1 Latency PUT

| ID | Kịch bản | Tải | Thời lượng, số lần | Số đo |
| --- | --- | --- | --- | --- |
| P1 | PUT vòng kín, tải thấp | 64 kết nối | 60 s × 3 lần | object/s, MB/s, p50, p95, p99, max, lỗi, 503 |
| P2 | PUT vòng kín, tải cao | 256 kết nối | 60 s × 3 lần | như trên |
| P3 | PUT nhịp cố định 50% | 50% công suất tối đa của **hệ chậm hơn** | 10 phút × 1 lần | p50/p99 từng phút, có theo kịp nhịp không |
| P4 | PUT nhịp cố định 80% | 80% công suất tối đa của **hệ chậm hơn** | 10 phút × 1 lần | như trên |

P3 và P4 dùng **cùng một nhịp** cho hai hệ, để so latency ở cùng mức tải. Đây là phép so sánh chính cho tiêu chí PUT, vì nguá»n ghi thật gửi theo nhịp cố định chứ không gửi dồn.

### 4.2 Latency GET

| ID | Kịch bản | Tải | Thời lượng, số lần | Số đo |
| --- | --- | --- | --- | --- |
| G1 | GET nguội (xem lại object cũ) | nạp dữ liệu, xả cache OSD, đọc ngẫu nhiên với 32 kết nối | 60 s × 3 lần | object/s, p50, p99 |
| G2 | Trộn 90% PUT / 10% GET | nhịp cố định 80% (như P4), GET đọc object cũ | 10 phút × 1 lần | p50/p99 riêng cho PUT và GET |

G2 theo tỉ lệ traffic người dùng đã nêu (90% ghi, 10% đọc).

### 4.3 LC (xoá khi hết hạn)

| ID | Kịch bản | Tải | Số đo |
| --- | --- | --- | --- |
| L1 | Xoá một ngày dữ liệu, cụm rảnh | nạp cùng một lượng byte cho hai hệ (đề xuất: 20 GiB mỗi tải), rồi cho hết hạn | thời gian từ lúc bắt đầu tới lúc xoá xong; thời gian tới lúc **đĩa được trả lại** (gateway: xoá blob; RGW: LC + GC) |
| L2 | Xoá trong lúc đang ghi | như L1, đồng thời chạy PUT nhịp cố định 80% | thời gian xoá; p99 PUT so với khi không xoá |
| L3 | Độ trễ xoá | gateway `window: hour` và `window: day`; RGW theo lịch LC của prod (14:00–23:59) | dữ liệu sống quá hạn tối đa bao lâu |

RGW: đặt lifecycle expiration cho bucket rồi kích bằng `radosgw-admin lc process`, GC chạy với thông số của prod. Gateway: job hết hạn của nó.

### 4.4 Mức sử dụng HDD và SSD

Lấy mẫu mỗi 5 s trong **mọi** lần chạy ở trên (không chạy riêng):

| Số đo | Nguồn | Dùng để |
| --- | --- | --- |
| % bận, IOPS, MiB/s, độ dài hàng đợi của từng HDD và SSD | `iostat -x` trên thiết bị giả lập | biết đĩa đã bị dùng hết chưa |
| Số lần ghi và số byte ghi của từng OSD | bộ đếm `ceph osd perf` / perf dump | tính số lần ghi HDD mỗi object và hệ số byte ghi / byte dữ liệu |
| commit latency, apply latency của OSD | `ceph osd perf` | so tải lên pool data |
| CPU và RAM của gateway, RGW, HAProxy | `docker stats` | loại trừ nghẽn ở phần mềm, thấy chi phí TLS |

## 5. Tiêu chí đạt

C1 và cách hiểu C4 do người dùng chốt; các ngưỡng còn lại là **đề xuất**.

| # | Tiêu chí của người dùng | Cách đo | Ngưỡng |
| --- | --- | --- | --- |
| C1 | PUT của gateway vượt trội RGW (**người dùng chốt**) | P1, P2 cho tải tối đa; P3, P4 (cùng nhịp) và P1, P2 cho p99 | **object/s tối đa cao hơn RGW** và **p99 thấp hơn RGW ít nhất 50%**, ở **cả bốn tải**; 0 lỗi, 0 lần 503 |
| C2 | GET không tệ hơn RGW | G1, G2 | p99 không cao hơn RGW |
| C3 | LC chạy nhanh hơn | L1, L2 | thời gian tới lúc đĩa được trả lại ngắn hơn RGW **ít nhất 5 lần**; p99 PUT trong lúc xoá tăng không quá 20% |
| C4 | Dùng hết hiệu năng HDD, **có chừa phần cho LC** (người dùng chốt) | L2 (PUT nhịp 80% + LC cùng lúc), P2, P4 | xem dưới bảng |
| C5 | Dùng hết hiệu năng SSD | P2, L1 | SSD không phải nút thắt (bận < 70%) trong khi HDD đã bão hoà; ghi index không làm tăng p99 PUT |

Chênh lệch dưới 15% giữa hai hệ coi là **ngang nhau** (sai số giữa các lần đo trước là 10–25%).

Phần cứng là cố định (yêu cầu 5): nếu một tiêu chí không đạt thì cách xử lý là sửa gateway hoặc cấu hình của nó, không phải thêm đĩa.

Về C4 (người dùng chốt: phải chừa hiệu năng đĩa cho LC, không dành hết cho PUT):

- **Công suất ghi dùng được** của một hệ = nhịp PUT cao nhất mà hệ giữ được **trong lúc LC đang chạy**, không phải nhịp cao nhất khi cụm chỉ có PUT.
- Ở nhịp PUT 80% (P4), HDD còn dư **ít nhất 20%** thời gian rảnh (đề xuất) để LC dùng.
- Khi PUT 80% và LC chạy cùng lúc (L2): HDD bận ≥ 90% (không bỏ phí), PUT vẫn theo kịp nhịp, p99 PUT tăng không quá 20% so với P4, và LC vẫn xong trong ngưỡng của C3.
- Ở tải tối đa (P2): đĩa là thứ giới hạn chứ không phải gateway hay HAProxy (CPU chưa chạm trần), và số lần ghi HDD mỗi object cùng hệ số byte ghi **thấp hơn RGW**.

## 6. Hiện trạng so với tiêu chí

### 6.1 Số đo cũ (2026-12-16, kích thước cũ, HTTP, 3 gateway so với 1 RGW)

| Tiêu chí | Hiện trạng | Đánh giá |
| --- | --- | --- |
| C1, object 200-267 KB | 64 kết nối: p99 570 so với 478 ms (gateway **chậm hơn**). 256 kết nối: 1,6 so với 3,9 s | chưa đạt ở tải thấp |
| C1, object 500-667 KB | 64 kết nối: p99 943 so với 1.160 ms. 256 kết nối: 4,3 so với 7,9 s | đạt ở tải cao, chưa "vượt trội" ở tải thấp |
| C1, object 3-4 MB | p99 7,4 so với 12,3 s, nhưng p50 3,1 so với 1,4 s (gateway **chậm hơn**) | chưa đạt về p50 |
| C2 | GET nguội p99 thấp hơn RGW 21–29% ở cả ba cỡ | đạt |
| C3 | 50.000 × 100 KB: 0,97 s so với 632 s | đạt |
| C4 | Tải cao: 2,4 so với 4,3 lần ghi HDD mỗi object 200-267 KB. Tải vừa (50%): 12,1 so với 6,7 với object 500-667 KB (gateway **tệ hơn**) | chưa đạt ở tải vừa |
| C5 | chưa đo mức bận của SSD | chưa biết |
| WMIX | chưa đo | chưa biết |

### 6.2 Lượt lấy mốc qua TLS, 3 gateway so với 3 RGW (2026-12-16, `docs/REPORT-prodlike.md` mục 12)

Kích thước theo mục 2 (W2 200–267 KB, W5 500–667 KB, W30 3–4 MB, WMIX 15 : 6 : 1), code gateway hiện tại (`lanes: 4`, `batch_bytes: 4 MiB`), mỗi ô 1 lần. Nhịp P3/P4 lấy theo RGW (hệ chậm hơn ở cả bốn tải), cùng nhịp cho hai hệ.

| Tải | Object/s tối đa (256 kết nối): gateway / RGW | p99 vòng kín: gateway / RGW | P3 (50%) p50, p99: gateway / RGW | P4 (80%) p50, p99: gateway / RGW |
| --- | --- | --- | --- | --- |
| W2 | 244,7 / 216,5 (+13%, ngang nhau) | 1.835 / 5.264 ms (−65%) | 344–362, 527 / 238–249, 338 ms | 408–442, 639 / 275–295, 428 ms |
| W5 | 119,5 / 107,6 (+11%, ngang nhau) | 3.492 / 8.011 ms (−56%) | 259–320, 458 / 245–255, 350 ms | 446–530, 893 / 295–319, 495 ms |
| W30 | 26,4 / 16,2 (+63%) | 12.582 / 58.783 ms (−79%) | 240–279, 341 / 194–203, 280 ms | 308–374, 999 / 272–291, 490 ms |
| WMIX | 123,4 / 119,0 (+4%, ngang nhau) | 4.443 / 11.477 ms (−61%) | 252–312, 563 / 231–241, 384 ms | 430–497, 1.201 / 299–327, 793 ms |

Mọi lần chạy: 0 lỗi, 0 lần 503, theo kịp nhịp. Số lần ghi HDD mỗi object ở tải tối đa: gateway thấp hơn RGW (2,77 so với 4,25; 5,75 so với 8,16; 29,2 so với 36,6; 5,92 so với 6,97); ở nhịp 50% gateway cao hơn (7,05 so với 6,16 ở W2; 14,5 so với 11,8 ở W5).
CPU không phải nút thắt (gateway 3 instance cộng lại 0,3–0,85 nhân, HAProxy 0,14–0,38, RGW 0,8–2,1). HDD theo iocost chỉ 25–45% ngay cả ở tải tối đa; **SSD giả lập bận 80–98%** ở hầu hết các lần chạy cả hai hệ (loop trên ext4, `fsync` 4–10 ms), nên C5 không đạt cho cả hai hệ trong môi trường này.

| Tiêu chí | Kết quả lượt lấy mốc |
| --- | --- |
| C1 | **Không đạt**: p99 vòng kín thấp hơn RGW 56–79% ở cả bốn tải, object/s cao hơn nhưng chỉ W30 vượt 15%; **ở nhịp cố định (P3, P4) gateway có p50 và p99 cao hơn RGW ở cả 16 ô** (p99 +22% đến +104%). Chẩn đoán (đổi thứ tự, bỏ TLS) cho thấy chênh lệch ~120 ms p50 ở W2 không do thứ tự chạy, TLS hay HAProxy (chỉ ~15–25 ms). |
| C4 | **Chưa kết luận**: ở 80% nhịp HDD chỉ dùng 25–41% theo iocost (dư ≥ 59%, đạt về hình thức, RGW 21–33%), nhưng ở tải tối đa iocost cũng chỉ 25–45%, tức HDD chưa hết ngân sách khi hệ đã bão hoà; L2 (PUT 80% cùng LC) chưa chạy. Số lần ghi HDD mỗi object ở P2 thấp hơn RGW (đạt), nhưng ở nhịp vừa cao hơn RGW ở 7/8 ô. |
| C5 | Không đạt cho cả hai hệ (SSD giả lập bận 80–98%); bị giới hạn bởi môi trường mô phỏng. |
| WMIX | Đã đo (bảng trên và từng cỡ ở mục 12.3, 12.4). |

Kết luận (số cũ ở bảng 6.1, không so trực tiếp được với 6.2): với code hiện tại, plan này **nhiều khả năng không đạt C1 và C4**. Vì mục tiêu là tối ưu trên phần cứng hiện có, các tối ưu ở mục 7 là một phần của công việc: làm xong rồi mới chạy plan để nghiệm thu.

### 6.3 Vòng 3 (2026-12-17, máy yên, `docs/REPORT-prodlike.md` mục 15)

Gateway G3 (`pack`, spill 1, 16 lane, align 4096) và G0 (4 lane, spill mặc định) so với RGW; P2 3 lần xen kẽ, P1 1 lần, P4 5 phút (thay vì 10 vì đĩa host), G1 2 lần, L1/L2 với 6 GiB (thay vì 20 GiB). Chưa đo: P3, G2, L3.

| Tải | P2 object/s: RGW / G3 / G0 | P2 p99 ms: RGW / G3 / G0 | P4 (80% RGW) p50, p99 ms: RGW / G3 |
| --- | --- | --- | --- |
| W2 | 187,5 / 286,1 / 247,4 | 7.280 / 1.722 / 1.833 | 202, 310 / 202, 304 |
| W5 | 96,4 / 104,8 / 113,6 | 13.454 / 10.134 / 3.959 | 201, 290 / 214, 325 |
| W30 | 15,8 / 27,3 / 26,1 | 54.822 / 35.221 / 12.913 | 215, 355 / 226, 685 |
| WMIX | 104,4 / 142,7 / 136,0 | 12.566 / 9.564 / 4.851 | 203, 505 / 191, 426 |

| Tiêu chí | Kết quả | Trạng thái |
| --- | --- | --- |
| C1 | object/s cao hơn RGW ở cả bốn tải (W5 chỉ +9%, ngang); p99 vòng kín thấp hơn ≥ 50% ở cả bốn tải chỉ với G0 (G3: −24% đến −76%); P4 G3 ngang RGW (p99 −2% / +12% / +93% / −16%), G0 chậm hơn 60% p50; P1 p99 −18% đến −33% (W30 +2%) | **Không đạt** |
| C2 | G1: p99 G3 thấp hơn RGW 19–39% ở W2, W5, W30; G2 chưa đo | **Đạt** (G1), G2 chưa đo |
| C3 | thời gian job gateway ngắn hơn LC RGW 35–51 lần; tới lúc đĩa trả lại: 5,1–7,6 lần ở W2, 1,9 lần ở WMIX; p99 PUT trong lúc xoá +0% / +9% (W2), +22% (một khoảng) / −30% (WMIX); 6 GiB | **Đạt một phần** (W2 đạt, WMIX không đạt ngưỡng 5 lần) |
| C4 | L2: HDD bận 94–97% (iostat), PUT theo kịp, LC xong sớm; iocost chỉ 33–37% nên phần chừa cho LC đạt; ghi HDD mỗi object thấp hơn RGW ở P2 (22–40%) nhưng bằng RGW ở P4 | **Đạt một phần** (thước đo iostat và iocost lệch nhau) |
| C5 | SSD (RAM) bận ≤ 13%, commit 0–1 ms, HDD bão hoà ở P2; chưa đo SSD thật | **Đạt** trong môi trường này |
| P3, G2, L3 | chưa chạy | **Chưa đo** |

### 6.4 Vòng 4 (2026-12-18): `ack: ssd` (S3 = G3 + WAL SSD), `docs/REPORT-prodlike.md` mục 16

Độ bền: 6 lần giết/dừng gateway (4 SIGKILL, 2 SIGTERM) giữa lúc PUT, 0 key mất / 0 sai trên 31.979 key đã nhận 200; test tích hợp qua. Hiệu năng: P4/P3 5 phút/ô, P2 3 lần xen kẽ, 50 ô, 0 ô noisy.

| Tải | P4 (80% RGW) p50, p99 ms: RGW / S3 | P3 (50%) p99 ms: RGW / S3 | P2 object/s: RGW / G3 / S3 / S0 | P2 p99 ms: RGW / S3 |
| --- | --- | --- | --- | --- |
| W2 | 209, 315 / 11, 20 | 241 / 19 | 223,2 / 286,1 / 435,0 / 463,0 | 5.282 / 5.351 |
| W5 | 201, 290 (r3) / 16, 27 | | 106,9 / 104,8 / 175,3 / 178,6 | 11.856 / 7.220 |
| W30 | 215, 355 (r3) / 56, 74 | | 16,3 / 27,3 / 30,8 / 39,4 | 56.287 / 14.535 (503: 2.314) |
| WMIX | 212, 570 / 13, 63 | 318 / 64 | 119,6 / 142,7 / 176,9 / 223,8 | 10.309 / 7.140 |

| Tiêu chí | Kết quả | Trạng thái |
| --- | --- | --- |
| C1 (nhịp cố định) | giữ đúng nhịp, p99 thấp hơn RGW 94% / 91% / 79% / 89% (P4), 92% / 80% (P3), 0 lỗi, 0 lần 503; object/s tối đa (P2) cao hơn RGW +95% / +64% / +89% / +48% | **Đạt** |
| C1 (vòng kín P2) | object/s cao hơn ở cả bốn tải; p99 −50% chỉ ở W30 (có 503 `SlowDown`); W2 +1%, W5 −39%, WMIX −31% | **Không đạt** ở bão hoà |
| C5 | SSD (tmpfs) bận ≤ 19%; ghi SSD 112–312 MB/s (3 bản sao); chưa đo SSD thật | **Đạt** trong môi trường này; chi phí SSD ở mục 16.7 |
| C2, C3, C4, P1, G2, L1/L2, L3 | chưa đo lại ở vòng 4 (G1 W2 của S3: 678 / 651 object/s, p99 140–150 ms) | **Chưa đo** |

### 6.5 Vòng 5 (2026-12-18): cụm dựng lại, áp lực ngược mượt, `docs/REPORT-prodlike.md` mục 17

Cấu hình: S3 = G3 (`pack`, spill 1, 16 lane, align 4096) + bucket `obj-*-ssd` (`ack: ssd`, WAL `pack.wal`, `max_pending_bytes` 256 MiB, `pending_wait` 30 s, `inflight_op_bytes` 1 GiB, không Stat HDD ở blob đầu/roll); RGW như cũ. Cụm dựng lại nên số r5 chỉ so gần đúng với r3/r4 (ô mốc P4 W2 80%: S3 11/18 ms, RGW 193/297 ms; vòng 4 11/20 và 209/315).

| Tiêu chí | Kết quả | Trạng thái |
| --- | --- | --- |
| C1 (vòng kín P2, 256 kết nối) | object/s S3 / RGW: 494/201, 197/95, 31/16, 206/119 (W2, W5, W30, WMIX); p99 thấp hơn 61% / 69% / 76% / 64%; 0 lỗi, 0 lần 503 (W30, WMIX: ba lần sau sửa) | **Đạt** |
| C1 (nhịp cố định P4 80%, 5 phút) | p99 S3 20 / 28 / 76 / 65 ms so RGW 273 / 301 / 373 / 492 (-93% / -91% / -80% / -87%); 0 lỗi, 0 lần 503 | **Đạt** |
| P1 (64 kết nối vòng kín) | p99 S3 so RGW +26% (W2), -17% (W5), -79% (W30), -8% (WMIX); object/s gấp 1,7-2,4 lần | Không thuộc C1; W2/W5/WMIX không thấp hơn 50% |
| C2 (GET) | G1 W2/W5/W30: p99 S3 thấp hơn RGW 20-46%, object/s cao hơn; G2 chưa đo | **Đạt** (G1); G2 **chưa đo** |
| C3/C4 (hết hạn) | L1: job gateway 1,7 s, thu hồi 7,5-11 s, HDD bận 7% so với RGW LC 58-92 s, 21-57 s, 25-46%; L2: PUT p99 không đổi lúc xoá (S3 ±3 ms; chỉ 1 khoảng 30 s "trong" vì job 2,4 s) | **Đạt**, khoảng "trong" ngắn hơn yêu cầu |
| C5 | SSD bận ≤ 15%, ghi SSD 111-340 MB/s (3 bản sao, tmpfs) | **Đạt** trong môi trường này |
| Độ bền | 2 SIGKILL, 2 SIGSTOP 90 s (> lock_ttl), dừng OSD SSD và OSD HDD, tất cả lúc bão hoà 256 kết nối: 0 mất, 0 sai trên ~290.000 key 200, 0 `wal.*` mồ côi | **Đạt** |

### 6.6 Vòng 6 (2026-12-18): đuôi P1, G2, P1/P3/L2 đo lại, nghiệm thu cuối, `docs/REPORT-prodlike.md` mục 18

Cấu hình khuyến nghị = S3 vòng 5 (đường ghi không đổi; pacing ở ngưỡng mềm đã thử 12 ô và bỏ vì làm P2 mất 30% object/s). Chi tiết số và bảng nghiệm thu từng kịch bản ở mục 18.7; tóm tắt cho người mới ở `docs/FINAL-SUMMARY.md`.

| Kịch bản | Kết quả (số đo vòng 6 hoặc r5 như ghi) | Trạng thái |
| --- | --- | --- |
| P1 (64 kết nối, 3 lần xen kẽ) | object/s gấp 1,8-2,1 lần RGW; p99 S3 so RGW +82% (W2), -25% (W5), -75% (W30), -9% (WMIX) | **Không đạt** C1 (chỉ W30) |
| P2 (r5) | object/s +73% đến +146%, p99 -61% đến -76% | **Đạt** |
| P3 (50%, 5 phút) | p99 S3 -93% / -89% / -70% / -79%, đúng nhịp, 0 lỗi/503 | **Đạt** |
| P4 (r5) | p99 -93% / -91% / -80% / -87% | **Đạt** |
| G1 (r5) | p99 GET -20% đến -46% | **Đạt** |
| G2 (PUT P4 + 10% GET) | PUT p99 -94% (W2), -88% (WMIX); GET p99 +40-55% (W2), -25-37% (WMIX) | **Đạt một phần** (W2 GET kém RGW) |
| L1 (r5) | job 1,7 s so 58-92 s; thu hồi pool 7,6 lần (W2), 2,8 lần (WMIX) | **Đạt một phần** (WMIX dưới 5 lần) |
| L2 (3 đợt, 3 khoảng "trong") | p99 PUT 21 -> 22 ms (+5%) | **Đạt** |
| Độ bền (r5) | 0 mất, 0 sai, 0 WAL mồ côi | **Đạt** |

Còn lại: L3; SSD thật; mất điện cả cụm (`docs/FINAL-SUMMARY.md` mục 7).

### 6.7 Vòng 7 (2026-12-19): GET p99 của G2 W2, `docs/REPORT-prodlike.md` mục 19

Cấu hình khuyến nghị đổi một khoá: `wal.flush_bytes` 8 MiB -> 2 MiB (`flush_max_bytes` giữ 32 MiB). Chẩn đoán: đuôi GET nằm trong lần đọc HDD (index 0,1 ms; 1 lần đọc HDD mỗi GET). Đã thử 8 ô G2 W2 3 phút (`balance_reads` tắt, khối flush 4 và 2 MiB, `flush_parallel` 1 và 2, đọc hedge 40 và 60 ms, 2 MiB chỉ với `flush_bytes`); chỉ khối flush nhỏ có tác dụng, và `flush_max_bytes` nhỏ làm P2 mất 28% nên chỉ hạ `flush_bytes`.

| Kịch bản | Kết quả vòng 7 (cấu hình giữ) | Trạng thái |
| --- | --- | --- |
| G2 W2 (5 phút x2, RGW đo lại cùng phiên) | GET p99 S3 67,8 / 72,9 ms, RGW 76,3 / 67,6 (trung bình 70,4 so 72,0); PUT p99 17,3-17,5 ms | **Đạt** (ngang RGW; vòng 6 kém 40-55%) |
| G2 WMIX (5 phút x2) | GET p99 149 / 121 ms (vòng 6: 123 / 146; RGW 192-195); PUT p99 65 ms | **Không xấu đi** |
| P4 W2 (80%, 5 phút) | PUT p99 18,1 ms; HDD ghi 3,1 IO/object, bận 69% (RGW 5,1, 98%) | Đạt; giá: HDD bận gần gấp đôi |
| P2 W2 (60 s, xen kẽ 3+3 lần) | -3,3% object/s, p99 +6% so với cơ sở cùng phiên (cả hai thấp hơn 9% so với số vòng 5) | Đạt theo so cùng phiên; không so sạch được với r5 |
| Thử lỗi SIGKILL x1, SIGSTOP x1 | 0 mất, 0 sai, 0 WAL mồ côi | **Đạt** |

Chưa đo lại với cấu hình mới: L1/L2, G1, P1, P3, P4/P2 các tải W5/W30/WMIX.

### 6.8 Vòng 8 (2026-12-19): kiểm hồi quy với cấu hình vòng 7, nghiệm thu cuối một cấu hình, `docs/REPORT-prodlike.md` mục 20

Không đổi mã, không đổi cấu hình (`wal.flush_bytes` 2 MiB, `flush_max_bytes` 32 MiB). Bảng nghiệm thu cuối cùng ở mục 20.9 (mỗi ô ghi nguồn r5/r6/r7/r8); số cũ còn lại: P1/P3 W5, W30 (r6), RGW G1/L1/L2 (r5), thử lỗi đầy đủ (r5).

| Kịch bản | Kết quả vòng 8 (S cấu hình cuối) | Trạng thái |
| --- | --- | --- |
| P4 W5/W30/WMIX (80%) | p99 S 24 / 73 / 64 ms (cũ 28 / 76 / 65); RGW 301 / 373 / 492; ghi HDD +26-41% IO/object, bận 62-71% (cũ 39-47%) | **Đạt** C1; giá HDD |
| P3 W2/WMIX (50%, 3 phút) | p99 18 / 66 ms (cũ 18 / 64); HDD bận 48% (cũ 25-38%) | **Đạt** |
| P2 (5 lần xen kẽ) | object/s S gấp 2,2 / 1,65 / 1,71 / 1,52 lần RGW (r5: 2,46 / 2,07 / 1,93 / 1,73); p99 -69% ... -77%; 4 và 8 MiB không khác 2 MiB | **Đạt** C1; **S/RGW thấp hơn r5 11-20%** (đã xác nhận, không do `flush_bytes`) |
| P1 W2/WMIX (2 lần) | p99 +63% (W2), -14% (WMIX); object/s gấp 2,1 / 1,8 lần | **Không đạt** C1 (như r6) |
| G1 W2/W5/W30 | p99 S 180 / 391 / 1.819 ms so RGW r5 326 / 601 / 1.902 (W30 cùng phiên -17%) | **Đạt** C2 |
| L1 W2/WMIX | thu hồi pool 7,7 lần / 2,9 lần; job 1,6 s | W2 đạt; WMIX **không đạt** ngưỡng 5 lần |
| L2 W2 (3 đợt), WMIX | p99 PUT lúc xoá -6% / +2% (HDD nền bận 70%) | **Đạt** C3 (p99) |

Chưa đo lại với cấu hình cuối: P1/P3 W5, W30; ma trận thử lỗi đầy đủ.

### 6.9 Vòng 9 (2026-12-19): đuôi P1 và thu hồi đĩa, `docs/REPORT-prodlike.md` mục 21

Đổi: `wal.release_smooth: 4s` (lọc nhả ngân sách), `wal.max_pending_bytes` 512 MiB. Kết quả cùng phiên với RGW:

| Kịch bản | Kết quả vòng 9 | Trạng thái |
| --- | --- | --- |
| P1 W2 (x3) | RGW 220 object/s p99 517; S mới 542 object/s p50 125 / p99 296 (276-303), -43%; (vòng 8: 476 / 903) | object/s đạt; **p99 chưa tới -50%** |
| P1 W5 (x2), WMIX (x2) | p99 -50% (-53%, -46%) / -43% (-47%, -39%); object/s gấp 2,0 / 2,0 lần | W5 ở ngưỡng; WMIX chưa đạt |
| P2 W2 (x3), WMIX (x2) | object/s +12% / +14%, p99 -32% / -5% so vòng 8 cùng phiên | Đạt |
| P4 W2, WMIX (5 phút) | p99 18 / 64 ms (vòng 8: 18 / 66); HDD bận 70-71% / 69%; IO/object 3,05 / 5,65 | Đạt, không đổi |
| G2 W2 (3 phút x2) | GET p99 64,8 / 62,9 ms so RGW 68,7 / 71,3 | Đạt |
| SIGKILL x1, SIGSTOP 90 s x1 (bão hoà) | 0 mất, 0 sai, 0 WAL mồ côi | Đạt |
| L1 W2, WMIX thu hồi pool | theo `bluestore.allocated` thật: gateway 2,3 / 1,7 s so RGW 48,3 / 16,0 s (21 / 9,6 lần); theo `ceph df`: 7,2 / 2,9 lần (sàn đo `ceph df` 5,4 s) | Đạt theo số thật |

### 6.10 Vòng 10 (2026-12-19): P1 trạng thái bền, các ô còn thiếu với cấu hình cuối, `docs/REPORT-prodlike.md` mục 22

`s3bench -warmup 20s` bỏ pha nạp bộ đệm khỏi thống kê. P1 (64 kết nối, ô 60 s = 40 s đo, RGW và SC xen kẽ): **C1 đạt ở cả bốn tải**: W2 object/s 430 so 222, p99 215 so 487 ms (-56%, x3); W5 179 so 111, 564 so 1.720 (-67%); W30 28,6 so 16,0, 2.948 so 17.997 (-84%); WMIX 204 so 127, 642 so 1.353 (-53%). 0 lỗi, 0 lần 503. Không đổi cấu hình/mã nên không chạy ô chặn của ứng viên. Các ô lấp thêm: P3 cả bốn tải (p99 18 / 25 / 76 / 66 ms), P4 W5/W30 2 phút (25 / 77 ms), G1 cùng phiên x2 (GET p99 thấp hơn RGW 50-59% ở W2/W5, 6-24% ở W30), L1 thật x1 (16 lần W2, 10 lần WMIX), thử lỗi 6 lần (0 mất, 0 sai, 0 mồ côi). Bảng nghiệm thu cuối: mục 22.8 (ghi rõ ô nào lấy số vòng trước). Không đạt yêu cầu về độ dài ô (60 s thay vì 120 s, P4 2 phút, L1 1,5 GiB x1, thử lỗi tải 22 s) do đĩa host; đĩa thấp nhất 54 GB.

### 6.11 Vòng 11 (2026-12-20): trần cụm, P2 bền, P1 cửa sổ dài, đo lại cùng phiên, `docs/REPORT-prodlike.md` mục 23

Chỉ đo, cấu hình SC không đổi. Trần cụm (`rados bench` replica 3 HDD): 16 MiB ~122 MiB/s logic, 4 MiB ~67. P2 bền (60 s, warmup 20 s, xen kẽ RGW/SC): SC đạt W2 86%, W5 90%, W30 71%, WMIX 72% trần, RGW 40-49%; object/s gấp 1,5-2,2 lần RGW, p99 thấp hơn 80-88%, 0 lỗi, 0 lần 503. P1 W2 64 s (đo 44 s): SC p99 322 và 208 ms so RGW 477 (-33%, -56%), nên p99 bền không ổn định. P4 W2/WMIX 2 phút: p99 18 / 66 ms so RGW 303 / 485; G2 W2: GET p99 62 so 107 ms; L2 W2 PUT p99 không tăng lúc xoá; SIGKILL và SIGSTOP 90 s tải 51-53 s: 0 mất, 0 sai, 0 mồ côi. Đĩa host thấp nhất 41 GB; P1 rút 64 s, L2 1,5 GiB.

## 7. Việc cần làm trước khi chạy (đề xuất)

Việc 5–8 đã xong (`dev/tls/gen.sh`, `dev/cluster/rgw-tls.sh`, `tools/s3bench`, `bench/run-tls-plan.sh`; chi tiết ở `docs/REPORT-prodlike.md` mục 12.1). Việc 1–4 và 9 chưa làm.

1. Dồn ghi vào ít làn thay vì trải đều (để gom lô được ở tải vừa).
2. Căn mỗi lô theo 4 KiB trên pool replica 3 (tránh ghi lại block dở qua WAL).
3. Gom ghi index theo lô.
4. Đường ghi riêng cho object 3-4 MB để hạ p50.
5. **[xong 2026-12-16]** Thêm 2 RGW vào cụm thử (tổng 3), bật TLS trên cổng 443 cho cả ba, không đặt sau HAProxy.
6. **[xong 2026-12-16]** Bật TLS trên cổng 443 của HAProxy trước gateway; tạo CA nội bộ và chứng chỉ cho `haproxy` và `rgw1..3`.
7. **[xong 2026-12-16]** Công cụ đo (`tools/s3bench`): thêm HTTPS với CA tuỳ chọn, và nhận nhiều endpoint để chia đều kết nối cho 3 RGW.
8. **[xong 2026-12-16]** Thêm tải trộn nhiều bucket và lấy mẫu `iostat` vào script đo.
9. Tối ưu HAProxy cho gateway (`maxconn`, keep-alive tới backend, số luồng) để chặng TLS không thành nút thắt.

## 8. Thứ tự chạy và thời gian ước tính

Trình tự tổng: (a) chuẩn bị môi trường TLS và công cụ đo (mục 7, việc 5–8) **[xong]**; (b) **lượt lấy mốc**: P3, P4 cho bốn tải, hai hệ, code hiện tại **[xong, mục 6.2]**; (c) tối ưu gateway (mục 7, việc 1–4 và 9); (d) chạy đủ plan dưới đây để nghiệm thu.

| Bước | Nội dung | Ước tính |
| --- | --- | --- |
| 1 | P1, P2 cho bốn tải, hai hệ | ~2 giờ |
| 2 | P3, P4 | ~3,5 giờ |
| 3 | G1, G2 | ~3 giờ |
| 4 | L1, L2, L3 | ~3 giờ |
| 5 | Tổng hợp, viết báo cáo | ~0,5 giờ |

Tổng khoảng 12 giờ, chạy tuần tự để không làm đơ máy dev. Có thể rút còn khoảng 7 giờ nếu bỏ P1 và chỉ lặp 2 lần.

## 9. Các điểm đã chốt

Đã chốt ngày 2026-12-16:

1. Tỉ lệ trộn của WMIX: người dùng giao cho người lập plan chọn → 15 : 6 : 1 theo số object (mục 2).
2. Ngưỡng "vượt trội" cho PUT: **object/s cao hơn và p99 thấp hơn ít nhất 50%**.
3. "Dùng hết hiệu năng HDD và SSD": **C4 phải chừa phần cho LC** (mục 5).
4. Chạy lượt lấy mốc (P3, P4) với code hiện tại trên đường vào TLS mới trước khi tối ưu: **có**.

Còn là đề xuất, chưa được người dùng xác nhận: mức chừa 20% cho LC, ngưỡng 5 lần của C3, ngưỡng 70% của C5.

## 10. Ngoài phạm vi

- EC, và việc đổi thông số BlueStore/OSD.
- Đo trên cụm production (cần pool riêng và quyền truy cập; xem `docs/REPORT-prodlike.md` mục 10).
- Hỗ trợ API lifecycle policy của S3 trên gateway.
