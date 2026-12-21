# Trang thai trien khai gateway Go (packgw)

Cap nhat: 2026-12-20 (vong 11). Thiet ke: `docs/DESIGN-go-gateway.md`, dinh dang luu tru: `docs/DESIGN-poc-blob-ceph.md`. Ma nguon Ceph tham chieu: `third_party/ceph-v19.2.7` (tag v19.2.7, khong commit).

## Moi truong dev (toan bo trong container)

| Thanh phan | Image / lenh |
| --- | --- |
| Build, test | `go-rgw/dev` (Go 1.27.5, librados2 + librados-devel 19.2.7 tren `quay.io/ceph/ceph:v19.2.7`) |
| Cum Ceph thu | service `ceph` trong `compose.yaml`: 1 mon, 1 mgr, 6 OSD tren HDD gia lap, 3 OSD nhanh cho index, 1 RGW cong 8000 (them 3 RGW TLS cong 443 o container `rgw1..3` va HAProxy `:443` TLS 1.3, CA noi bo `dev/tls/gen.sh`, cong 443 khong publish ra host: `docs/TEST-PLAN.md`, `docs/REPORT-prodlike.md` muc 12). Mac dinh `CLUSTER_PROFILE=prodlike` (tu 2026-12-15: DB/WAL tren HDD, tre 9 ms, 6 host ao, class `ssd`, cau hinh RGW/OSD cua prod, `docs/REPORT-prodlike.md`); `CLUSTER_PROFILE=legacy` cho cum cu (DB/WAL tren NVMe, class `nvme`) |
| Pool | `pack.data.ec42` (EC 4+2, hdd), `pack.data.rep3` (hdd), `pack.index` (nvme). **Từ 2026-12-16 thiết kế chỉ dùng replica 3: `docs/DESIGN-rep3.md`** |
| Gateway | service `packgw`, 3 instance, image `go-rgw/packgw:dev` |
| HAProxy | service `haproxy`, cong 127.0.0.1:18080, map bucket -> `be_packgw`/`be_rgw` |
| User dev | `obj-owner` (chu bucket `obj-45d`, `obj-7d`), `other-user`, `packgw-reader` (caps users=read;buckets=read) |

Lenh: `make test`, `make itest`, `make cluster-up`, `make cluster-down`, `make cluster-reset` (xoa du lieu cum),
kiem thu vi sai: `docker run --rm --network go-rgw -v $PWD/tools/difftest:/t:ro python:3.13-slim sh -c 'pip install -q botocore; python /t/difftest.py'`.

## Da xong

- `keyparse`: mau `{source}/{yyyymmddhhmmss}/{rest}` va cac dang ngay khac; key sai mau tra 400.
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

- `blob` (ban ghi 40 byte + key + data, lo can le, dong blob 64 MB, nhieu lan), `index` (entry, ten object, manifest, sources),
  `packstore` (backend RADOS cua s3api), `expiry` (lock, index -> blob -> manifest), `tools/rebuild`.
- Cum thu dung lai: du lieu tren HDD gia lap, DB/WAL va index tren NVMe (`dev/cluster/disks.sh`, chay `sudo dev/cluster/disks.sh up`
  sau moi lan reboot may truoc khi bat cum).
- Ket qua M1-M4 va so sanh voi RGW: `docs/RESULTS.md`. Cong cu: `tools/packbench` (M1), `tools/killtest` (M3),
  `tools/s3bench` + `bench/run-m4.sh`, `bench/run-m4-get-cold.sh`, `bench/run-expiry.sh`, `bench/run-expiry-impact.sh`, `tools/rangeread`.

## Trang thai

Plan da chot 2026-12-13 tren cum thu (moi moc dat). `obj-45d` tren cum dev da chuyen sang pool `pack.data.ec42su64`.

## Do lai tren cum gia lap prod (2026-12-15)

