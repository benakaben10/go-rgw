// s3bench: tai S3 giong nhau cho gateway va RGW goc (M4). Cung client AWS SDK Go v2, path-style,
// HTTP, checksum chi khi bat buoc. Key dang camera/yyyymmddhhmmss/ngau-nhien.ts.
//
//	s3bench -mode put -endpoint http://haproxy:8080 -bucket cam-45d -size 102400 -c 64 -d 60s -keys out.keys
//	s3bench -mode get -endpoint ... -bucket cam-45d -keys out.keys -c 32 -d 30s
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type result struct {
	Label    string  `json:"label"`
	Mode     string  `json:"mode"`
	Bucket   string  `json:"bucket"`
	Size     int     `json:"size"`
	Conc     int     `json:"concurrency"`
	Seconds  float64 `json:"seconds"`
	OK       int64   `json:"ok"`
	Errors   int64   `json:"errors"`
	Err503   int64   `json:"errors_503"`
	MaxSize  int     `json:"max_size,omitempty"`
	Rate     float64 `json:"rate,omitempty"`
	OpsPerS  float64 `json:"ops_per_s"`
	MBPerS   float64 `json:"mb_per_s"`
	P50ms    float64 `json:"p50_ms"`
	P90ms    float64 `json:"p90_ms"`
	P99ms    float64 `json:"p99_ms"`
	P999ms   float64 `json:"p999_ms"`
	MaxMs    float64 `json:"max_ms"`
	FirstErr string  `json:"first_error,omitempty"`
}

