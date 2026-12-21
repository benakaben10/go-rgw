# Thiết kế PoC: gateway gói blob trên Ceph

Dec 12, 2026

## Mục tiêu và phạm vi

PoC phải chứng minh một điều: gói object nhỏ vào blob trên RADOS, với index bằng omap, cho phép hết hạn một ngày dữ liệu bằng vài nghìn lệnh xoá thay vì hàng triệu, và không cần cơ sở dữ liệu ngoài Ceph.

Trong phạm vi:

- PUT, GET, range GET, HEAD cho object nhỏ.
- Từ chối ghi đè: mỗi key chỉ ghi được một lần.
- Hết hạn theo số ngày của rule lifecycle trên bucket, xoá nguyên nhóm blob.
- Công cụ dựng lại index từ blob.

Ngoài phạm vi:

- List object, DELETE từ client.
- Multipart và object lớn hơn 4 MB. Object lớn nhất của hệ thống là 4 MB nên mọi object đều được gói; PUT lớn hơn bị từ chối.
- Versioning, object lock, multisite.
- Ghi đè trên pool EC; blob chỉ append nên không cần.

## Giả định và quyết định mặc định

Các giá trị dưới đây là mặc định của PoC cho những điểm chưa chốt; phần Câu hỏi mở liệt kê điểm nào cần xác nhận.

| Điểm | Mặc định PoC | Lý do |
| --- | --- | --- |
| Nơi chạy code | Thư viện C++ trên librados, kèm CLI để thử | Dùng lại nguyên thư viện khi bọc thành filter SAL của RGW |
| Index | omap trong một pool replicated riêng | Không phụ thuộc cơ sở dữ liệu ngoài; xoá index theo nguyên object |
| Rule hết hạn | Theo bucket; N là 1, 3, 7, 30, 45, 90, có thể 180 ngày | Một blob chỉ xoá được nguyên khối |
| Đơn vị ngày | Ngày theo UTC | Giống cách lifecycle của S3 làm tròn |
| Ngưỡng gói | Object ≤ 4 MB | Bằng kích thước object lớn nhất của hệ thống |
| Kích thước blob | Tối đa 64 MB | Dưới giới hạn 128 MB của một object RADOS, recovery nhẹ |
| Pool dữ liệu | Thiết kế cho EC 4+2; replica 3 vẫn chạy được, chọn theo benchmark của từng cụm; index ở pool replicated riêng | EC 4+2 chứa gấp đôi nhưng append phải căn theo stripe 16 KB; so sánh ở phần Đối chiếu với cụm 6 server |
| Tìm ngày ghi khi GET | Tách ID nguá»n ghi và ngày từ key theo mẫu cấu hình cho bucket | Index chia theo ngày nên GET phải biết ngày |
| Tải thực tế | 40.000 nguá»n ghi ghi 24/7; hiện 1 file 3 MB mỗi 30 giây, mục tiêu 1 file mỗi 1–3 giây | Chi tiết ở phần Tải thực tế và hệ quả |

## Tải thực tế và hệ quả

Số object mỗi ngày tăng từ khoảng 115 triệu lên 1,2–3,5 tỉ khi chuyển sang file 1–3 giây, trong khi dung lượng mỗi ngày gần như không đổi. Vì vậy index, chứ không phải dữ liệu, là phần quyết định thiết kế.

| Kịch bản (40.000 nguá»n ghi) | Kích thước file | Object mỗi ngày | PUT mỗi giây | Dữ liệu mỗi ngày | Blob 64 MB mỗi ngày |
| --- | --- | --- | --- | --- | --- |
| 30 giây một file (hiện tại) | 3 MB | 115 triệu | 1.333 | 346 TB | 5,4 triệu |
| 3 giây một file | khoảng 300 KB | 1,15 tỉ | 13.333 | 346 TB | 5,4 triệu |
| 1 giây một file | khoảng 100 KB | 3,46 tỉ | 40.000 | 346 TB | 5,4 triệu |

Các số trên giả định bitrate giữ nguyên (3 MB mỗi 30 giây) và mọi nguá»n ghi ghi liên tục. Thêm nguá»n ghi thì mọi cột tăng tuyến tính.

