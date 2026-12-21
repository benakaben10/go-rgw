# Phiên bản Go: gateway S3 tối giản

Phiên bản này thay filter trong RGW bằng một gateway viết bằng Go, nói chuyện thẳng với RADOS qua go-ceph. Định dạng blob, index theo (nguá»n ghi, ngày), manifest, job hết hạn và các bảng dung lượng giữ nguyên như ở phiên bản C; tab này chỉ mô tả phần khác.

## Khác gì so với phiên bản filter RGW

Chỉ lớp nhận request S3 thay đổi: RGW không còn nằm trên đường ghi và đọc của bucket nguá»n ghi, nhưng vẫn là nơi quản lý user, key và các bucket khác.

|  | Filter trong RGW | Gateway Go |
| --- | --- | --- |
| Lớp S3 | Của RGW, đầy đủ | Tự viết, chỉ phần đang dùng |
| Ngôn ngữ và build | C++ trong cây mã Ceph | Go, một binary, liên kết librados qua cgo |
| User và key | Của RGW | Đọc từ RGW qua admin API, có cache |
| Khi nâng Ceph | Phải port filter theo API SAL mới | Chỉ cần librados khớp phiên bản |
| Phân quyền | ACL, bucket policy, IAM của RGW | Theo chủ bucket, đủ cho bucket nguá»n ghi hiện tại |
| Thư viện lưu trữ | C++ trên librados | Go trên go-ceph, cùng định dạng trên đĩa |

## Kiến trúc

HAProxy tách request theo bucket: bucket nguá»n ghi đi vào gateway Go, phần còn lại đi vào RGW như hiện tại.

&#91;embedded content: kiến trúc · client, HAProxy, gateway Go, RGW, hai pool RADOS\]

Gateway Go ghi và đọc thẳng hai pool RADOS, và chỉ hỏi RGW để lấy secret key cùng chủ bucket. RGW không nằm trên đường dữ liệu của bucket nguá»n ghi.

## Phạm vi S3

Gateway chỉ cài đặt những thao tác mà hệ thống nguá»n ghi dùng; mọi thao tác khác trả lỗi S3 chuẩn dạng XML.

| Thao tác | Hỗ trợ | Ghi chú |
| --- | --- | --- |
| PUT object | Có | Tối đa 4 MB, một lần gửi |
| GET object, có Range | Có |  |
| HEAD object | Có |  |
| List theo prefix chứa nguá»n ghi và ngày | Tuỳ chọn | Một lần đọc omap theo khoảng |
| DELETE object | Từ chối | Dữ liệu chỉ hết hạn theo rule |
| Ghi đè object | Từ chối | Trả 412 nếu nội dung khác, thành công nếu trùng md5 |
| Multipart, versioning, tagging, object lock | Không |  |
| API về ACL, bucket policy, lifecycle | Không | Rule hết hạn nằm trong cấu hình gateway |
| Tạo và xoá bucket, quản lý user và key | Ở RGW | Gateway không cài đặt |

## Xác thực và phân quyền

Gateway kiểm chữ ký bằng chính secret key của RGW, nên client và các presigned URL đang phát hành không phải đổi gì.

### Chữ ký

- Bốn dạng phải hỗ trợ: SigV4 trong header, SigV4 presigned, SigV2 trong header, SigV2 presigned.
- SigV4: chấp nhận payload ký bằng sha256 và `UNSIGNED-PAYLOAD`. Body tối đa 4 MB được đọc hết vào bộ nhớ nên kiểm hash trước khi ghi.
- SigV2: client gọi theo kiểu path (host/bucket/key), nên đường dẫn chuẩn hoá trong chuỗi ký là /bucket/key. Kiểu virtual host không được hỗ trợ.
- Presigned: kiểm thời điểm hết hạn. Chữ ký trong header: cho phép lệch đồng hồ 15 phút.
- So sánh chữ ký bằng `hmac.Equal` để tránh lộ thông tin qua thời gian.

### Key và user

- Tra user theo access key qua admin API của RGW (`GET /admin/user?access-key=...`), bằng một tài khoản chỉ có cap `users=read` và `buckets=read`. Gói `rgw/admin` của go-ceph bọc sẵn API này.
- Cache kết quả 60 giây; access key không tồn tại cũng được cache, 10 giây, để chặn dò key.
- Key bị thu hồi ở RGW còn hiệu lực tới khi cache hết hạn.
- Gateway giữ secret key của mọi user trong bộ nhớ, nên phải được bảo vệ ngang RGW: mạng nội bộ, không ghi secret ra log.

### Phân quyền