func main() {
	mode := flag.String("mode", "put", "put | get")
	endpoint := flag.String("endpoint", "http://haproxy:8080", "")
	bucket := flag.String("bucket", "cam-45d", "")
	ak := flag.String("ak", "DEVCAMOWNER000000001", "")
	sk := flag.String("sk", "devcamownersecret00000000000000000000001", "")
	size := flag.Int("size", 100*1024, "kich thuoc object (put)")
	maxSize := flag.Int("maxsize", 0, "put: kich thuoc ngau nhien deu trong [size, maxsize] (0: co dinh = size)")
	rate := flag.Float64("rate", 0, "gioi han request/s cho ca lan chay (0: khong gioi han, vong kin)")
	conc := flag.Int("c", 64, "so request dong thoi")
	dur := flag.Duration("d", 60*time.Second, "thoi gian chay")
	maxOps := flag.Int64("n", 0, "dung sau n request thanh cong (0: theo thoi gian)")
	cams := flag.Int("cams", 1000, "so camera")
	keysPath := flag.String("keys", "", "file key: put ghi vao, get doc ra")
	label := flag.String("label", "", "nhan ket qua")
	once := flag.Bool("once", false, "get: tron key, moi key doc dung mot lan (doc nguoi, khong trung cache)")
	maxKeys := flag.Int("maxkeys", 0, "get: chi dung toi da bay nhieu key (0: tat ca)")
	out := flag.String("json", "", "them ket qua (JSON lines) vao file nay")
	flag.Parse()

	tr := &http.Transport{MaxIdleConns: 4096, MaxIdleConnsPerHost: 4096, IdleConnTimeout: 90 * time.Second}
	cli := s3.New(s3.Options{
		Region: "default", BaseEndpoint: aws.String(*endpoint), UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider(*ak, *sk, ""),
		HTTPClient:                 &http.Client{Transport: tr, Timeout: 2 * time.Minute},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		RetryMaxAttempts:           1,
	})
	ctx := context.Background()
	if *mode == "lc1" { // dat rule het han 1 ngay cho ca bucket
		_, err := cli.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{Bucket: bucket,
			LifecycleConfiguration: &types.BucketLifecycleConfiguration{Rules: []types.LifecycleRule{{
				ID: aws.String("exp1"), Status: types.ExpirationStatusEnabled, Filter: &types.LifecycleRuleFilter{Prefix: aws.String("")},
				Expiration: &types.LifecycleExpiration{Days: aws.Int32(1)}}}}})
		if err != nil {
			fail(err)
		}
		fmt.Println("da dat lifecycle 1 ngay cho", *bucket)
		return
	}
	var keys []string
	var kmu sync.Mutex
	if *mode == "get" {
		f, err := os.Open(*keysPath)
		if err != nil {
			fail(err)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			keys = append(keys, sc.Text())
		}
		f.Close()
		if len(keys) == 0 {
			fail(fmt.Errorf("khong co key"))
		}
		mrand.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
		if *maxKeys > 0 && len(keys) > *maxKeys {
			keys = keys[:*maxKeys]
		}
	}
	if *maxSize < *size {
		*maxSize = *size
	}
	body := make([]byte, *maxSize)
	rand.Read(body)
	var okN, errN, err503, bytesN, cursor, slot atomic.Int64
	var firstErr atomic.Value
	lats := make([][]time.Duration, *conc)
	deadline := time.Now().Add(*dur)
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := mrand.New(mrand.NewPCG(uint64(w), uint64(time.Now().UnixNano())))
			buf := make([]byte, 0, *size)
			for time.Now().Before(deadline) && (*maxOps == 0 || okN.Load() < *maxOps) {
				var err error
				var n int
				if *rate > 0 { // moi request mot o thoi gian start + i/rate; cham hon lich thi gui ngay
					at := start.Add(time.Duration(float64(slot.Add(1)-1) / *rate * float64(time.Second)))
					if !at.Before(deadline) {
						return
					}
					time.Sleep(time.Until(at))
				}
				t0 := time.Now()
				switch *mode {
				case "put":
					var rb [6]byte
					rand.Read(rb[:])
					k := fmt.Sprintf("cam-%05d/%s/%s.ts", r.IntN(*cams), time.Now().UTC().Format("20060102150405"), hex.EncodeToString(rb[:]))
					b := body[:*size+r.IntN(*maxSize-*size+1)]
					_, err = cli.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: aws.String(k), Body: bytes.NewReader(b), ContentLength: aws.Int64(int64(len(b)))})
					if err == nil {
						n = len(b)
						kmu.Lock()
						keys = append(keys, k)
						kmu.Unlock()
					}
				case "get":
					k := keys[r.IntN(len(keys))]
					if *once {
						i := cursor.Add(1) - 1
						if i >= int64(len(keys)) {
							return
						}
						k = keys[i]
					}
					var o *s3.GetObjectOutput
					o, err = cli.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: aws.String(k)})
					if err == nil {
						buf = buf[:0]
						bb := bytes.NewBuffer(buf)
						var m int64
						m, err = io.Copy(bb, o.Body)
						o.Body.Close()
						n = int(m)
					}
				}
				d := time.Since(t0)
				if err != nil {
					errN.Add(1)
					var re interface{ HTTPStatusCode() int }
					if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusServiceUnavailable {
						err503.Add(1)
					}
					firstErr.CompareAndSwap(nil, err.Error())
					continue
				}
				okN.Add(1)
				bytesN.Add(int64(n))
				lats[w] = append(lats[w], d)
			}
		}(w)
	}
	wg.Wait()
	el := time.Since(start).Seconds()
	var all []time.Duration
	for _, l := range lats {
		all = append(all, l...)
	}
	sort.Slice(all, func(a, b int) bool { return all[a] < all[b] })
	pct := func(p float64) float64 {
		if len(all) == 0 {
			return 0
		}
		i := int(p * float64(len(all)-1))
		return float64(all[i].Microseconds()) / 1000
	}
	res := result{Label: *label, Mode: *mode, Bucket: *bucket, Size: *size, Conc: *conc, Seconds: el, OK: okN.Load(), Errors: errN.Load(), Err503: err503.Load(), Rate: *rate,
		OpsPerS: float64(okN.Load()) / el, MBPerS: float64(bytesN.Load()) / 1e6 / el,
		P50ms: pct(.5), P90ms: pct(.9), P99ms: pct(.99), P999ms: pct(.999), MaxMs: pct(1)}
	if *maxSize > *size {
		res.MaxSize = *maxSize
	}
	if e := firstErr.Load(); e != nil {
		res.FirstErr = e.(string)
	}
	j, _ := json.Marshal(res)
	fmt.Println(string(j))
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			f.Write(append(j, '\n'))
			f.Close()
		}
	}
	if *mode == "put" && *keysPath != "" {
		f, err := os.Create(*keysPath)
		if err != nil {
			fail(err)
		}
		w := bufio.NewWriter(f)
		for _, k := range keys {
			w.WriteString(k + "\n")
		}
		w.Flush()
		f.Close()
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "s3bench:", err)
	os.Exit(1)
}
