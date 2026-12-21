// rangeread: doc mot khoang thoi gian cua mot source (doc lai object): mot lan doc omap theo
// prefix gio trong object index (source, ngay), roi doc cac ban ghi, gop cac ban ghi nam lien
// nhau trong cung blob thanh mot lan doc.
package main

import (
	"context"
	"flag"
	"fmt"
	"hash/crc32"
	"os"
	"sort"
	"sync"
	"time"

	"packgw/internal/blob"
	"packgw/internal/index"
	"packgw/internal/radosx"
)

func main() {
	bucket := flag.String("bucket", "obj-45d", "")
	pool := flag.String("pool", "pack.data.ec42", "")
	source := flag.String("source", "", "")
	day := flag.String("day", "", "yyyymmdd")
	prefix := flag.String("prefix", "", "prefix khoa omap, vd \"19\" la 19:00-19:59")
	conc := flag.Int("c", 8, "doc dong thoi")
	gap := flag.Uint64("merge-gap", 256<<10, "gop hai ban ghi cach nhau it hon so byte nay")
	flag.Parse()
	ctx := context.Background()
	conn, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING")}, nil)
	must(err)
	defer conn.Close()
	ip, err := conn.OpenPool("pack.index", 1)
	must(err)
	dp, err := conn.OpenPool(*pool, 1)
	must(err)
	t0 := time.Now()
	type ent struct {
		oid string
		e   index.Entry
	}
	var ents []ent
	must(ip.OmapList(ctx, index.ObjectName(*bucket, *day, *source), "", *prefix, 0, func(k string, v []byte) {
		e, err := index.Unmarshal(v)
		must(err)
		ents = append(ents, ent{blob.Name(*bucket, e.Window, e.Instance, e.Seq), e})
	}))
	tIdx := time.Since(t0)
	sort.Slice(ents, func(i, j int) bool {
		if ents[i].oid != ents[j].oid {
			return ents[i].oid < ents[j].oid
		}
		return ents[i].e.Offset < ents[j].e.Offset
	})
	type rng struct {
		oid      string
		off, end uint64
		parts    []index.Entry
	}
	var rs []rng
	for _, x := range ents {
		n := len(rs)
		if n > 0 && rs[n-1].oid == x.oid && x.e.Offset <= rs[n-1].end+*gap {
			rs[n-1].end = max(rs[n-1].end, x.e.Offset+uint64(x.e.Length))
			rs[n-1].parts = append(rs[n-1].parts, x.e)
			continue
		}
		rs = append(rs, rng{x.oid, x.e.Offset, x.e.Offset + uint64(x.e.Length), []index.Entry{x.e}})
	}
	var mu sync.Mutex
	var bytesRead, objs, bad int
	sem := make(chan struct{}, *conc)
	var wg sync.WaitGroup
	for _, r := range rs {
		wg.Add(1)
		sem <- struct{}{}
		go func(r rng) {
			defer wg.Done()
			defer func() { <-sem }()
			buf := make([]byte, r.end-r.off)
			got := 0
			for got < len(buf) {
				m, err := dp.Read(ctx, r.oid, buf[got:], r.off+uint64(got))
				must(err)
				if m == 0 {
					break
				}
				got += m
			}
			b := 0
			for _, e := range r.parts {
				d := buf[e.Offset-r.off : e.Offset-r.off+uint64(e.Length)]
				if crc32.Checksum(d, blob.CRCTable) != e.CRC32C {
					b++
				}
			}
			mu.Lock()
			bytesRead += got
			objs += len(r.parts)
			bad += b
			mu.Unlock()
		}(r)
	}
	wg.Wait()
	el := time.Since(t0)
	fmt.Printf("source=%s ngay=%s prefix=%q: %d entry (doc index %s), %d lan doc blob sau khi gop, %d object, %.1f MB, crc sai %d, tong %s (%.1f MB/s)\n",
		*source, *day, *prefix, len(ents), tIdx.Round(time.Microsecond), len(rs), objs, float64(bytesRead)/1e6, bad, el.Round(time.Millisecond), float64(bytesRead)/1e6/el.Seconds())
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "rangeread:", err)
		os.Exit(1)
	}
}
