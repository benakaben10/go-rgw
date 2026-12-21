// waltest: thu do ben cua che do ack: ssd tren stack that (docs/REPORT-prodlike.md muc 16).
//
//	put    -ok file   PUT nhip co dinh; moi PUT nhan 200 ghi "key md5 size" vao file (PUT loi/het gio KHONG ghi).
//	                  -getnow: ngay sau moi PUT 200 doc lai va so md5 (doc tu WAL truoc khi flush).
//	verify -ok file   GET lai moi key trong file, so md5; in so mat (404) / sai noi dung / loi khac.
//
// Noi dung object sinh tu key (xac dinh) nen co the tao lai; md5 van duoc ghi de doi chieu doc lap.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

func body(key string, size int) []byte {
	h := fnv.New64a()
	h.Write([]byte(key))
	r := mrand.New(mrand.NewPCG(h.Sum64(), 7))
	b := make([]byte, size)
	for i := 0; i+8 <= size; i += 8 {
		v := r.Uint64()
		for j := 0; j < 8; j++ {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	return b
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "dung: waltest put|verify ...")
		os.Exit(2)
	}
	mode := os.Args[1]
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	endpoint := fs.String("endpoint", "http://haproxy:8080", "")
	bucket := fs.String("bucket", "obj-w2-ssd", "")
	okf := fs.String("ok", "/tmp/waltest.ok", "file key da nhan 200")
	rate := fs.Float64("rate", 50, "put: object/s")
	conc := fs.Int("c", 32, "")
	dur := fs.Duration("d", 30*time.Second, "put: thoi gian")
	n := fs.Int("n", 0, "put: dung sau n PUT 200 (0: theo thoi gian)")
	minS := fs.Int("size", 200000, "")
	maxS := fs.Int("maxsize", 267000, "")
	getnow := fs.Bool("getnow", false, "")
	pfx := fs.String("prefix", "", "tien to source de cac lan chay khong trung key")
	fs.Parse(os.Args[2:])
	c := s3.New(s3.Options{Region: "default", BaseEndpoint: aws.String(*endpoint), UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider("DEVCAMOWNER000000001", "devcamownersecret00000000000000000000001", ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, RetryMaxAttempts: 1,
		HTTPClient: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 256}}})
	ctx := context.Background()
	get := func(key string) ([]byte, error) {
		o, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: aws.String(key)})
		if err != nil {
			return nil, err
		}
		defer o.Body.Close()
		return io.ReadAll(o.Body)
	}
	switch mode {
	case "put":
		f, err := os.OpenFile(*okf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			panic(err)
		}
		var mu sync.Mutex
		var putLat, getLat []float64
		var ok, fail, bad, s503 atomic.Int64
		jobs := make(chan struct{}, 4096)
		var wg sync.WaitGroup
		for w := 0; w < *conc; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range jobs {
					sz := *minS
					if *maxS > *minS {
						sz += mrand.IntN(*maxS - *minS + 1)
					}
					key := fmt.Sprintf("obj-%s%05d/%s/%016x.bin", *pfx, mrand.IntN(1000), time.Now().UTC().Format("20060102150405"), mrand.Uint64())
					b := body(key, sz)
					sum := md5.Sum(b)
					tp := time.Now()
					_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: aws.String(key), Body: bytes.NewReader(b), ContentLength: aws.Int64(int64(sz))})
					if err != nil {
						fail.Add(1)
						var ae smithy.APIError
						if errors.As(err, &ae) && ae.ErrorCode() == "SlowDown" {
							s503.Add(1)
						}
						continue
					}
					ok.Add(1)
					pl := time.Since(tp).Seconds() * 1000
					mu.Lock()
					putLat = append(putLat, pl)
					fmt.Fprintf(f, "%s %s %d\n", key, hex.EncodeToString(sum[:]), sz)
					mu.Unlock()
					if *getnow {
						tg := time.Now()
						g, err := get(key)
						gl := time.Since(tg).Seconds() * 1000
						mu.Lock()
						getLat = append(getLat, gl)
						mu.Unlock()
						if err != nil || !bytes.Equal(g, b) {
							bad.Add(1)
							fmt.Fprintf(os.Stderr, "GET ngay SAI %s: %v\n", key, err)
						}
					}
				}
			}()
		}
		t0 := time.Now()
		tk := time.NewTicker(time.Duration(float64(time.Second) / *rate))
		for sent := 0; ; sent++ {
			<-tk.C
			if (*n > 0 && int(ok.Load()) >= *n) || (*n == 0 && time.Since(t0) >= *dur) {
				break
			}
			select {
			case jobs <- struct{}{}:
			default:
			}
		}
		close(jobs)
		wg.Wait()
		f.Close()
		pct := func(v []float64, q float64) float64 {
			if len(v) == 0 {
				return 0
			}
			sort.Float64s(v)
			return v[int(q*float64(len(v)-1))]
		}
		fmt.Printf("do tre ms: PUT p50=%.0f p99=%.0f; GET ngay p50=%.0f p99=%.0f (n=%d)\n", pct(putLat, .5), pct(putLat, .99), pct(getLat, .5), pct(getLat, .99), len(getLat))
		fmt.Printf("put: ok=%d fail=%d slowdown=%d getnow_bad=%d trong %.1fs\n", ok.Load(), fail.Load(), s503.Load(), bad.Load(), time.Since(t0).Seconds())
	case "verify":
		f, err := os.Open(*okf)
		if err != nil {
			panic(err)
		}
		type ent struct{ key, sum string }
		var ents []ent
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			p := strings.Fields(sc.Text())
			if len(p) >= 2 {
				ents = append(ents, ent{p[0], p[1]})
			}
		}
		var miss, wrong, other, good atomic.Int64
		ch := make(chan ent)
		var wg sync.WaitGroup
		for w := 0; w < *conc; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for e := range ch {
					g, err := get(e.key)
					var ae smithy.APIError
					switch {
					case err != nil && errors.As(err, &ae) && (ae.ErrorCode() == "NoSuchKey" || ae.ErrorCode() == "NotFound"):
						miss.Add(1)
						fmt.Println("MAT", e.key)
					case err != nil:
						other.Add(1)
						fmt.Println("LOI", e.key, err)
					default:
						s := md5.Sum(g)
						if hex.EncodeToString(s[:]) != e.sum {
							wrong.Add(1)
							fmt.Println("SAI", e.key)
						} else {
							good.Add(1)
						}
					}
				}
			}()
		}
		for _, e := range ents {
			ch <- e
		}
		close(ch)
		wg.Wait()
		fmt.Printf("verify: tong=%d dung=%d mat=%d sai=%d loi_khac=%d\n", len(ents), good.Load(), miss.Load(), wrong.Load(), other.Load())
		if miss.Load()+wrong.Load()+other.Load() > 0 {
			os.Exit(1)
		}
	}
}
