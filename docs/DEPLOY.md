# Chạy thử packgw trên cụm S3 (Ceph + RGW) có sẵn

Mục tiêu: thử gateway trên cụm thật mà **không đụng** vào RGW, pool hay bucket đang chạy.
Gateway chỉ dùng hai pool mới, một bucket thử mới, và một cổng HAProxy riêng (18080).

## 0. Điều kiện

- Ceph của cụm nên là Squid 19.2.x (gateway build với librados 19.2.7). Kiểm tra: `ceph versions`.
  Reef 18.2 hoặc Tentacle 20.x thường vẫn nói chuyện được với client 19.2.7, nhưng chưa thử.
- Node chạy gateway phải vào được mạng public của Ceph (mon và mọi OSD) và vào được RGW.
  Đơn giản nhất: chạy ngay trên các node RGW, dùng `--network host`.
- Docker hoặc Podman trên node chạy gateway.

## 1. Đưa image sang cụm

Trên máy dev:

    make image                                   # go-rgw/packgw:dev
    make test-tools                              # bin/s3bench, bin/chunkdiff (Go thuần, chạy được ở mọi máy Linux x86_64)
    sudo docker save go-rgw/packgw:dev | gzip > packgw-image.tar.gz

Chép `packgw-image.tar.gz`, thư mục `deploy/test/` và `bin/` sang node của cụm, rồi:

    gunzip -c packgw-image.tar.gz | sudo docker load

(Có registry nội bộ thì `docker tag` + `docker push` thay cho save/load.)

## 2. Tạo pool, user (node admin của Ceph)

Xem và sửa tham số đầu file `deploy/test/ceph-setup.sh` (device class HDD/NVMe, failure domain, số PG), rồi:

    HDD_CLASS=hdd INDEX_CLASS=ssd FAILURE_DOMAIN=host PG_DATA=256 PG_INDEX=32 \
      ./deploy/test/ceph-setup.sh

Script chỉ **tạo mới** (chạy lại không sao):
- rule `packgw-data-rep` và pool `pack.test.data.rep3` (replica 3, min_size 2) trên HDD;
- rule `packgw-index-rep` và pool `pack.test.index` (replica 3) trên NVMe;
- client `client.packgw` chỉ có quyền trên hai pool đó;
- user RGW `packgw-reader` chỉ có quyền đọc (`users=read;buckets=read`).

Kết quả ở `./packgw-ceph/`: `ceph.conf`, `ceph.client.packgw.keyring`, `rgw-reader.env`.
Hai file sau là bí mật: chỉ chép sang node chạy gateway, không đưa vào git.

Thiết kế chỉ dùng replica 3 (xem `docs/DESIGN-rep3.md`): không cần căn lề, không đệm dữ liệu, mất 1 host vẫn ghi đọc bình thường.
Một host hỏng thì pool vẫn đọc/ghi được nhưng không tự phục hồi về đủ 6 mảnh cho tới khi host quay lại.

## 3. Tạo bucket thử trong RGW

Gateway hỏi RGW (admin API) chủ của bucket và secret của access key, nên bucket phải có trong RGW.
Dùng một user S3 thật của cụm (hoặc tạo user thử bằng `radosgw-admin user create`):

    aws --endpoint-url http://RGW_HOST:PORT s3 mb s3://packgw-test

Bucket này trong RGW sẽ luôn rỗng: dữ liệu ghi qua gateway nằm trong pool của packgw.

## 4. Sửa cấu hình và chạy gateway

Sửa `deploy/test/packgw.yaml`:
- `rgw.endpoint`: địa chỉ RGW đang chạy;
- `key_pattern`: khớp dạng key nguá»n ghi thật (mặc định `{source}/{yyyymmddhhmmss}/{rest}`);
- `retention_days`: để 2 ngày khi thử, job hết hạn sẽ xoá dữ liệu cũ hơn mức này.

Trên mỗi node chạy gateway (thử 1 instance trước, sau đó 3):

    sudo docker run -d --name packgw --restart unless-stopped --network host \
      --env-file ./packgw-ceph/rgw-reader.env \
      -v ./packgw-ceph:/etc/ceph:ro \
      -v ./deploy/test/packgw.yaml:/etc/packgw/packgw.yaml:ro \
      go-rgw/packgw:dev

    curl -s localhost:8080/_packgw/health        # 200 khi đã nối được RADOS
    sudo docker logs packgw | tail

Gateway nghe cổng 8080; đổi `listen` nếu cổng đã bị chiếm.

## 5. HAProxy trên cổng riêng

Sửa địa chỉ trong `deploy/test/haproxy.cfg` (các gateway và RGW), rồi:

    sudo docker run -d --name packgw-haproxy --network host \
      -v ./deploy/test/haproxy.cfg:/usr/local/etc/haproxy/haproxy.cfg:ro \
      -v ./deploy/test/buckets.map:/usr/local/etc/haproxy/buckets.map:ro \
      haproxy:3.2

Client trỏ vào `http://HAPROXY_HOST:18080`: bucket `packgw-test` đi vào gateway, mọi bucket khác đi vào RGW như cũ.
Endpoint S3 đang dùng của cụm không thay đổi.

## 6. Kiểm tra

    # PUT/GET bằng key S3 của chủ bucket
    echo hello > /tmp/x
    aws --endpoint-url http://HAPROXY_HOST:18080 s3 cp /tmp/x s3://packgw-test/src001/20261213120000/a.jpg
    aws --endpoint-url http://HAPROXY_HOST:18080 s3 cp s3://packgw-test/src001/20261213120000/a.jpg -

    # Dữ liệu nằm trong pool của packgw
    rados -p pack.test.data.rep3 ls | head
    rados -p pack.test.index ls | head

Key không khớp `key_pattern` sẽ bị từ chối. Liệt kê bucket (`aws s3 ls s3://packgw-test`) trả 501: gateway chưa hỗ trợ ListObjects.
Với AWS CLI/SDK bản mới, PUT dạng `aws-chunked` đã được hỗ trợ.

## 7. Đo tải nhẹ

Bắt đầu thấp, tăng dần, theo dõi `ceph -s` và độ trễ của RGW đang phục vụ thật:

    ./bin/s3bench -mode put -endpoint http://HAPROXY_HOST:18080 -bucket packgw-test \
      -ak ACCESS_KEY -sk SECRET_KEY -size 102400 -c 16 -d 60s -keys keys.txt
    ./bin/s3bench -mode get -endpoint http://HAPROXY_HOST:18080 -bucket packgw-test \
      -ak ACCESS_KEY -sk SECRET_KEY -c 16 -d 60s -keys keys.txt -once

So với RGW: tạo thêm một bucket thường (không có trong `buckets.map`) và chạy cùng lệnh vào bucket đó.
`-sk` lộ secret trong danh sách tiến trình của máy chạy thử: dùng user thử, xoá sau khi xong.

## 8. Gỡ bỏ

    sudo docker rm -f packgw packgw-haproxy
    radosgw-admin user rm --uid=packgw-reader
    ceph auth rm client.packgw
    # Xoá dữ liệu thử (cần mon_allow_pool_delete=true tạm thời):
    ceph osd pool rm pack.test.data.rep3 pack.test.data.rep3 --yes-i-really-really-mean-it
    ceph osd pool rm pack.test.index pack.test.index --yes-i-really-really-mean-it
    ceph osd crush rule rm packgw-data-rep
    ceph osd crush rule rm packgw-index-rep
    aws --endpoint-url http://RGW_HOST:PORT s3 rb s3://packgw-test