- Hết hạn một ngày là khoảng 5,4 triệu lệnh xoá blob ở cả ba kịch bản, thay vì 115 triệu đến 3,5 tỉ object. Lợi ích này lớn dần theo số file.
- Index chia shard theo hash không còn phù hợp ở mức này: với 1 giây một file cần khoảng 35.000 shard mỗi ngày và khoảng 500 GB RocksDB mỗi ngày cho mỗi bản sao (ước lượng 150 byte mỗi entry).
- Hướng được chọn, vì key chứa ID nguá»n ghi và ngày: một object index cho mỗi (nguá»n ghi, ngày), khoá omap là phần thời gian của key. GET biết ngay nguá»n ghi và ngày nên chỉ tra một lần, kiểm tra trùng key chính xác, mỗi object index có tối đa 86.400 entry, và đọc một khoảng thời gian của một nguá»n ghi là một lần đọc omap theo khoảng.
- Bước tối ưu sau PoC: định tuyến PUT theo nguá»n ghi để các file của một nguá»n ghi nằm liền nhau trong blob. Khi đó index chỉ cần một entry cho mỗi đoạn liên tục thay vì mỗi file.
- Pool dữ liệu là EC 4+2. Index vẫn ở pool replicated vì pool EC không có omap; append vào pool EC cần căn lề theo stripe hoặc bật ghi đè EC.

### Thời hạn lưu theo bucket

Các bucket có N là 1, 3, 7, 30, 45, 90 và có thể 180 ngày, nên cửa sổ nhóm blob phải chọn theo N thay vì cố định một ngày.

- Bucket có N từ 7 ngày trở xuống: nhóm blob theo giờ, tên blob mang thêm giờ sau ngày. Nếu nhóm theo ngày và cộng một ngày đệm, dữ liệu của bucket 1 ngày sẽ sống tới 3 ngày, gấp ba dung lượng cần thiết.
- Bucket có N từ 30 ngày trở lên: nhóm blob theo ngày. Phần dư tối đa 2 ngày là không đáng kể so với N.
- Index vẫn chia theo (nguá»n ghi, ngày) ở mọi bucket. GET tự trả 404 cho object quá hạn, nên index được phép sống lâu hơn blob tối đa một ngày.
- Chi phí index tỉ lệ với N. Ở mức 1 giây một file, một nguá»n ghi sinh 86.400 entry mỗi ngày, khoảng 13 MB (ước lượng 150 byte mỗi entry). Một nguá»n ghi lưu 180 ngày cần khoảng 2,3 GB index cho mỗi bản sao, so với khoảng 1,6 TB dữ liệu của chính nó.
- Các bucket 90 và 180 ngày là nơi tối ưu “một entry cho mỗi đoạn liên tục” đáng làm nhất, vì index của chúng lớn nhất.

### Dung lượng với phân bố nguá»n ghi hiện tại

Với 70% nguá»n ghi lưu 45 ngày và 30% còn lại chia đều cho sáu mức kia, thời hạn lưu trung bình là khoảng 47 ngày. 40.000 nguá»n ghi cần khoảng 16,3 PB dung lượng dùng được, tức khoảng 24,4 PB thô với EC 4+2 hoặc 48,8 PB thô với replica 3.

| Mức lưu | Nguá»n ghi | Dung lượng dùng được |
| --- | --- | --- |
| 1 ngày | 2.000 | 17 TB |
| 3 ngày | 2.000 | 52 TB |
| 7 ngày | 2.000 | 121 TB |
| 30 ngày | 2.000 | 518 TB |
| 45 ngày | 28.000 | 10.886 TB |
| 90 ngày | 2.000 | 1.555 TB |
| 180 ngày | 2.000 | 3.110 TB |
| Tổng | 40.000 | 16.260 TB |

Mỗi nguá»n ghi sinh 8,64 GB mỗi ngày (3 MB mỗi 30 giây, ghi liên tục). Nếu không dùng mức 180 ngày, trung bình còn khoảng 39 ngày và tổng còn khoảng 13,6 PB dùng được. Các số này cần đối chiếu với dung lượng cụm đang dùng thật.

Index nằm trên pool replicated 3 bản, ước lượng 150 byte mỗi entry:

| Mỗi file dài | Index mỗi bản sao | Tổng SSD cho 3 bản |
| --- | --- | --- |
| 3 giây | 8,1 TB | 24 TB |
| 2 giây | 12,2 TB | 37 TB |
| 1 giây | 24,4 TB | 73 TB |

Với EC 4+2 và stripe unit mặc định 4 KB, mỗi lần append vào blob phải là bội số của 16 KB nếu không bật ghi đè EC. Gateway đệm mỗi lần append tới bội số đó, và việc gom nhiều PUT vào một lần append giữ phần đệm ở mức nhỏ. Hành vi này cần kiểm chứng trên pool EC thật ở mốc M1.

### Quy đổi theo mỗi 10.000 nguá»n ghi

