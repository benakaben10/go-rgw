// expirybench (M4, het han): ghi K object vao mot "ngay" trong qua khu (dong ho gia), dem object
// RADOS, chay job het han voi dong ho da qua han, do thoi gian va dem lai. Phia RGW do bang
// lifecycle (xem bench/run-expiry.sh).
package main

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"flag"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/expiry"
	"packgw/internal/keyparse"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

func main() {
	pool := flag.String("pool", "pack.data.ec42", "pool du lieu")
	k := flag.Int("n", 100000, "so object")
	size := flag.Int("size", 100*1024, "kich thuoc object")
	sources := flag.Int("sources", 200, "so source")
	conc := flag.Int("c", 256, "PUT dong thoi")
	delConc := flag.Int("del", 32, "lenh xoa dong thoi cua job")
	mixFlag := flag.String("mix", "", "kich thuoc tron: min-max@trongso,... (vd 200000-267000@15,500000-667000@6,3000000-4000000@1); ghi de -size")
	batch := flag.Int("batch", 0, "blob.Params.BatchBytes (0: mac dinh cua code)")
	maxBlob := flag.Uint64("maxblob", 0, "blob.Params.MaxBlob byte (0: mac dinh)")
	lanes := flag.Int("lanes", 4, "blob.Params.Lanes")
	policy := flag.String("policy", "", "blob.Params.LanePolicy (pack|spread)")
	spill := flag.Int("spill", 0, "blob.Params.PackSpillBytes")
	align := flag.Uint64("align", 0, "blob.Params.ReplicaAlign")
	waitFile := flag.String("wait", "", "sau khi ghi xong, cho file nay xuat hien roi moi chay job (do anh huong len client)")
	waves := flag.Int("waves", 1, "chia du lieu thanh N bucket, het han lan luot N dot cach nhau -wavegap (de co nhieu khoang 30 s trong luc xoa)")
	waveGap := flag.Duration("wavegap", 40*time.Second, "khoang nghi giua cac dot het han (-waves > 1)")
	flag.Parse()
	ctx := context.Background()
	conn, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING"), MaxOps: 512}, nil)
	must(err)
	defer conn.Close()
	idx, err := conn.OpenPool("pack.index", 64)
	must(err)
	pat, _ := keyparse.Compile("{source}/{yyyymmddhhmmss}/{rest}")
	if *waves < 1 {
		*waves = 1
	}
	var bks []*config.Bucket
	for i := 0; i < *waves; i++ {
		bks = append(bks, &config.Bucket{Name: fmt.Sprintf("exp%d-%d", time.Now().Unix(), i), RetentionDays: 45, Window: "day", DataPool: *pool, Dedupe: "check", Pattern: pat})
	}
	b := bks[0]
	pools := &packstore.Pools{Conn: conn}
	day := time.Now().UTC().Add(-50 * 24 * time.Hour).Truncate(24 * time.Hour).Add(12 * time.Hour)
	st := &packstore.Store{Index: idx, Data: pools, Instance: "expb", Now: func() time.Time { return day }}
	st.Blobs = &blob.Manager{Instance: "expb", Seqs: st, Params: blob.Params{Lanes: *lanes, BatchBytes: *batch, MaxBlob: *maxBlob, LanePolicy: *policy, PackSpillBytes: *spill, ReplicaAlign: *align}}
	// cac cap kich thuoc: moi cap co md5/crc tinh san; object i chon cap theo trong so, kich thuoc theo i (xac dinh)
	type cls struct{ min, max, w int }
	classes := []cls{{*size, *size, 1}}
	if *mixFlag != "" {
		classes = nil
		for _, part := range strings.Split(*mixFlag, ",") {
			var c cls
			if _, err := fmt.Sscanf(part, "%d-%d@%d", &c.min, &c.max, &c.w); err != nil {
				must(fmt.Errorf("-mix %q: %v", part, err))
			}
			classes = append(classes, c)
		}
	}
	totW, maxBody := 0, 0
	for _, c := range classes {
		totW += c.w
		maxBody = max(maxBody, c.max)
	}
	body := make([]byte, maxBody)
	rand.Read(body)
	type sig struct {
		sum [16]byte
		crc uint32
	}
	sigs := map[int]sig{}
	for _, c := range classes {
		for q := 0; q < 64; q++ { // 64 kich thuoc moi cap
			n := c.min + (c.max-c.min)*q/64
			sigs[n] = sig{md5.Sum(body[:n]), crc32.Checksum(body[:n], blob.CRCTable)}
		}
	}
	pick := func(i int64) int {
		r := int(i % int64(totW))
		for _, c := range classes {
			if r < c.w {
				return c.min + (c.max-c.min)*int((i/int64(totW))%64)/64
			}
			r -= c.w
		}
		return classes[0].min
	}
	var totBytes atomic.Int64
	var next atomic.Int64
	var wg sync.WaitGroup
	t0 := time.Now()
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := next.Add(1) - 1
				if i >= int64(*k) {
					return
				}
				bk := bks[int(i)%*waves]
				_ = bk
				key, _ := pat.Parse(fmt.Sprintf("obj-%04d/%s/%08d.bin", int(i)%*sources, day.Format("20060102150405"), i))
				n := pick(i)
				sg := sigs[n]
				totBytes.Add(int64(n))
				must(st.Put(ctx, bk, key, s3api.PutObject{Body: body[:n], MD5: sg.sum, CRC32C: sg.crc, ModTime: day}))
			}
		}()
	}
	wg.Wait()
	st.Blobs.Close()
	wt := time.Since(t0)
	dp, _, err := pools.Get(ctx, *pool)
	must(err)
	count := func() (int, int) {
		nb, ni := 0, 0
		for _, x := range bks {
			a, err := dp.CountPrefix("blob." + x.Name + ".")
			must(err)
			c, err := idx.CountPrefix("idx." + x.Name + ".")
			must(err)
			nb, ni = nb+a, ni+c
		}
		return nb, ni
	}
	nb, ni := count()
	fmt.Printf("ghi %d object %d byte (tong %d byte) vao %s (%s) trong %s (%.0f obj/s); object RADOS: %d blob + %d object index (+ sources, manifest)\n",
		*k, *size, totBytes.Load(), b.Name, *pool, wt.Round(time.Millisecond), float64(*k)/wt.Seconds(), nb, ni)
	if *waitFile != "" {
		fmt.Println("ghi xong, cho", *waitFile)
		for {
			if _, err := os.Stat(*waitFile); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	job := &expiry.Job{Index: idx, Data: pools, Buckets: config.NewBuckets(nil), Instance: "expb",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DeleteConcurrency: *delConc,
		Now: func() time.Time { return day.Add(48 * 24 * time.Hour) }}
	t1 := time.Now()
	fmt.Printf("JOB_START %.3f\n", float64(t1.UnixNano())/1e9)
	var res expiry.Stats
	var busy time.Duration
	for i, x := range bks {
		if i > 0 {
			time.Sleep(*waveGap)
			fmt.Printf("WAVE %d %.3f\n", i+1, float64(time.Now().UnixNano())/1e9)
		}
		tr := time.Now()
		r, err := job.RunBucket(ctx, x)
		must(err)
		busy += time.Since(tr)
		res.Blobs += r.Blobs
		res.IndexObjects += r.IndexObjects
		res.Days += r.Days
		res.Windows += r.Windows
	}
	et := busy // thoi gian job thuc su chay (khong tinh khoang nghi giua cac dot)
	fmt.Printf("JOB_END %.3f\n", float64(time.Now().UnixNano())/1e9)
	nb2, ni2 := count()
	fmt.Printf("job het han: %s, xoa %d blob + %d object index (%d ngay, %d cua so); con lai %d blob, %d object index\n",
		et.Round(time.Millisecond), res.Blobs, res.IndexObjects, res.Days, res.Windows, nb2, ni2)
	fmt.Printf("RESULT gw pool=%s n=%d write_s=%.1f expiry_s=%.3f rados_objects=%d\n", *pool, *k, wt.Seconds(), et.Seconds(), nb+ni)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "expirybench:", err)
		os.Exit(1)
	}
}
