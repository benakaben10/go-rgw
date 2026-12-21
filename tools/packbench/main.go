// packbench: kiem chung M1 o muc thu vien (khong qua HTTP). Ghi N object nho vao blob qua
// packstore, roi quet lai moi blob kiem crc32c tung ban ghi, roi doc ngau nhien mot mau theo key.
package main

import (
	"context"
	"crypto/md5"
	"flag"
	"fmt"
	"hash/crc32"
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

func main() {
	cfgPath := flag.String("config", "deploy/dev/packgw.yaml", "cau hinh")
	bucketName := flag.String("bucket", "obj-45d", "bucket trong cau hinh")
	n := flag.Int("n", 1_000_000, "so object")
	sources := flag.Int("sources", 1000, "so source")
	minSz := flag.Int("min", 1024, "kich thuoc nho nhat")
	maxSz := flag.Int("max", 8192, "kich thuoc lon nhat")
	conc := flag.Int("c", 128, "so PUT dong thoi")
	lanes := flag.Int("lanes", 0, "so lan blob (0: theo cau hinh)")
	dedupe := flag.String("dedupe", "", "ghi de che do dedupe cua bucket (check|trust)")
	sample := flag.Int("sample", 20000, "so GET ngau nhien kiem tra")
	flag.Parse()
	lanesFlag, dedupeFlag = *lanes, *dedupe
	if err := run(*cfgPath, *bucketName, *n, *sources, *minSz, *maxSz, *conc, *sample); err != nil {
		fmt.Fprintln(os.Stderr, "packbench:", err)
		os.Exit(1)
	}
}

var (
	lanesFlag  int
	dedupeFlag string
)

func payload(key string, size int) []byte {
	b := make([]byte, size)
	r := rand.New(rand.NewPCG(uint64(crc32.ChecksumIEEE([]byte(key))), uint64(size)))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

func run(cfgPath, bucketName string, n, sources, minSz, maxSz, conc, sample int) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	var b *config.Bucket
	for i := range cfg.Buckets {
		if cfg.Buckets[i].Name == bucketName {
			b = &cfg.Buckets[i]
		}
	}
	if b == nil {
		return fmt.Errorf("khong co bucket %s", bucketName)
	}
	conn, err := radosx.Connect(radosx.Config{ConfFile: cfg.Rados.ConfFile, User: cfg.Rados.User, Keyring: cfg.Rados.Keyring, MaxOps: 512}, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	idx, err := conn.OpenPool(cfg.Rados.IndexPool, 64)
	if err != nil {
		return err
	}
	inst := fmt.Sprintf("bench-%d", time.Now().Unix())
	if dedupeFlag != "" {
		b.Dedupe = dedupeFlag
	}
	if lanesFlag > 0 {
		cfg.Blob.Lanes = lanesFlag
	}
	st := &packstore.Store{Index: idx, Data: &packstore.Pools{Conn: conn}, Instance: inst}
	st.Blobs = &blob.Manager{Instance: inst, Seqs: st, Params: blob.Params{BatchWait: cfg.Blob.BatchWait, BatchBytes: cfg.Blob.BatchBytes, MaxBlob: cfg.Blob.MaxBlob, Lanes: cfg.Blob.Lanes}}
	ctx := context.Background()
	ts := time.Now().UTC().Format("20060102150405")
	key := func(i int) string { return fmt.Sprintf("obj-%05d/%s/%08d.bin", i%sources, ts, i) }
	size := func(i int) int { return minSz + int(crc32.ChecksumIEEE([]byte(key(i))))%(maxSz-minSz+1) }

	// 1. Ghi.
	fmt.Printf("ghi %d object (%d-%d byte, %d source, %d dong thoi) vao %s (%s), instance %s\n", n, minSz, maxSz, sources, conc, b.Name, b.DataPool, inst)
	var next, done, bytesW atomic.Int64
	lat := make([]time.Duration, n)
	start := time.Now()
	var wg sync.WaitGroup
	var firstErr atomic.Value
	for w := 0; w < conc; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				k, _ := b.Pattern.Parse(key(i))
				data := payload(k.Raw, size(i))
				t0 := time.Now()
				err := st.Put(ctx, b, k, s3api.PutObject{Body: data, MD5: md5.Sum(data), CRC32C: crc32.Checksum(data, blob.CRCTable), ModTime: time.Now()})
				lat[i] = time.Since(t0)
				if err != nil {
					firstErr.CompareAndSwap(nil, err)
					return
				}
				bytesW.Add(int64(len(data)))
				if d := done.Add(1); d%100000 == 0 {
					fmt.Printf("  %d object, %.0f obj/s\n", d, float64(d)/time.Since(start).Seconds())
				}
			}
		}()
	}
	wg.Wait()
	st.Blobs.Close()
	if e := firstErr.Load(); e != nil {
		return fmt.Errorf("PUT loi: %v", e)
	}
	el := time.Since(start)
	sort.Slice(lat, func(a, c int) bool { return lat[a] < lat[c] })
	fmt.Printf("ghi xong: %d object, %.1f MB data trong %s: %.0f obj/s, %.1f MB/s; tre PUT p50 %s p99 %s max %s\n",
		n, float64(bytesW.Load())/1e6, el.Round(time.Millisecond), float64(n)/el.Seconds(), float64(bytesW.Load())/1e6/el.Seconds(),
		lat[n/2].Round(time.Microsecond), lat[n*99/100].Round(time.Microsecond), lat[n-1].Round(time.Microsecond))

	// 2. Quet moi blob cua instance nay, kiem crc tung ban ghi.
	pool, align, err := st.Data.Get(ctx, b.DataPool)
	if err != nil {
		return err
	}
	type win struct {
		w, ins string
		seq    uint32
	}
	var wins []win
	if err := idx.OmapList(ctx, index.ManifestName(b.Name), "", index.WindowPrefix, 100000, func(k string, v []byte) {
		w, ins, ok := index.ParseWindowKey(k)
		sv, err := index.UnmarshalSeq(v)
		if ok && strings.HasPrefix(ins, inst+"-l") && err == nil {
			wins = append(wins, win{w, ins, sv.Seq})
		}
	}); err != nil {
		return err
	}
	var nBlobs, recs, bad, skipped int
	var blobBytes, maxBlob uint64
	t1 := time.Now()
	for _, w := range wins {
		for seq := uint32(0); seq <= w.seq; seq++ {
			oid := blob.Name(b.Name, w.w, w.ins, seq)
			sz, _, err := pool.Stat(ctx, oid)
			if err != nil {
				continue
			}
			nBlobs++
			blobBytes += sz
			maxBlob = max(maxBlob, sz)
			if align > 0 && sz%align != 0 {
				return fmt.Errorf("blob %s dai %d khong can le %d", oid, sz, align)
			}
			sk, err := blob.Scan(func(off uint64, buf []byte) (int, error) { return pool.Read(ctx, oid, buf, off) }, sz, align, true, func(r blob.ScannedRecord) error {
				recs++
				if !r.DataOK {
					bad++
				}
				return nil
			})
			skipped += sk
			if err != nil {
				return err
			}
		}
	}
	fmt.Printf("quet: %d blob (lon nhat %.1f MiB, can le %d), %d ban ghi, crc sai %d, vung khong doc duoc %d, %.1f MB/s; byte blob / byte data = %.4f\n",
		nBlobs, float64(maxBlob)/(1<<20), align, recs, bad, skipped, float64(blobBytes)/1e6/time.Since(t1).Seconds(), float64(blobBytes)/float64(bytesW.Load()))
	if recs != n || bad != 0 {
		return fmt.Errorf("KHONG DAT: %d ban ghi (muon %d), crc sai %d", recs, n, bad)
	}

	// 3. GET ngau nhien theo key, so noi dung.
	sample = min(sample, n)
	var okN, failN atomic.Int64
	glat := make([]time.Duration, sample)
	t2 := time.Now()
	var gi atomic.Int64
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				j := int(gi.Add(1) - 1)
				if j >= sample {
					return
				}
				i := rand.IntN(n)
				k, _ := b.Pattern.Parse(key(i))
				t0 := time.Now()
				info, err := st.Stat(ctx, b, k)
				var got []byte
				if err == nil {
					got, err = st.ReadRange(ctx, b, info, 0, info.Size)
				}
				glat[j] = time.Since(t0)
				if err != nil || string(got) != string(payload(k.Raw, size(i))) {
					failN.Add(1)
					continue
				}
				okN.Add(1)
			}
		}()
	}
	wg.Wait()
	sort.Slice(glat, func(a, c int) bool { return glat[a] < glat[c] })
	fmt.Printf("GET mau: %d dung, %d sai, %.0f obj/s (32 dong thoi), tre p50 %s p99 %s\n", okN.Load(), failN.Load(),
		float64(sample)/time.Since(t2).Seconds(), glat[sample/2].Round(time.Microsecond), glat[sample*99/100].Round(time.Microsecond))
	if failN.Load() > 0 {
		return fmt.Errorf("KHONG DAT: %d GET sai", failN.Load())
	}
	fmt.Println("M1 DAT")
	return nil
}
