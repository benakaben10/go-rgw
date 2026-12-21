// indexsize do truc tiep index va so object RADOS cua mot bucket: duyet moi object idx./sources./manifest.
// trong pool index, cong so entry va byte khoa + gia tri omap; dem blob trong pool du lieu.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"packgw/internal/radosx"
)

func main() {
	bucket := flag.String("bucket", "obj-10m", "bucket")
	indexPool := flag.String("index", "pack.index", "pool index")
	dataPool := flag.String("data", "pack.data.ec42", "pool du lieu")
	flag.Parse()
	conn, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING"), MaxOps: 256}, nil)
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	ip, err := conn.OpenPool(*indexPool, 1)
	if err != nil {
		panic(err)
	}
	dp, err := conn.OpenPool(*dataPool, 1)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	idx, err := ip.ListPrefix("idx." + *bucket + ".")
	if err != nil {
		panic(err)
	}
	other := 0
	for _, pfx := range []string{"sources." + *bucket + ".", "manifest." + *bucket} {
		o, _ := ip.ListPrefix(pfx)
		other += len(o)
	}
	blobs, err := dp.ListPrefix("blob." + *bucket + ".")
	if err != nil {
		panic(err)
	}
	var entries, kb, vb atomic.Int64
	ch := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for oid := range ch {
				if err := ip.OmapList(ctx, oid, "", "", 0, func(k string, v []byte) {
					entries.Add(1)
					kb.Add(int64(len(k)))
					vb.Add(int64(len(v)))
				}); err != nil {
					panic(err)
				}
			}
		}()
	}
	for _, o := range idx {
		ch <- o
	}
	close(ch)
	wg.Wait()
	e := entries.Load()
	fmt.Printf("bucket=%s entry=%d object_index=%d object_khac(sources,manifest)=%d blob=%d\n", *bucket, e, len(idx), other, len(blobs))
	fmt.Printf("omap logic: khoa %d B + gia tri %d B = %.1f MiB; trung binh %.1f B/entry (khoa %.1f, gia tri %.1f); %.1f MiB moi trieu object (mot ban sao)\n",
		kb.Load(), vb.Load(), float64(kb.Load()+vb.Load())/(1<<20), float64(kb.Load()+vb.Load())/float64(e), float64(kb.Load())/float64(e), float64(vb.Load())/float64(e),
		float64(kb.Load()+vb.Load())/(1<<20)/(float64(e)/1e6))
	fmt.Printf("object RADOS: %d (blob %d + index %d + khac %d) cho %d object S3 => %.0f moi 10 trieu\n",
		len(blobs)+len(idx)+other, len(blobs), len(idx), other, e, float64(len(blobs)+len(idx)+other)/float64(e)*1e7)
}