Số nguá»n ghi và độ dài file không nằm trong thiết kế: thêm nguá»n ghi hay đổi độ dài file không cần cấu hình lại hay chia lại index, vì mỗi nguá»n ghi có object index riêng. Hai số này chỉ quyết định phần cứng, tính theo bảng dưới với thời hạn lưu trung bình 47 ngày.

| Mỗi file dài | PUT mỗi giây | Index mỗi bản sao | Dữ liệu dùng được | Dữ liệu thô EC 4+2 |
| --- | --- | --- | --- | --- |
| 3 giây | 3.333 | 2,0 TB | 4,1 PB | 6,1 PB |
| 2 giây | 5.000 | 3,1 TB | 4,1 PB | 6,1 PB |
| 1 giây | 10.000 | 6,1 TB | 4,1 PB | 6,1 PB |

Với replica 3, dữ liệu thô cho mỗi 10.000 nguá»n ghi là 12,2 PB thay vì 6,1 PB; các cột còn lại không đổi.

Giới hạn duy nhất của thiết kế là file ngắn hơn 1 giây: khi đó một object index theo (nguá»n ghi, ngày) vượt 86.400 entry và nên chia theo giờ.

### Đối chiếu với cụm 6 server

Cụm 6 server, mỗi máy 60 HDD 18 TB và 2 NVMe 3 TB, cho khoảng 3,7 PB dùng được với EC 4+2 ở mức đầy 85%. Ở mức 8,64 GB mỗi nguá»n ghi mỗi ngày, cụm chứa được khoảng 9.000 nguá»n ghi với thời hạn lưu trung bình 47 ngày, không phải 40.000.

| Thời hạn lưu | Dữ liệu mỗi nguá»n ghi | Số nguá»n ghi cụm chứa được |
| --- | --- | --- |
| 45 ngày | 389 GB | khoảng 9.400 |
| 90 ngày | 778 GB | khoảng 4.700 |
| 180 ngày | 1.555 GB | khoảng 2.400 |

- HDD: 360 ổ, 6,5 PB thô. EC 4+2 cho 4,3 PB, giữ dưới 85% còn 3,7 PB.
- NVMe: 12 ổ, 36 TB thô. Dùng toàn bộ làm OSD cho pool index 3 bản sao thì còn khoảng 10 TB dùng được.
- Index khi cụm đầy cần khoảng 1,8 TB (file 3 giây), 2,8 TB (2 giây) hoặc 5,5 TB (1 giây), nên vừa với 10 TB NVMe ở cả ba mức. Quy tắc chung: index vừa khi kích thước file trung bình từ khoảng 55 KB trở lên (ước lượng 150 byte mỗi entry).
- HDD không cần NVMe làm DB/WAL: cả cụm chỉ có khoảng 57 triệu blob khi đầy, nên RocksDB trên HDD rất nhỏ. Đây là lợi ích trực tiếp của việc gói blob, và nó giải phóng toàn bộ NVMe cho index.
- EC 4+2 trên đúng 6 host dùng hết mọi host cho mỗi stripe. Khi một server chết, cụm vẫn phục vụ và chịu thêm được một lỗi nữa, nhưng không có host trống để tự dựng lại cho tới khi server đó quay lại. EC 3+2 giữ được khả năng tự phục hồi, đổi lại còn khoảng 3,3 PB dùng được.

Con số 8,64 GB mỗi nguá»n ghi mỗi ngày là giả định (3 MB mỗi 30 giây, ghi liên tục). Để 40.000 nguá»n ghi vừa cụm này ở thời hạn trung bình 47 ngày, mức trung bình thật phải dưới khoảng 2,0 GB mỗi nguá»n ghi mỗi ngày.

### Replica 3 so với EC 4+2 cho pool dữ liệu

EC 4+2 chứa gấp đôi replica 3 trên cùng phần cứng; replica 3 đổi lại khả năng tự phục hồi khi mất một server và đường ghi đơn giản hơn. Pool index là replica 3 trên NVMe ở cả hai phương án.