- `docs/REPORT-prodlike.md`, `bench/run-prodlike-all.sh`, `bench/run-prodlike-extra.sh`. `limits.max_object_size` nang len 8 MiB (nguá»n ghi ghi 2-4 MB/object).
- Lenh dung lai cum (day du, da chay lai 2026-12-18): `make cluster-reset; sudo dev/cluster/disks.sh down; sudo rm /var/lib/go-rgw-disks/*.img; sudo dev/cluster/disks.sh up; docker compose up -d --wait ceph dev` (= `make cluster-up`), roi `sudo docker build -f build/Dockerfile -t go-rgw/packgw:dev .` (build tu HEAD; doi config co khoa moi thi build lai va `docker compose up -d packgw` de tao lai container, `restart` khong doi image), `sudo docker compose up -d rgw1 rgw2 rgw3 packgw haproxy` (chung chi TLS co san o `dev/tls/out/`, khong vao git; sinh lai bang `dev/tls/gen.sh`), `sudo docker compose exec -T dev go run ./tools/devseed` (bucket + user + bucket RGW), `sudo docker compose restart packgw`, kiem tra `bench/run-tls-plan.sh check`. Pool `pack.wal` do `dev/cluster/start.sh` tao. Doi `deploy/dev/buckets.map` thi phai restart HAProxy. `tools/s3bench`, `tools/expirybench`, `tools/waltest` build trong container dev (`go build -o /tmp/<ten> ./tools/<ten>`; `bench/run-tls-plan.sh` tu build s3bench; expirybench/waltest build tay hoac `bench/r5-faults.sh`).
- Vong 5 (`docs/REPORT-prodlike.md` muc 17): `bench/run-r5.sh {base,diag,kv,p2,p2b,p4,p1,g1all,lc}`, `bench/r5-diag.sh`, `bench/r5-faults.sh`; khung do tu xoa du lieu + thu hoi dia khi host < 90 GB va cat log docker `go-rgw-*` > 200 MB.
- Vong 6 (`docs/REPORT-prodlike.md` muc 18, tom tat `docs/FINAL-SUMMARY.md`): `bench/run-r6.sh {p1,p3,g2,l2w}` (P1/P3 bon tai, G2 voi `tools/s3bench -getfrac 0.1 -getkeys`, L2 3 dot het han `tools/expirybench -waves 3`), `bench/r6-try.sh` (thu khoa cau hinh mot o P1), `bench/r6-summary.py`, `bench/r6-lcsummary.py`; `GWSAMPLE=1` lay mau metric gateway moi 200 ms. Pacing o nguong mem da thu va bo (`docs/DESIGN-rep3.md` muc 11). Khong sua script bench khi no dang chay (bash doc tung doan).
- Vong 7 (`docs/REPORT-prodlike.md` muc 19): `wal.flush_bytes` 8 -> 2 MiB (GET p99 G2 W2 ngang RGW), `bench/run-r7.sh`, `bench/r7-*.sh`.
- Vong 8 (`docs/REPORT-prodlike.md` muc 20, bang nghiem thu cuoi mot cau hinh): kiem hoi quy khong doi ma/cau hinh. `bench/run-r8.sh {p4,p3,p2,p1,g1s,lcs,l2w}` (S3 only qua `P4_CFGS`, `g1s`, `lcs`), `bench/r8-all.sh` (chuoi chinh), `bench/r8-regress.sh` (P2 xac nhan + `flush_bytes` 4/8 MiB, git checkout YAML o cuoi), `bench/r8-summary.py`, `bench/r8-lcsummary.py`. Ket qua: p99 PUT P3/P4/L2 khong xau di; gia 2 MiB la HDD (ghi +26-59%, ban 48-71%); P2 S/RGW thap hon r5 11-20% (4/8 MiB khong khac). Con khong dat: P1 p99 W2 (+63%), thu hoi pool L1 WMIX (2,9 lan). Luu y: khong `pkill -f` theo ten script khi dang chay (de lai tien trinh lay mau mo coi); `ENSURE_GB=60` cho o GET can du lieu nap san.
- Vong 9 (`docs/REPORT-prodlike.md` muc 21): khoa moi `wal.release_smooth` (loc thong thap viec nha ngan sach cua gate khi co PUT cho, `internal/blob/wal.go`), cau hinh khuyen nghi `release_smooth: 4s` + `max_pending_bytes` 512 MiB. P1 W2 p99 ~900 -> ~296 ms (RGW 517; -43%, chua dat -50%), O chan P2/P4/G2/SIGKILL/SIGSTOP khong xau di. Phan B: `ceph df` cham 5,4 s (san thuoc do), thu hoi that (bluestore.allocated) gateway 1,7-2,3 s, nhanh hon RGW 9,6-21 lan. `bench/run-r9.sh {p1,p2,p4,g2,l1b,kv,diag}` (bien the S3 = cau hinh vong 8, SC = ung vien, `CAND_KV`), `bench/r9-try.sh`, `bench/r9-all.sh`, `bench/r9-floor.sh`, `bench/r9-alloc.py`, `bench/r9-allocsum.py`, `bench/r9-rel.py`. Luu y: sua script khi bash dang chay no co the lam hong tien trinh; G2 5 phut doi hoi >= 100 GB trong luc bat dau (3 phut o vong 9).
- Vong 10 (`docs/REPORT-prodlike.md` muc 22): `tools/s3bench -warmup` (bo khoang dau khoi thong ke, co test), `bench/run-r10.sh {p1,p3,p4,g1all,l1b,...}` (SC = cau hinh khuyen nghi da commit; do dai o P1 theo dia), `bench/r10-part3.sh`, `bench/r10-faults.sh`, `bench/r10-summary.py` (P1 trung vi va p99 moi 10 s), `bench/r10-table.py`. Ket qua: P1 trang thai ben dat C1 ca bon tai voi cau hinh vong 9 (p99 -56% / -67% / -84% / -53% so RGW, object/s gap 1,6-1,9), nen khong doi ma/cau hinh; P3, P4 W5/W30, G1, L1 that (x1), thu loi day du da do (muc 22.8 la bang nghiem thu cuoi). Dia host chi con 65-89 GB (giam dan trong phien), thap nhat 54 GB (vi pham quy tac 65 GB, muc 22.9), o ngan hon plan. Luu y: `step_lc` va `r10-faults.sh` khong tru luong ghi sap toi khi kiem tra dia; dung `bench/prodlike-reclaim.sh` khong tra them dia neu anh OSD da rong.
- Vong 11 (`docs/REPORT-prodlike.md` muc 23): chi do, khong doi ma/cau hinh. `bench/run-r11.sh {ceil,p2,p1,p4,g2,l2}` (kiem dia rieng: truoc moi o con >= 42 GB sau khi tru uoc luong ghi, san 40 GB, watchdog 2 s dung dung tien trinh cua minh, thu hoi dia sau moi o), `bench/r11-all.sh`, `bench/r11-faults.sh`, `bench/r11-ceil.py`, `bench/r11-summary.py`. Ket qua: tran cum (`rados bench`, replica 3 HDD) 16 MiB ~122 MiB/s, 4 MiB ~67; P2 ben gateway dat 71-90% tran (RGW 40-49%); P1 W2 64 s p99 322 va 208 ms (khong on dinh quanh 215); P4/G2/L2 do lai, thu loi tai 51-53 s: 0 mat, 0 sai, 0 mo coi. Dia host thap nhat 41 GB. Luu y: ENSURE_GB=0 de khung khong tu xoa du lieu giua cac o; `RECLAIM_BELOW=999` de purge luon thu hoi.
- Loop tren cung khong chuyen discard: sau khi xoa du lieu benchmark dung `bench/prodlike-reclaim.sh` de tra dia cho may.

## Con lai (ngoai plan)

- `aws-chunked`: da ho tro (3 dang HMAC, kiem chu ky chunk/trailer va checksum). SigV4a tra 501.
- `rados.balance_reads` (mac dinh bat): doc blob tu moi ban sao tren pool replica.
- Che do chong ghi de (G5): chon `check`, do `trust` khong nhanh hon (`bench/results/g5-dedupe.jsonl`).
- M5 ban Go (HAProxy chia theo bucket): `tools/m5check`, dat. Nguoi dung xac nhan 2026-12-13: khong lam filter SAL C++.
- GET p99 thap hon RGW: replica 3 -25% (blob 16 MiB qua `max_blob_mib` + doc can bang), EC 4+2 -10% (pool `pack.data.ec42su64`,
  stripe_unit 64 KiB, ton them ~12% dung luong). Nguoi dung chon 2026-12-13: dung hai cau hinh nay, khong doi BlueStore.
- Do lai tren cum that; dinh tuyen PUT theo nguá»n ghi; rut gon ID instance trong entry index.
