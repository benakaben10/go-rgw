# go-rgw (packgw)

Gateway S3 viết bằng Go, gói object nhỏ của camera thành blob lớn trên Ceph RADOS (thiết kế C),
chạy song song với RGW gốc sau HAProxy. Ceph 19.2.7, Go 1.27, mọi thao tác dev chạy trong container.

- Thiết kế: `docs/DESIGN-go-gateway.md`, `docs/DESIGN-poc-blob-ceph.md`
- Kết quả đo so với RGW: `docs/RESULTS.md` (số liệu thô ở `bench/results/`)
- Trạng thái: `docs/STATUS.md`
- Chạy thử trên cụm có sẵn: `docs/DEPLOY.md`

## Dev

    make dev-image        # image go-rgw/dev (Go 1.27 + librados 19.2.7)
    make cluster-up       # cụm Ceph 19.2.7 một container: HDD giả lập, DB/WAL và index trên NVMe
    make test             # unit test
    make itest            # integration test trên cụm dev
    make image            # image runtime go-rgw/packgw:dev
    make ceph-src         # (tuỳ chọn) mã nguồn Ceph v19.2.7 vào third_party/

Key và mật khẩu trong `compose.yaml`, `dev/cluster/start.sh`, `deploy/dev/` là giá trị cố định chỉ dùng cho cụm dev.