- User đã ký phải là chủ của bucket; chủ bucket đọc từ admin API và cache. Quy tắc này khớp với bucket policy hiện tại của các bucket nguá»n ghi, vốn chỉ cho chủ bucket truy cập.
- Gateway không đọc tài liệu policy của bucket. Nếu policy có thêm điều kiện ngoài quyền của chủ bucket, ví dụ giới hạn IP nguồn hoặc bắt buộc TLS, các điều kiện đó phải được đặt lại ở HAProxy hoặc trong cấu hình gateway.

### Kiểm thử vi sai

Ghi lại một bộ request và presigned URL thật của cả bốn dạng, gửi tới RGW và tới gateway. Kết quả chấp nhận hay từ chối phải trùng nhau ở mọi trường hợp, kể cả URL hết hạn, sai chữ ký và sai key.

## Cấu trúc mã

Mã chia thành các package nhỏ, trong đó chỉ `radosx` gọi go-ceph, để phần còn lại kiểm thử được mà không cần cụm Ceph.

| Package | Trách nhiệm |
| --- | --- |
| `cmd/packgw` | Khởi động, nạp cấu hình, HTTP server |
| `s3api` | Định tuyến request, đọc header, trả lỗi XML |
| `auth` | SigV2, SigV4, presigned, cache key và chủ bucket |
| `keyparse` | Tách ID nguá»n ghi, ngày và phần đuôi từ object key |
| `blob` | Định dạng bản ghi, ghi theo lô, đóng blob |
| `index` | Index omap theo (nguá»n ghi, ngày), danh sách nguá»n ghi trong ngày |
| `manifest` | Seq blob và số byte theo (bucket, cửa sổ) |
| `expiry` | Job hết hạn có lock |
| `radosx` | Bọc go-ceph: giới hạn số thao tác đồng thời, thời gian chờ, metrics |
| `tools/rebuild` | Dựng lại index bằng cách quét blob |

## Đường ghi

Mỗi (bucket, cửa sổ) có một goroutine ghi duy nhất; các PUT gửi bản ghi vào channel của nó và chờ kết quả, nên việc gom lô cho EC 4+2 không cần khoá.

1. Xác thực, phân quyền, từ chối nếu `Content-Length` lớn hơn 4 MB.
2. Đọc body vào buffer lấy từ `sync.Pool`, tính md5 và crc32c.
3. Tách key thành nguá»n ghi, ngày và phần đuôi. Key không khớp mẫu thì trả 400.
4. Gửi bản ghi vào channel của goroutine ghi. Goroutine gom các bản ghi đến trong 2 mili giây hoặc tới khi đủ 1 MB, đệm tới bội số của `Alignment()`, gọi `Append` một lần, rồi báo offset cho từng PUT.
5. Ghi entry vào object index của (nguá»n ghi, ngày).
6. Trả 200 kèm ETag.

### Chống ghi đè

go-ceph không có guard so sánh omap trong write op, nên điều kiện “key chưa tồn tại” làm theo kiểu khoá lạc quan:

1. Đọc entry của key và phiên bản hiện tại của object index trong một read op.
2. Nếu key đã có: md5 trùng thì trả thành công, khác thì trả 412.
3. Nếu chưa có: ghi bằng `WriteOp` gồm `AssertVersion` với phiên bản vừa đọc và `SetOmap`.
4. Nếu `AssertVersion` thất bại vì có ghi khác chen vào, quay lại bước 1.

Xung đột hiếm, vì một object index chỉ nhận ghi của một nguá»n ghi, khoảng một lần mỗi giây. Cái giá là thêm một lần đọc index cho mỗi PUT. Chế độ thay thế là tin vào key duy nhất (key có thời điểm và phần ngẫu nhiên) và bỏ bước đọc; chọn sau khi đo ở mốc G5.

### Giới hạn tài nguyên

- Mỗi lời gọi go-ceph chặn một luồng hệ điều hành trong lúc chờ. `radosx` dùng semaphore, ví dụ 256 thao tác đồng thời cho mỗi instance.
- Mỗi PUT đang xử lý giữ tối đa 4 MB. Số PUT đồng thời được giới hạn để bộ nhớ không vượt mức cấu hình; vượt thì trả 503 kèm `Retry-After`.
- Thứ tự bước 4 rồi bước 5 giữ nguyên tắc của tab chính: dữ liệu được RADOS xác nhận trước khi index trỏ tới nó.

## Đường đọc

GET là một lần tra omap và một lần đọc theo khoảng, và instance nào cũng đọc được blob của instance khác.