|  | Replica 3 | EC 4+2 |
| --- | --- | --- |
| Dung lượng dùng được (đầy 85%) | 1,84 PB | 3,67 PB |
| Ngân sách nguá»n ghi-ngày | khoảng 212.000 | khoảng 425.000 |
| Nguá»n ghi ở mức 7 ngày | khoảng 30.400 | khoảng 60.700 |
| Nguá»n ghi ở mức 30 ngày | khoảng 7.100 | khoảng 14.200 |
| Nguá»n ghi ở mức 45 ngày | khoảng 4.700 | khoảng 9.400 |
| Nguá»n ghi ở mức 90 ngày | khoảng 2.400 | khoảng 4.700 |
| Nguá»n ghi ở mức 180 ngày | khoảng 1.200 | khoảng 2.400 |
| Nguá»n ghi với phân bố hiện tại (trung bình 47 ngày) | khoảng 4.500 | khoảng 9.000 |
| Mức GB mỗi nguá»n ghi mỗi ngày để chứa 40.000 nguá»n ghi | dưới 1,0 | dưới 2,0 |
| Ghi xuống HDD cho mỗi 10.000 nguá»n ghi | 3,0 GB/s | 1,5 GB/s |
| Index khi cụm đầy, file 1 / 2 / 3 giây | 2,8 / 1,4 / 0,9 TB | 5,5 / 2,8 / 1,8 TB |
| File trung bình nhỏ nhất để index vừa 10 TB NVMe | khoảng 28 KB | khoảng 55 KB |
| Blob khi cụm đầy | khoảng 29 triệu | khoảng 57 triệu |
| Append vào blob | Kích thước bất kỳ | Bội số 16 KB, phải đệm |
| Mất một server | Tự dựng lại trên 5 server còn lại | Chạy thiếu mảnh tới khi server quay lại |
| Số lỗi đồng thời chịu được | 2 | 2 |

Các dòng về nguá»n ghi dùng giả định 8,64 GB mỗi nguá»n ghi mỗi ngày. Pool dữ liệu cấu hình được theo bucket, nên có thể đặt bucket lưu ngắn trên replica 3 và bucket lưu dài trên EC 4+2: bucket lưu ngắn chiếm ít dung lượng nên chi phí của replica 3 ở đó nhỏ.

## Quản lý dung lượng với phần cứng cố định

Phần cứng là một ngân sách cố định, và mỗi bucket có một hạn mức ghi mỗi ngày; đổi tỉ lệ giữa nguá»n ghi lưu dài và lưu ngắn chỉ là chỉnh các hạn mức đó sao cho tổng không vượt ngân sách.

```latex
\sum_{b} Q_b \times (N_b + d_b) \le B
```

Trong đó B là dung lượng dùng được (3,67 PB với EC 4+2, 1,84 PB với replica 3), Q là hạn mức ghi mỗi ngày của bucket, N là số ngày lưu, và d là phần đệm của cửa sổ nhóm (khoảng 2 giờ với bucket nhóm theo giờ, tới 2 ngày với bucket nhóm theo ngày).

### Đơn vị quy đổi

Một nguá»n ghi lưu một ngày tốn 8,64 GB (giả định), nên cụm có khoảng 425.000 nguá»n ghi-ngày với EC 4+2, hoặc khoảng 212.000 với replica 3. Bảng dưới tính cho EC 4+2; với replica 3 thì chia đôi số nguá»n ghi. Một nguá»n ghi ở mức lưu N ngày tiêu N nguá»n ghi-ngày: một nguá»n ghi 180 ngày bằng 4 nguá»n ghi 45 ngày hoặc gần 26 nguá»n ghi 7 ngày.

| Mức lưu | Chi phí mỗi nguá»n ghi | Nguá»n ghi tối đa nếu cả cụm dùng một mức |
| --- | --- | --- |
| 1 ngày | 8,6 GB | giới hạn bởi tốc độ ghi |
| 3 ngày | 26 GB | giới hạn bởi tốc độ ghi |
| 7 ngày | 60 GB | khoảng 60.700, cần kiểm tra tốc độ ghi |
| 30 ngày | 259 GB | khoảng 14.200 |
| 45 ngày | 389 GB | khoảng 9.400 |
| 90 ngày | 778 GB | khoảng 4.700 |
| 180 ngày | 1.555 GB | khoảng 2.400 |

Ngoài dung lượng còn hai trần khác. Tốc độ ghi: mỗi 10.000 nguá»n ghi là khoảng 1 GB/s dữ liệu, tức 1,5 GB/s xuống HDD với EC 4+2 hoặc 3,0 GB/s với replica 3; trần thật của cụm đo ở mốc M4. Index: vừa với NVMe khi file trung bình từ khoảng 55 KB trở lên, không phụ thuộc tỉ lệ giữa các mức lưu.

### Cơ chế trong gateway

