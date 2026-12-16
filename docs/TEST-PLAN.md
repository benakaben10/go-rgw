# Test plan: gateway (packgw) so với RGW cho clip 2 s, 5 s, 30 s

Trạng thái (2026-12-16): **người dùng đã chốt**; **môi trường TLS đã dựng và lượt lấy mốc (mục 8, bước a và b) đã chạy xong** với code gateway hiện tại; số đo ở mục 6.2 và `docs/REPORT-prodlike.md` mục 12.
Chưa làm: tối ưu gateway (mục 7 việc 1–4 và 9) và lượt nghiệm thu (bước c, d); P1, G1, G2, L1–L3 chưa chạy lần nào qua TLS.
Các mục ghi "đề xuất" là do người lập plan tự chọn; các mục ghi "người dùng chốt" là quyết định của người dùng.

## 1. Yêu cầu của người dùng (nguyên văn, đã tách ý)

1. Test các case video **2 s, 5 s, 30 s riêng biệt** và **case trộn lẫn**.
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

| Tải | Kích thước object | Object mỗi camera mỗi ngày |
| --- | --- | --- |
| W2: clip 2 s | 200–267 KB | 43.200 |
| W5: clip 5 s | 500–667 KB | 17.280 |
| W30: clip 30 s | 3–4 MB | 2.880 |
| WMIX: trộn | cả ba cỡ trên, vào cùng một cụm cùng lúc | theo tỉ lệ dưới |

Kích thước rải đều trong khoảng. Lưu ý: các lần đo trước dùng 2–4 MB cho 30 s (130–270 KB, 330–670 KB), nên số cũ không so trực tiếp được.

**Tỉ lệ trộn của WMIX** (người dùng giao cho người lập plan chọn): số camera bằng nhau cho ba loại, tức tỉ lệ số object 15 : 6 : 1 (2 s : 5 s : 30 s) và lượng byte bằng nhau 1 : 1 : 1. Mỗi cỡ clip ghi vào bucket riêng; latency báo riêng cho từng cỡ và gộp chung.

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

P3 và P4 dùng **cùng một nhịp** cho hai hệ, để so latency ở cùng mức tải. Đây là phép so sánh chính cho tiêu chí PUT, vì camera thật gửi theo nhịp cố định chứ không gửi dồn.

### 4.2 Latency GET

| ID | Kịch bản | Tải | Thời lượng, số lần | Số đo |
| --- | --- | --- | --- | --- |
| G1 | GET nguội (xem lại video cũ) | nạp dữ liệu, xả cache OSD, đọc ngẫu nhiên với 32 kết nối | 60 s × 3 lần | object/s, p50, p99 |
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
| C1, clip 2 s | 64 kết nối: p99 570 so với 478 ms (gateway **chậm hơn**). 256 kết nối: 1,6 so với 3,9 s | chưa đạt ở tải thấp |
| C1, clip 5 s | 64 kết nối: p99 943 so với 1.160 ms. 256 kết nối: 4,3 so với 7,9 s | đạt ở tải cao, chưa "vượt trội" ở tải thấp |
| C1, clip 30 s | p99 7,4 so với 12,3 s, nhưng p50 3,1 so với 1,4 s (gateway **chậm hơn**) | chưa đạt về p50 |
| C2 | GET nguội p99 thấp hơn RGW 21–29% ở cả ba cỡ | đạt |
| C3 | 50.000 × 100 KB: 0,97 s so với 632 s | đạt |
| C4 | Tải cao: 2,4 so với 4,3 lần ghi HDD mỗi clip 2 s. Tải vừa (50%): 12,1 so với 6,7 với clip 5 s (gateway **tệ hơn**) | chưa đạt ở tải vừa |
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

## 7. Việc cần làm trước khi chạy (đề xuất)

Việc 5–8 đã xong (`dev/tls/gen.sh`, `dev/cluster/rgw-tls.sh`, `tools/s3bench`, `bench/run-tls-plan.sh`; chi tiết ở `docs/REPORT-prodlike.md` mục 12.1). Việc 1–4 và 9 chưa làm.

1. Dồn ghi vào ít làn thay vì trải đều (để gom lô được ở tải vừa).
2. Căn mỗi lô theo 4 KiB trên pool replica 3 (tránh ghi lại block dở qua WAL).
3. Gom ghi index theo lô.
4. Đường ghi riêng cho clip 30 s để hạ p50.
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