1. Xác thực (phần lớn là presigned URL) và phân quyền.
2. Tách key, gọi `GetOmapValuesByKeys` trên object index của (nguá»n ghi, ngày). Không thấy thì trả 404.
3. Nếu mtime của entry cộng N ngày đã qua thì trả 404.
4. Tính khoảng cần đọc theo header `Range`, gọi `Read` trên blob với offset tương ứng. Object tối đa 4 MB nên đọc một lần rồi ghi ra response.
5. Với lần đọc toàn bộ object, đối chiếu crc32c trước khi trả.

HEAD dừng ở bước 3 và trả kích thước, ETag, mtime từ entry index, không đụng tới blob.

## Job hết hạn và cấu hình bucket

Job hết hạn là một goroutine trong mọi instance, nhưng chỉ instance giữ được lock mới chạy; logic xoá giống hệt tab chính.

- Lock: `LockExclusive` trên object manifest của bucket, có thời hạn và được gia hạn định kỳ. Instance chết thì lock tự hết hạn và instance khác tiếp quản.
- Chu kỳ: mỗi giờ cho bucket nhóm blob theo giờ, mỗi ngày cho bucket nhóm theo ngày.
- Số lệnh xoá đồng thời có giới hạn riêng, tách khỏi semaphore của đường ghi và đọc.

Rule hết hạn không lấy từ lifecycle của RGW mà nằm trong file cấu hình của gateway, nạp lại được không cần khởi động lại. Mỗi bucket nguá»n ghi khai báo:

| Trường | Ví dụ | Ý nghĩa |
| --- | --- | --- |
| `bucket` | `obj-45d` | Tên bucket, phải tồn tại ở RGW |
| `retention_days` | `45` | Số ngày lưu N |
| `window` | `day` | Cửa sổ nhóm blob: `hour` cho N từ 7 trở xuống, `day` cho N từ 30 trở lên |
| `data_pool` | `pack.data.ec42` | Pool chứa blob; đổi sang pool replica 3 không cần sửa mã |
| `key_pattern` | `{source}/{yyyymmddhhmmss}/{rest}` | Cách tách nguá»n ghi và ngày từ key |
| `dedupe` | `check` | `check` để chặn ghi đè, `trust` để tin key duy nhất |

Lifecycle của RGW trên các bucket này phải tắt. Bucket vẫn tồn tại ở RGW để giữ chủ sở hữu, nhưng không chứa object nào ở đó.

## go-ceph: thao tác cần dùng

go-ceph có sẵn mọi thao tác thiết kế cần, trừ guard so sánh omap; chỗ thiếu đó được thay bằng `AssertVersion` như mô tả ở Đường ghi.

| Nhu cầu | Hàm trong go-ceph | Trạng thái |
| --- | --- | --- |
| Append vào blob | `IOContext.Append` | Có |
| Hỏi yêu cầu căn lề của pool | `IOContext.RequiresAlignment`, `IOContext.Alignment` | Có |
| Đọc theo khoảng | `IOContext.Read` với offset | Có |
| Ghi entry omap | `WriteOp.SetOmap` | Có |
| Tra omap theo key | `ReadOp.GetOmapValuesByKeys` | Có |
| Đọc omap theo khoảng | `IOContext.ListOmapValues` | Có |
| Lock cho job hết hạn | `IOContext.LockExclusive`, `Unlock` | Có |
| Ghi có điều kiện theo phiên bản | `WriteOp.AssertVersion` | Có |
| Ghi có điều kiện theo giá trị omap | Không có | Thiếu |
| Admin API của RGW | Gói `rgw/admin` | Có |