- Đếm byte không cần quét: mỗi instance cộng số byte đã ghi vào entry manifest của (bucket, cửa sổ). Dung lượng đang dùng của mỗi bucket là tổng các cửa sổ còn sống.
- Dự báo thay vì nhìn mức đầy hiện tại: một nguá»n ghi 180 ngày mới thêm phải 180 ngày sau mới chiếm đủ chỗ. Gateway tính mức ổn định của mỗi bucket bằng lượng ghi trung bình mỗi ngày nhân với (N + d), và công bố qua metrics cùng với phần ngân sách còn lại tính theo nguá»n ghi-ngày.
- Hạn mức ghi mỗi ngày theo bucket: khi một bucket vượt Q trong ngày, gateway từ chối PUT mới của bucket đó với lỗi vượt hạn mức. Tổng các hạn mức được kiểm tra theo công thức trên mỗi khi đổi cấu hình, nên cấu hình vượt ngân sách bị từ chối ngay từ đầu.
- Tinh chỉnh: giảm Q của bucket lưu dài và tăng Q của bucket lưu ngắn, hoặc ngược lại. Phần đã ghi của bucket lưu dài vẫn chiếm chỗ cho tới khi hết hạn, nên dự báo tính cả phần này.
- Giảm N của một bucket giải phóng chỗ ngay ở lần chạy kế tiếp của job hết hạn, vì job tính theo rule hiện tại.
- Van an toàn khi cụm vượt ngưỡng đầy: bucket được đánh dấu co giãn có thời hạn “tối đa N, tối thiểu M ngày”, và job hết hạn cắt các cửa sổ cũ nhất của những bucket này trước. Đây là quyết định nghiệp vụ, mặc định tắt.

Phần này nằm ngoài PoC. PoC chỉ cần ghi số byte vào manifest ở mốc M2, để dự báo và hạn mức bật được về sau mà không đổi định dạng.

## Kiến trúc và thành phần

Toàn bộ trạng thái nằm trong hai pool RADOS: một pool cho index và manifest, một pool cho blob. Gateway không giữ trạng thái bền nào ngoài Ceph.

&#91;embedded content: kiến trúc · gateway, hai pool RADOS, job hết hạn\]

Gateway ghi dữ liệu vào blob trước rồi mới ghi index; job hết hạn đi theo chiều ngược lại, xoá index trước rồi mới xoá blob. Độ bền, nhân bản và tự phục hồi của cả hai pool do RADOS đảm nhiệm.

## Định dạng blob trên RADOS

Mỗi blob là một object RADOS chỉ được append, do đúng một instance gateway ghi, chứa các bản ghi nối tiếp nhau của cùng một bucket và cùng một ngày ghi.

Tên object: `blob.<bucket_id>.<yyyymmdd>.<instance_id>.<seq>` trong pool `pack.data`. Tên chứa ID instance nên hai gateway không bao giờ ghi chung một blob.

Mỗi bản ghi gồm header cố định 40 byte, rồi key, rồi dữ liệu:

| Trường | Số byte | Ý nghĩa |
| --- | --- | --- |
| magic | 4 | `BLB1`, đánh dấu đầu bản ghi khi quét blob |
| flags | 2 | Dự phòng (nén, mã hoá) |
| key\_len | 2 | Độ dài key |
| data\_len | 4 | Độ dài dữ liệu |
| mtime | 8 | Thời điểm ghi, mili giây Unix |
| md5 | 16 | Dùng làm ETag và so trùng khi client gửi lại |
| crc32c | 4 | Kiểm tra toàn vẹn dữ liệu |
| key | key\_len | Tên object |
| data | data\_len | Nội dung object |

Header nằm trong blob để dựng lại được index chỉ bằng cách quét blob. Index lưu offset của phần data, nên GET không phải đọc header.

Blob được đóng khi đạt 64 MB hoặc khi sang cửa sổ nhóm mới (giờ hoặc ngày, tuỳ bucket). Blob đã đóng không bao giờ bị ghi thêm.

### Ghi theo lô cho EC 4+2

Định dạng blob được thiết kế cho pool EC 4+2 trước; cùng mã đó chạy trên pool replica 3 mà không cần đệm.

- Mỗi lần append là một lô gồm nhiều bản ghi, đệm bằng byte 0 tới bội số của độ rộng stripe: 16 KB với EC 4+2 và stripe unit 4 KB. Gateway hỏi pool về yêu cầu căn lề lúc khởi động; pool replica không yêu cầu nên không đệm.
- Gateway gom các PUT đến trong vài mili giây, hoặc tới khi đủ khoảng 1 MB, vào một lô. Phần đệm trung bình 8 KB tính trên mỗi lô chứ không trên mỗi file, nên hao phí dưới 1% khi lô đầy. Đổi lại mỗi PUT chờ thêm vài mili giây.
- Mỗi lô bắt đầu ở biên stripe. Công cụ quét blob khi gặp vùng byte 0 thì nhảy tới biên 16 KB kế tiếp để tìm magic.
- Blob chỉ append nên không cần bật ghi đè trên pool EC.
- Đọc theo khoảng trên EC phải lấy dữ liệu từ cả 4 mảnh dữ liệu, nên GET có thể chậm hơn replica 3. Mức chênh đo ở mốc M4.
- Index và manifest luôn nằm ở pool replica 3 trên NVMe, vì pool EC không có omap.

