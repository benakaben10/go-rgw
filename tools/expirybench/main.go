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
	cams := flag.Int("cams", 200, "so camera")
	conc := flag.Int("c", 256, "PUT dong thoi")
	delConc := flag.Int("del", 32, "lenh xoa dong thoi cua job")
	waitFile := flag.String("wait", "", "sau khi ghi xong, cho file nay xuat hien roi moi chay job (do anh huong len client)")
	flag.Parse()
	ctx := context.Background()
	conn, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING"), MaxOps: 512}, nil)
	must(err)
	defer conn.Close()
	idx, err := conn.OpenPool("pack.index", 64)
	must(err)
	pat, _ := keyparse.Compile("{camera}/{yyyymmddhhmmss}/{rest}")
	b := &config.Bucket{Name: fmt.Sprintf("exp%d", time.Now().Unix()), RetentionDays: 45, Window: "day", DataPool: *pool, Dedupe: "check", Pattern: pat}
	pools := &packstore.Pools{Conn: conn}
	day := time.Now().UTC().Add(-50 * 24 * time.Hour).Truncate(24 * time.Hour).Add(12 * time.Hour)
	st := &packstore.Store{Index: idx, Data: pools, Instance: "expb", Now: func() time.Time { return day }}
	st.Blobs = &blob.Manager{Instance: "expb", Seqs: st, Params: blob.Params{Lanes: 4}}
	body := make([]byte, *size)
	rand.Read(body)
	sum, crc := md5.Sum(body), crc32.Checksum(body, blob.CRCTable)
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
				key, _ := pat.Parse(fmt.Sprintf("cam-%04d/%s/%08d.ts", int(i)%*cams, day.Format("20060102150405"), i))
				must(st.Put(ctx, b, key, s3api.PutObject{Body: body, MD5: sum, CRC32C: crc, ModTime: day}))
			}
		}()
	}
	wg.Wait()
	st.Blobs.Close()
	wt := time.Since(t0)
	dp, _, err := pools.Get(ctx, *pool)
	must(err)
	count := func() (int, int) {
		nb, err := dp.CountPrefix("blob." + b.Name + ".")
		must(err)
		ni, err := idx.CountPrefix("idx." + b.Name + ".")
		must(err)
		return nb, ni
	}
	nb, ni := count()
	fmt.Printf("ghi %d object %d byte vao %s (%s) trong %s (%.0f obj/s); object RADOS: %d blob + %d object index (+ cams, manifest)\n",
		*k, *size, b.Name, *pool, wt.Round(time.Millisecond), float64(*k)/wt.Seconds(), nb, ni)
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
	res, err := job.RunBucket(ctx, b)
	must(err)
	et := time.Since(t1)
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