Nguồn: [tài liệu gói rados của go-ceph](https://pkg.go.dev/github.com/ceph/go-ceph/rados), [gói rgw/admin](https://pkg.go.dev/github.com/ceph/go-ceph/rgw/admin), [Admin Operations của Ceph](https://docs.ceph.com/en/latest/radosgw/adminops/).

Ba điểm phải kiểm chứng bằng mã chạy thật ở mốc G1 và G2:

- Append căn lề trên pool EC 4+2 hoạt động đúng như giả định, và `Alignment()` trả 16 KB với cấu hình pool của cụm.
- Cách lấy phiên bản object sau một lần đọc để đưa vào `AssertVersion`. Nếu phiên bản gắn với `IOContext` chứ không với từng thao tác, `radosx` phải dùng một nhóm `IOContext` riêng cho các cặp đọc rồi ghi, không dùng chung giữa các goroutine.
- Thông lượng khi mỗi thao tác là một lời gọi cgo chặn luồng; nếu không đủ thì tăng số instance trước khi tối ưu.

Build cần cgo và gói phát triển librados khớp Ceph 19.2.x. Image nên dựng từ image Ceph cùng phiên bản với cụm.

## Triển khai và chuyển đổi

Gateway chạy song song với RGW sau cùng một hostname, và việc chuyển đổi không cần di trú dữ liệu vì object key mang ngày ghi.

### Triển khai

- Gateway không giữ trạng thái bền, chạy từ 3 instance trở lên dưới dạng container. Mỗi instance có ID duy nhất gồm hostname và thời điểm khởi động, dùng trong tên blob.
- HAProxy đứng trước, định tuyến theo đoạn đầu của đường dẫn, tức tên bucket: bucket nguá»n ghi vào gateway Go, mọi bucket khác vào RGW. Hostname không đổi nên presigned URL đã phát hành vẫn hợp lệ.
- User, key và bucket tiếp tục được tạo ở RGW. Bật gói cho một bucket là thêm nó vào cấu hình gateway và vào file map định tuyến của HAProxy.

### Cấu hình HAProxy

- Một frontend và hai backend: `be_packgw` cho gateway Go, `be_rgw` cho RGW. Backend được chọn bằng một file map theo đoạn đầu của đường dẫn, tức tên bucket; bucket không có trong map đi vào RGW.
- Bật gói cho một bucket là thêm một dòng vào file map rồi nạp lại HAProxy, không ngắt kết nối đang chạy.
- Header `Host` và đường dẫn phải được chuyển tiếp nguyên vẹn, vì cả hai nằm trong chuỗi ký của SigV2 và SigV4.
- Cân bằng tải kiểu `leastconn`. `maxconn` của mỗi server gateway đặt bằng giới hạn PUT đồng thời của nó, để request vượt mức xếp hàng ở HAProxy thay vì bị gateway trả 503.
- Health check HTTP gọi một đường dẫn riêng của gateway; đường dẫn này chỉ trả 200 khi gateway còn kết nối được RADOS.
- TLS kết thúc ở HAProxy; gateway nhận HTTP trong mạng nội bộ.

### Chuyển đổi một bucket

1. Chọn mốc T và khai báo trong cấu hình gateway.
2. Từ T, mọi PUT của bucket đi vào gateway.
3. GET có ngày trong key từ T trở đi do gateway phục vụ; GET có ngày trước T được gateway chuyển tiếp nguyên vẹn sang RGW.
4. Dữ liệu cũ trong RGW hết hạn theo lifecycle cũ, lâu nhất là 180 ngày. Sau đó tắt lifecycle của RGW trên bucket này.

### Quay lui

Xoá bucket khỏi file map của HAProxy để PUT quay về RGW. Object đã ghi qua gateway vẫn đọc được qua gateway cho tới khi hết hạn, nên gateway phải tiếp tục chạy trong thời gian đó.

## Mốc dev

Năm mốc đều viết bằng Go và chính là sản phẩm; không có bước chuyển từ thư viện thử nghiệm sang gateway thật.

| Mốc | Nội dung | Xong khi |
| --- | --- | --- |
| G1 | `radosx` và `blob`: append theo lô trên pool EC 4+2, đọc lại theo khoảng | Ghi 1 triệu object, đọc lại đúng crc; `Alignment()` và append căn lề chạy đúng trên cụm thử |
| G2 | `keyparse`, `index`, `manifest`, chống ghi đè bằng `AssertVersion` | Hai tiến trình PUT cùng key cho đúng một entry; PUT lặp lại cùng nội dung trả thành công |
| G3 | `expiry`, `tools/rebuild`, thử kill tiến trình | Kill ở mọi bước của PUT và của job mà không mất object đã xác nhận |
| G4 | `s3api` và `auth` với bốn dạng chữ ký, cache key từ RGW | Bộ request thật cho kết quả trùng với RGW ở mọi trường hợp |
| G5 | Benchmark trên EC 4+2 và replica 3, so với RGW | Có số cho mọi chỉ số ở phần Benchmark của tab chính, và chọn được chế độ chống ghi đè |

G1 đến G3 không cần lớp S3 và chạy được bằng một CLI nhỏ. G4 có thể làm song song với G2 và G3 vì chỉ phụ thuộc RGW.

## Câu hỏi mở

Đã chốt: bucket nguá»n ghi chỉ cho chủ bucket truy cập, và client gọi theo kiểu path. Hai câu còn lại chỉ quyết định khối lượng của lớp S3.

- [ ] Có client nào upload bằng SigV4 ký theo từng chunk (`aws-chunked`) không? Nếu có, `auth` phải giải mã thêm định dạng này.
- [ ] Chặn ghi đè là yêu cầu bắt buộc, hay đủ để tin rằng key có thời điểm và phần ngẫu nhiên là duy nhất?