Hành vi append căn lề trên EC là giả định chưa chạy thử; M1 phải kiểm chứng nó trước mọi việc khác.

## Index và manifest bằng omap

Index và manifest đều là object RADOS có omap, nằm trong pool replicated `pack.index` đặt trên SSD/NVMe. Pool EC không hỗ trợ omap nên pool này bắt buộc là replicated.

### Index object

- Tên: `idx.<bucket_id>.<yyyymmdd>.<source_id>`, một object cho mỗi nguá»n ghi mỗi ngày. Nguá»n ghi và ngày được tách từ object key theo mẫu cấu hình cho bucket.
- Khoá omap: phần còn lại của object key sau khi bỏ nguá»n ghi và ngày. Giá trị: instance\_id, cửa sổ và seq của blob, offset, length, crc32c, md5, mtime.
- Mỗi object index có tối đa 86.400 entry ở mức 1 giây một file, dưới ngưỡng 200.000 key mà Ceph bắt đầu cảnh báo large omap.
- Nếu phần còn lại của key sắp xếp được theo thời gian, đọc một khoảng thời gian của một nguá»n ghi là một lần đọc omap theo khoảng.
- Index chia theo ngày để khi hết hạn chỉ cần xoá nguyên object index, không xoá từng key.

### Quy tắc tách key

Object key có dạng `obj-00123/20261212233507/xxxxxxx.bin`: ID nguá»n ghi, thời điểm ghi 14 chữ số, rồi một phần ngẫu nhiên.

| Phần của key | Ví dụ | Dùng làm |
| --- | --- | --- |
| Đoạn thứ nhất | `obj-00123` | ID nguá»n ghi trong tên object index |
| 8 chữ số đầu của đoạn thứ hai | `20261212` | Ngày trong tên object index |
| Phần còn lại | `233507/xxxxxxx.bin` | Khoá omap, sắp xếp theo thời gian trong ngày |

- Thời điểm trong key tính theo UTC, để ngày trong key trùng với ngày dùng cho hết hạn.
- Key không khớp mẫu bị từ chối với lỗi 400.
- Client gửi lại một PUT phải dùng lại đúng phần ngẫu nhiên cũ. Nếu sinh số mới, file được lưu hai lần vì gateway coi đó là hai key khác nhau.
- Liệt kê theo prefix có chứa nguá»n ghi và ngày, ví dụ `obj-00123/20261212` hoặc `obj-00123/2026121223`, là một lần đọc omap theo khoảng. Gateway có thể hỗ trợ riêng dạng List này dù không hỗ trợ List tổng quát.

### Manifest

- Blob của một instance trong một cửa sổ được đánh số liên tiếp, nên manifest chỉ cần giữ seq lớn nhất: object `manifest.<bucket_id>` có khoá `<cửa sổ>/<instance_id>` với giá trị là seq cuối. Job hết hạn suy ra tên mọi blob từ 0 đến seq đó.
- Seq mới được ghi vào manifest trước lần append đầu tiên vào blob đó, để không có blob nào tồn tại mà manifest không biết.
- Danh sách nguá»n ghi có dữ liệu trong ngày nằm ở object `sources.<bucket_id>.<yyyymmdd>`, khoá omap là ID nguá»n ghi. Gateway thêm nguá»n ghi vào đây ở lần PUT đầu tiên của nguá»n ghi trong ngày và nhớ lại trong bộ nhớ. Job hết hạn dùng danh sách này để biết phải xoá những object index nào.
- Khoá omap được sắp xếp, nên job hết hạn liệt kê mọi cửa sổ cũ hơn một mốc bằng một lần đọc theo khoảng.
- Bucket có hơn khoảng 100.000 nguá»n ghi cần chia `sources` thành nhiều object theo hash của ID nguá»n ghi.

### Kích cỡ với tải ví dụ

Với 40.000 nguá»n ghi, mỗi ngày có 40.000 object index. Ở mức 1 giây một file, mỗi object khoảng 13 MB (ước lượng 150 byte mỗi entry; entry thực tế nhỏ hơn vì khoá omap chỉ là phần đuôi của key). Con số này cần đo ở mốc benchmark.

## Luồng PUT và GET

