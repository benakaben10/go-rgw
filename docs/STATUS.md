# Trang thai trien khai gateway Go (packgw)

Cap nhat: 2026-12-12. Thiet ke: `docs/DESIGN-go-gateway.md`, dinh dang luu tru: `docs/DESIGN-poc-blob-ceph.md`. Ma nguon Ceph tham chieu: `third_party/ceph-v19.2.7` (tag v19.2.7, khong commit).

## Moi truong dev (toan bo trong container)

| Thanh phan | Image / lenh |
| --- | --- |
| Build, test | `go-rgw/dev` (Go 1.27.5, librados2 + librados-devel 19.2.7 tren `quay.io/ceph/ceph:v19.2.7`) |
| Cum Ceph thu | service `ceph` trong `compose.yaml`: 1 mon, 1 mgr, 6 OSD tren HDD gia lap, 3 OSD nhanh cho index, 1 RGW cong 8000 (them 3 RGW TLS cong 443 o container `rgw1..3` va HAProxy `:443` TLS 1.3, CA noi bo `dev/tls/gen.sh`, cong 443 khong publish ra host: `docs/TEST-PLAN.md`, `docs/REPORT-prodlike.md` muc 12). Mac dinh `CLUSTER_PROFILE=prodlike` (tu 2026-12-15: DB/WAL tren HDD, tre 9 ms, 6 host ao, class `ssd`, cau hinh RGW/OSD cua prod, `docs/REPORT-prodlike.md`); `CLUSTER_PROFILE=legacy` cho cum cu (DB/WAL tren NVMe, class `nvme`) |
| Pool | `pack.data.ec42` (EC 4+2, hdd), `pack.data.rep3` (hdd), `pack.index` (nvme). **Từ 2026-12-16 thiết kế chỉ dùng replica 3: `docs/DESIGN-rep3.md`** |
| Gateway | service `packgw`, 3 instance, image `go-rgw/packgw:dev` |
| HAProxy | service `haproxy`, cong 127.0.0.1:18080, map bucket -> `be_packgw`/`be_rgw` |
| User dev | `cam-owner` (chu bucket `cam-45d`, `cam-7d`), `other-user`, `packgw-reader` (caps users=read;buckets=read) |

Lenh: `make test`, `make itest`, `make cluster-up`, `make cluster-down`, `make cluster-reset` (xoa du lieu cum),
kiem thu vi sai: `docker run --rm --network go-rgw -v $PWD/tools/difftest:/t:ro python:3.13-slim sh -c 'pip install -q botocore; python /t/difftest.py'`.

## Da xong

- `keyparse`: mau `{camera}/{yyyymmddhhmmss}/{rest}` va cac dang ngay khac; key sai mau tra 400.
- `auth`: SigV4 header/presigned, SigV2 header/presigned, `hmac.Equal`, lech dong ho 15 phut, cache key 60 s / phu dinh 10 s
  (gop tra cuu dong thoi), chu bucket qua admin API, phan quyen chu bucket.
- `radosx`: semaphore, op timeout, metrics Prometheus, nhom IOContext rieng cho doc-roi-ghi, omap co dieu kien, lock co gia han.
- `s3api`: PUT (<= 4 MB, Content-MD5, hash payload, gioi han PUT dong thoi -> 503 Retry-After), GET/HEAD (Range,
  dieu kien If-*, response-*), DELETE tu choi, thao tac khac NotImplemented, chuyen tiep nguyen ven sang RGW cho key truoc moc T.
- `cmd/packgw`, image runtime, HAProxy, health check `/_packgw/health` (ping RADOS), metrics `/_packgw/metrics`.

## Da kiem chung tren cum that (Ceph 19.2.7)

- Pool EC 4+2: `RequiresAlignment()=true`, `Alignment()=16384`. OSD chi kiem **offset** append, khong kiem do dai
  (`PrimaryLogPG.cc` ~ dong 6682): mot lan append lech van thanh cong nhung moi lan append sau vao object do deu bi
  tu choi `EOPNOTSUPP`. Vi vay buoc dem toi boi so cua `Alignment()` la bat buoc cho moi lo.
- Phien ban object lay qua `IOContext.GetLastVersion()` (gan voi IOContext): `radosx` dung IOContext rieng cho cap
  doc-roi-ghi. `AssertVersion` + `SetOmap` cho dung mot ben thang khi 16 goroutine cung chen mot khoa.
- Gia han lock can co `LOCK_FLAG_MAY_RENEW`; lock het han thi instance khac tiep quan.
- Kiem thu vi sai G4 (botocore, 35 truong hop, ca 4 dang chu ky): **0 khac biet** voi RGW ve chap nhan/tu choi va ma loi.

## Backend RADOS theo thiet ke C (da xong)

- `blob` (ban ghi 40 byte + key + data, lo can le, dong blob 64 MB, nhieu lan), `index` (entry, ten object, manifest, cams),
  `packstore` (backend RADOS cua s3api), `expiry` (lock, index -> blob -> manifest), `tools/rebuild`.
- Cum thu dung lai: du lieu tren HDD gia lap, DB/WAL va index tren NVMe (`dev/cluster/disks.sh`, chay `sudo dev/cluster/disks.sh up`
  sau moi lan reboot may truoc khi bat cum).
- Ket qua M1-M4 va so sanh voi RGW: `docs/RESULTS.md`. Cong cu: `tools/packbench` (M1), `tools/killtest` (M3),
  `tools/s3bench` + `bench/run-m4.sh`, `bench/run-m4-get-cold.sh`, `bench/run-expiry.sh`, `bench/run-expiry-impact.sh`, `tools/rangeread`.

## Trang thai

Plan da chot 2026-12-13 tren cum thu (moi moc dat). `cam-45d` tren cum dev da chuyen sang pool `pack.data.ec42su64`.

## Do lai tren cum gia lap prod (2026-12-15)

- `docs/REPORT-prodlike.md`, `bench/run-prodlike-all.sh`, `bench/run-prodlike-extra.sh`. `limits.max_object_size` nang len 8 MiB (camera ghi 2-4 MB/object).
- Lenh dung lai cum: `make cluster-reset; sudo dev/cluster/disks.sh down; sudo rm /var/lib/go-rgw-disks/*.img; sudo dev/cluster/disks.sh up; make cluster-up`, roi `docker compose up -d packgw haproxy` va `go run ./tools/devseed` trong container dev.
- Loop tren cung khong chuyen discard: sau khi xoa du lieu benchmark dung `bench/prodlike-reclaim.sh` de tra dia cho may.

## Con lai (ngoai plan)

- `aws-chunked`: da ho tro (3 dang HMAC, kiem chu ky chunk/trailer va checksum). SigV4a tra 501.
- `rados.balance_reads` (mac dinh bat): doc blob tu moi ban sao tren pool replica.
- Che do chong ghi de (G5): chon `check`, do `trust` khong nhanh hon (`bench/results/g5-dedupe.jsonl`).
- M5 ban Go (HAProxy chia theo bucket): `tools/m5check`, dat. Nguoi dung xac nhan 2026-12-13: khong lam filter SAL C++.
- GET p99 thap hon RGW: replica 3 -25% (blob 16 MiB qua `max_blob_mib` + doc can bang), EC 4+2 -10% (pool `pack.data.ec42su64`,
  stripe_unit 64 KiB, ton them ~12% dung luong). Nguoi dung chon 2026-12-13: dung hai cau hinh nay, khong doi BlueStore.
- Do lai tren cum that; dinh tuyen PUT theo camera; rut gon ID instance trong entry index.