PUT chỉ trả thành công sau khi cả dữ liệu lẫn entry index đã được RADOS xác nhận; GET là một lần tra omap rồi một lần đọc theo khoảng.

### PUT

1. Kiểm tra kích thước. Object lớn hơn 4 MB bị từ chối.
2. Tách ID nguá»n ghi và ngày từ key để xác định object index. Key có ngày lệch quá một ngày so với hiện tại bị từ chối trong PoC, vì blob hết hạn theo thời điểm ghi còn index hết hạn theo ngày trong key.
3. Append bản ghi vào blob đang mở của instance cho (bucket, ngày) và chờ RADOS xác nhận. Mỗi (bucket, ngày) có một luồng ghi duy nhất; các PUT đến cùng lúc được gom vào một thao tác append.
4. Ghi entry vào object index của (nguá»n ghi, ngày), kèm điều kiện key chưa tồn tại, trong cùng một thao tác RADOS.
5. Nếu key đã tồn tại: md5 trùng thì trả thành công (client gửi lại), md5 khác thì trả 412.
6. Trả ETag cho client.

Điều kiện ở bước 4 dùng guard so sánh omap trong write op của librados, hoặc một hàm object class nhỏ nếu guard không diễn đạt được “key chưa tồn tại”. Điểm này cần kiểm chứng ngay ở mốc M2.

Hai PUT cùng key luôn rơi vào cùng một object index, nên kiểm tra trùng chính xác với mọi key, không phụ thuộc ngày ghi.

### GET và HEAD

1. Tách ID nguá»n ghi và ngày từ key, suy ra object index.
2. Tra key trong object index đó. Không thấy thì trả 404.
3. Nếu mtime của entry cộng N ngày đã qua thì trả 404, dù blob chưa bị xoá.
4. Đọc đúng khoảng (offset, length) từ blob, có điều chỉnh theo header Range. Blob không còn thì trả 404.
5. Với lần đọc toàn bộ object, đối chiếu crc32c trước khi trả.

GET luôn tốn một lần tra omap và một lần đọc blob, với mọi thời hạn lưu từ 1 đến 180 ngày.

## Job hết hạn

Mỗi ngày job xoá toàn bộ index và blob của những ngày ghi đã quá hạn, với chi phí tỉ lệ theo số blob chứ không theo số object.

1. Lấy khoá độc quyền trên `manifest.<bucket_id>` bằng cơ chế lock của RADOS, có thời hạn và gia hạn định kỳ, để chỉ một instance chạy.
2. Tính mốc: thời điểm hiện tại trừ N ngày, trừ thêm một cửa sổ nhóm làm đệm. N đọc từ rule hiện tại của bucket, nên đổi rule có hiệu lực ngay với dữ liệu cũ.
3. Đọc từ manifest mọi ngày cũ hơn mốc.
4. Với mỗi cửa sổ quá hạn: xoá các object index và danh sách nguá»n ghi của ngày, rồi xoá các blob, cuối cùng xoá các khoá manifest tương ứng.

Thứ tự ở bước 4 đảm bảo job chết giữa chừng vẫn an toàn: manifest còn thì lần chạy sau làm lại, và mọi lệnh xoá đều coi “không tồn tại” là thành công. Xoá index trước để GET trả 404 sạch thay vì trỏ vào blob đã mất.

Với tải thực tế (khoảng 346 TB mỗi ngày), một ngày hết hạn là khoảng 5,4 triệu blob cộng các object index của ngày đó, thay cho 115 triệu đến 3,5 tỉ object. Số lệnh xoá chạy đồng thời phải cấu hình được để không ảnh hưởng tải của client.

## Xử lý lỗi và khôi phục

Mọi lỗi giữa chừng chỉ để lại rác tự mất khi hết hạn, không để lại object đã xác nhận mà đọc không được.

| Tình huống | Hậu quả | Cách xử lý |
| --- | --- | --- |
| Gateway chết sau khi append, trước khi ghi index | Byte thừa trong blob, client chưa nhận thành công | Không làm gì; client gửi lại, byte thừa mất khi blob hết hạn |
| Gateway chết sau khi ghi index, trước khi trả lời | Client gửi lại cùng key | md5 trùng nên trả thành công |
| Hai instance PUT cùng key cùng lúc | Chỉ một entry index được ghi | Điều kiện "key chưa tồn tại" chọn một bên; bên kia nhận thành công hoặc 412 theo md5 |
| Instance chết khi blob đang mở | Blob dở dang, không ai ghi tiếp | Vẫn đọc được; job hết hạn xoá theo ngày, không phụ thuộc trạng thái đóng |
| Object index hỏng hoặc mất | GET trả 404 cho nguá»n ghi đó trong ngày đó | Công cụ rebuild quét blob của ngày đó và ghi lại entry |
| Job hết hạn chết giữa chừng | Một ngày bị xoá dở | Lần chạy sau làm lại; lệnh xoá có tính lặp lại an toàn |
| Đổi rule dài hơn hoặc ngắn hơn | Hạn của dữ liệu cũ thay đổi | Không phải ghi lại gì; job và GET đều tính theo rule hiện tại |
| Đồng hồ các gateway lệch quanh nửa đêm | Object rơi vào ngày liền kề | Vô hại; sai số tối đa một ngày, đã nằm trong ngày đệm |

## Kế hoạch dev theo mốc

Bốn mốc đầu dựng và đo thư viện lưu trữ độc lập với RGW; chỉ mốc cuối mới đụng vào mã RGW, khi thiết kế lưu trữ đã được chứng minh.

| Mốc | Nội dung | Xong khi |
| --- | --- | --- |
| M1 | Thư viện ghi và đọc blob, CLI put/get theo vị trí | Trên pool EC 4+2: ghi 1 triệu object vào blob theo lô căn 16 KB, đọc lại đúng crc; blob tự đóng ở 64 MB |
| M2 | Index omap, manifest, điều kiện chống ghi đè, GET theo key | PUT trùng key bị từ chối đúng; hai tiến trình ghi song song không mất entry |
| M3 | Job hết hạn có lock, công cụ rebuild index, thử kill tiến trình | Kill ở mọi bước của PUT và của job mà không mất object đã xác nhận |
| M4 | Benchmark so với RGW trên cùng cụm, chạy cả pool EC 4+2 và replica 3 | Có số cho mọi chỉ số ở phần Benchmark |
| M5 | Bọc thư viện thành filter SAL, chạy trên cụm vstart | PUT và GET qua S3 vào bucket bật gói; bucket không bật gói vẫn chạy như RGW gốc |

M5 viết theo nhánh Squid, khớp với Ceph 19.2.7 đang chạy. API SAL thay đổi giữa các bản phát hành, nên mỗi lần nâng Ceph phải port lại filter.

## Benchmark và tiêu chí thành công

PoC đạt nếu hết hạn một ngày dữ liệu nhanh hơn lifecycle của RGW ít nhất một bậc độ lớn, mà PUT và GET không chậm hơn RGW trên cùng cụm. Các ngưỡng dưới đây là đề xuất.

| Chỉ số | Cách đo | Ngưỡng đề xuất |
| --- | --- | --- |
| Thời gian hết hạn một ngày | Xoá 10 triệu object của một ngày, so với LC của RGW | Nhanh hơn ít nhất 10 lần |
| Số object RADOS cho 10 triệu object | Đếm trong hai pool | Khoảng 16.000, so với hơn 10 triệu của RGW |
| Thông lượng PUT object 100 KB | Nhiều client song song, cùng số gateway | Không thấp hơn RGW |
| Độ trễ GET p99 | Đọc ngẫu nhiên | Không cao hơn RGW |
| Đọc một khoảng thời gian của một nguá»n ghi | Đọc omap theo khoảng 1 giờ rồi đọc các blob liên quan | Ghi nhận, phục vụ xem lại object |
| Ảnh hưởng của job hết hạn | Độ trễ PUT và GET trong lúc job chạy | Tăng không quá 20% |
| Dung lượng index | Kích thước RocksDB của pool index trên mỗi triệu object | Ghi nhận để tính dung lượng SSD |
| EC 4+2 so với replica 3 | Chạy lại các phép đo PUT, GET và hết hạn trên cả hai loại pool | Chọn EC 4+2 nếu PUT và GET đạt ngưỡng; nếu không thì replica 3 cho cụm đó |

## Câu hỏi mở

Đã chốt: không cần List object, rule lifecycle đặt theo bucket, không cần multisite, Ceph 19.2.7, định dạng object key, phân bố nguá»n ghi theo mức lưu, object lớn nhất 4 MB, cụm 6 server với 60 HDD 18 TB và 2 NVMe 3 TB mỗi máy, thiết kế ưu tiên EC 4+2 (replica 3 hay EC 4+2 do benchmark trên từng cụm quyết định). Còn một điểm mở:

- [ ] Dung lượng thật mỗi nguá»n ghi mỗi ngày, đo trên cụm đang chạy. Con số 8,64 GB là giả định; nó quyết định cụm 6 server chứa được bao nhiêu nguá»n ghi. Không chặn PoC.
