// s3bench: tai S3 giong nhau cho gateway va RGW goc (M4). Cung client AWS SDK Go v2, path-style,
// checksum chi khi bat buoc. Key dang source/yyyymmddhhmmss/ngau-nhien.bin.
//
//	s3bench -mode put -endpoint http://haproxy:8080 -bucket obj-45d -size 102400 -c 64 -d 60s -keys out.keys
//	s3bench -mode get -endpoint ... -bucket obj-45d -keys out.keys -c 32 -d 30s
//
// HTTPS: -endpoint https://haproxy:443 -cacert /src/dev/tls/out/ca.crt (TLS >= 1.3; neu khong co -cacert thi dung CA he thong).
// Nhieu endpoint: -endpoint https://rgw1:443,https://rgw2:443,https://rgw3:443. Moi worker gan mot endpoint (xoay vong
// theo chi so worker) nen -c ket noi chia deu cho cac endpoint; moi worker giu mot ket noi keep-alive.
// Ket qua ghi so request thanh cong cua tung endpoint ("endpoint_ops").
// Tai tron: -mix "bucket=min-max@trongso,..." (moi request chon mot co theo trong so; bo qua -bucket/-size/-maxsize);
// ket qua co "classes" (so do rieng tung co) va so do gop. -interval 1m: them mot dong cho moi khoang
// (nhan <label>-m<i>, truong "minute"); dong tong ghi cuoi cung.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type result struct {
	Label       string        `json:"label"`
	Mode        string        `json:"mode"`
	Bucket      string        `json:"bucket"`
	Size        int           `json:"size"`
	Conc        int           `json:"concurrency"`
	Seconds     float64       `json:"seconds"`
	OK          int64         `json:"ok"`
	Errors      int64         `json:"errors"`
	Err503      int64         `json:"errors_503"`
	MaxSize     int           `json:"max_size,omitempty"`
	Rate        float64       `json:"rate,omitempty"`
	OpsPerS     float64       `json:"ops_per_s"`
	MBPerS      float64       `json:"mb_per_s"`
	P50ms       float64       `json:"p50_ms"`
	P90ms       float64       `json:"p90_ms"`
	P95ms       float64       `json:"p95_ms"`
	P99ms       float64       `json:"p99_ms"`
	P999ms      float64       `json:"p999_ms"`
	MaxMs       float64       `json:"max_ms"`
	FirstErr    string        `json:"first_error,omitempty"`
	Minute      int           `json:"minute,omitempty"`
	Classes     []classResult `json:"classes,omitempty"`
	EndpointOps []int64       `json:"endpoint_ops,omitempty"`
	Get         *getResult    `json:"get,omitempty"` // G2: so do rieng cua cac GET (cac truong chinh chi tinh PUT)
}

type getResult struct {
	OK      int64   `json:"ok"`
	Errors  int64   `json:"errors"`
	Err503  int64   `json:"errors_503"`
	OpsPerS float64 `json:"ops_per_s"`
	MBPerS  float64 `json:"mb_per_s"`
	P50ms   float64 `json:"p50_ms"`
	P95ms   float64 `json:"p95_ms"`
	P99ms   float64 `json:"p99_ms"`
	MaxMs   float64 `json:"max_ms"`
}

type classResult struct {
	Bucket  string  `json:"bucket"`
	Min     int     `json:"min_size"`
	Max     int     `json:"max_size"`
	Weight  int     `json:"weight"`
	OK      int64   `json:"ok"`
	Errors  int64   `json:"errors"`
	Err503  int64   `json:"errors_503"`
	OpsPerS float64 `json:"ops_per_s"`
	MBPerS  float64 `json:"mb_per_s"`
	P50ms   float64 `json:"p50_ms"`
	P95ms   float64 `json:"p95_ms"`
	P99ms   float64 `json:"p99_ms"`
	MaxMs   float64 `json:"max_ms"`
}

type class struct {
	bucket   string
	min, max int
	weight   int
}

// rec: mot request da xong (thanh cong hoac loi).
type rec struct {
	off   time.Duration // luc bat dau, tinh tu start
	d     time.Duration
	cls   uint8
	ep    uint8
	bytes int32
	err   uint8 // 0 ok, 1 loi, 2 loi 503
	get   bool  // request GET trong che do tron (-getfrac); false: theo -mode
}

func parseMix(s string) ([]class, error) {
	var cs []class
	for _, it := range strings.Split(s, ",") {
		b, rest, ok := strings.Cut(strings.TrimSpace(it), "=")
		rng, w, ok2 := strings.Cut(rest, "@")
		lo, hi, ok3 := strings.Cut(rng, "-")
		if !ok || !ok2 || !ok3 {
			return nil, fmt.Errorf("-mix: %q khong dung dang bucket=min-max@trongso", it)
		}
		mn, e1 := strconv.Atoi(lo)
		mx, e2 := strconv.Atoi(hi)
		wt, e3 := strconv.Atoi(w)
		if e1 != nil || e2 != nil || e3 != nil || mn <= 0 || mx < mn || wt <= 0 {
			return nil, fmt.Errorf("-mix: %q co so khong hop le", it)
		}
		cs = append(cs, class{b, mn, mx, wt})
	}
	return cs, nil
}

func newClient(ep, cacert, ak, sk string) (*s3.Client, error) {
	tr := &http.Transport{MaxIdleConns: 4096, MaxIdleConnsPerHost: 4096, IdleConnTimeout: 90 * time.Second}
	if strings.HasPrefix(ep, "https://") {
		cfg := &tls.Config{MinVersion: tls.VersionTLS13}
		if cacert != "" {
			pem, err := os.ReadFile(cacert)
			if err != nil {
				return nil, err
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("-cacert %s: khong doc duoc chung chi", cacert)
			}
			cfg.RootCAs = pool
		}
		tr.TLSClientConfig = cfg
	}
	return s3.New(s3.Options{
		Region: "default", BaseEndpoint: aws.String(ep), UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider(ak, sk, ""),
		HTTPClient:                 &http.Client{Transport: tr, Timeout: 2 * time.Minute},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		RetryMaxAttempts:           1,
	}), nil
}

func pctOf(all []time.Duration, p float64) float64 {
	if len(all) == 0 {
		return 0
	}
	i := int(p * float64(len(all)-1))
	return float64(all[i].Microseconds()) / 1000
}

// summarize gom cac rec (da loc theo khoang) thanh mot result; secs la thoi luong cua khoang.
func summarize(rs []rec, secs float64, cls []class, nep int) result {
	var puts, gets []rec
	for _, r := range rs {
		if r.get {
			r.cls, r.ep = 0, 0
			gets = append(gets, r)
		} else {
			puts = append(puts, r)
		}
	}
	res := summarizeOps(puts, secs, cls, nep)
	if len(gets) > 0 {
		g := summarizeOps(gets, secs, cls[:1], 1)
		res.Get = &getResult{OK: g.OK, Errors: g.Errors, Err503: g.Err503, OpsPerS: g.OpsPerS, MBPerS: g.MBPerS, P50ms: g.P50ms, P95ms: g.P95ms, P99ms: g.P99ms, MaxMs: g.MaxMs}
	}
	return res
}

func summarizeOps(rs []rec, secs float64, cls []class, nep int) (res result) {
	res.Seconds = secs
	var all []time.Duration
	var bytesN int64
	per := make([][]time.Duration, len(cls))
	cr := make([]classResult, len(cls))
	for i, c := range cls {
		cr[i] = classResult{Bucket: c.bucket, Min: c.min, Max: c.max, Weight: c.weight}
	}
	epOps := make([]int64, nep)
	var cb = make([]int64, len(cls))
	for _, r := range rs {
		switch r.err {
		case 0:
			res.OK++
			bytesN += int64(r.bytes)
			all = append(all, r.d)
			per[r.cls] = append(per[r.cls], r.d)
			cr[r.cls].OK++
			cb[r.cls] += int64(r.bytes)
			epOps[r.ep]++
		case 2:
			res.Err503++
			cr[r.cls].Err503++
			fallthrough
		default:
			res.Errors++
			cr[r.cls].Errors++
		}
	}
	sort.Slice(all, func(a, b int) bool { return all[a] < all[b] })
	res.OpsPerS = float64(res.OK) / secs
	res.MBPerS = float64(bytesN) / 1e6 / secs
	res.P50ms, res.P90ms, res.P95ms, res.P99ms, res.P999ms, res.MaxMs = pctOf(all, .5), pctOf(all, .9), pctOf(all, .95), pctOf(all, .99), pctOf(all, .999), pctOf(all, 1)
	if nep > 1 {
		res.EndpointOps = epOps
	}
	if len(cls) > 1 {
		for i := range cr {
			l := per[i]
			sort.Slice(l, func(a, b int) bool { return l[a] < l[b] })
			cr[i].OpsPerS = float64(cr[i].OK) / secs
			cr[i].MBPerS = float64(cb[i]) / 1e6 / secs
			cr[i].P50ms, cr[i].P95ms, cr[i].P99ms, cr[i].MaxMs = pctOf(l, .5), pctOf(l, .95), pctOf(l, .99), pctOf(l, 1)
		}
		res.Classes = cr
	}
	return
}

// afterWarmup giu cac request hoan thanh (off + d) tu moc warmup tro di; warmup <= 0: giu het.
// Tai van chay tron trong khoang khoi dong, chi la khong dua vao thong ke (vong 10: o 60 s co pha nap day bo dem ~10 s dau).
func afterWarmup(rs []rec, warmup time.Duration) []rec {
	if warmup <= 0 {
		return rs
	}
	out := make([]rec, 0, len(rs))
	for _, r := range rs {
		if r.off+r.d >= warmup {
			out = append(out, r)
		}
	}
	return out
}

func main() {
	mode := flag.String("mode", "put", "put | get")
	endpoint := flag.String("endpoint", "http://haproxy:8080", "mot hoac nhieu endpoint cach nhau dau phay (ket noi chia deu cho cac endpoint)")
	cacert := flag.String("cacert", "", "file CA (PEM) tin cay cho endpoint https")
	mixFlag := flag.String("mix", "", "put: tai tron nhieu bucket/co, dang bucket=min-max@trongso,...")
	interval := flag.Duration("interval", 0, "them mot dong ket qua cho moi khoang thoi gian nay (0: khong)")
	bucket := flag.String("bucket", "obj-45d", "")
	ak := flag.String("ak", "DEVCAMOWNER000000001", "")
	sk := flag.String("sk", "devcamownersecret00000000000000000000001", "")
	size := flag.Int("size", 100*1024, "kich thuoc object (put)")
	maxSize := flag.Int("maxsize", 0, "put: kich thuoc ngau nhien deu trong [size, maxsize] (0: co dinh = size)")
	rate := flag.Float64("rate", 0, "gioi han request/s cho ca lan chay (0: khong gioi han, vong kin)")
	conc := flag.Int("c", 64, "so request dong thoi")
	dur := flag.Duration("d", 60*time.Second, "thoi gian chay")
	maxOps := flag.Int64("n", 0, "dung sau n request thanh cong (0: theo thoi gian)")
	sources := flag.Int("sources", 1000, "so source")
	keysPath := flag.String("keys", "", "file key: put ghi vao, get doc ra")
	label := flag.String("label", "", "nhan ket qua")
	once := flag.Bool("once", false, "get: tron key, moi key doc dung mot lan (doc nguoi, khong trung cache)")
	maxKeys := flag.Int("maxkeys", 0, "get: chi dung toi da bay nhieu key (0: tat ca)")
	getFrac := flag.Float64("getfrac", 0, "put: ti le request la GET (0-1; G2 = 0.1); -rate la nhip tong, GET doc key cu tu -getkeys")
	getKeysPath := flag.String("getkeys", "", "file key cu (da nap, da flush) de GET khi -getfrac > 0; dang key hoac bucket<TAB>key")
	warmup := flag.Duration("warmup", 0, "bo cac request hoan thanh trong khoang dau nay khoi thong ke dong tong (van chay tai; dong -interval van tinh tu dau)")
	out := flag.String("json", "", "them ket qua (JSON lines) vao file nay")
	flag.Parse()

	var clis []*s3.Client
	eps := strings.Split(*endpoint, ",")
	for _, ep := range eps {
		c, err := newClient(strings.TrimSpace(ep), *cacert, *ak, *sk)
		if err != nil {
			fail(err)
		}
		clis = append(clis, c)
	}
	ctx := context.Background()
	if *mode == "lc1" { // dat rule het han 1 ngay cho ca bucket
		_, err := clis[0].PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{Bucket: bucket,
			LifecycleConfiguration: &types.BucketLifecycleConfiguration{Rules: []types.LifecycleRule{{
				ID: aws.String("exp1"), Status: types.ExpirationStatusEnabled, Filter: &types.LifecycleRuleFilter{Prefix: aws.String("")},
				Expiration: &types.LifecycleExpiration{Days: aws.Int32(1)}}}}})
		if err != nil {
			fail(err)
		}
		fmt.Println("da dat lifecycle 1 ngay cho", *bucket)
		return
	}
	if *maxSize < *size {
		*maxSize = *size
	}
	classes := []class{{*bucket, *size, *maxSize, 1}}
	if *mixFlag != "" {
		if *mode != "put" {
			fail(fmt.Errorf("-mix chi dung cho put"))
		}
		var err error
		if classes, err = parseMix(*mixFlag); err != nil {
			fail(err)
		}
	}
	totalW, maxBody := 0, 0
	for _, c := range classes {
		totalW += c.weight
		maxBody = max(maxBody, c.max)
	}
	var gkeys []getKey
	if *getFrac > 0 {
		if *mode != "put" || *getKeysPath == "" || *getFrac >= 1 {
			fail(fmt.Errorf("-getfrac can -mode put, 0 < getfrac < 1 va -getkeys"))
		}
		var err error
		if gkeys, err = readGetKeys(*getKeysPath, *bucket, 0); err != nil {
			fail(err)
		}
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
	body := make([]byte, maxBody)
	rand.Read(body)
	var okN, cursor, slot atomic.Int64
	var firstErr atomic.Value
	recs := make([][]rec, *conc)
	deadline := time.Now().Add(*dur)
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := mrand.New(mrand.NewPCG(uint64(w), uint64(time.Now().UnixNano())))
			epi := w % len(clis)
			cli := clis[epi]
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
				ci := 0
				if len(classes) > 1 {
					x := r.IntN(totalW)
					for ci = 0; x >= classes[ci].weight; ci++ {
						x -= classes[ci].weight
					}
				}
				cl := classes[ci]
				t0 := time.Now()
				op, mixGet := *mode, false
				if isGet(r, *getFrac) {
					op, mixGet = "mixget", true
				}
				switch op {
				case "mixget":
					gk := pickGetKey(r, gkeys)
					var o *s3.GetObjectOutput
					o, err = cli.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(gk.bucket), Key: aws.String(gk.key)})
					if err == nil {
						bb := bytes.NewBuffer(buf[:0])
						var m int64
						m, err = io.Copy(bb, o.Body)
						o.Body.Close()
						n = int(m)
					}
				case "put":
					var rb [6]byte
					rand.Read(rb[:])
					k := fmt.Sprintf("obj-%05d/%s/%s.bin", r.IntN(*sources), time.Now().UTC().Format("20060102150405"), hex.EncodeToString(rb[:]))
					b := body[:cl.min+r.IntN(cl.max-cl.min+1)]
					_, err = cli.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(cl.bucket), Key: aws.String(k), Body: bytes.NewReader(b), ContentLength: aws.Int64(int64(len(b)))})
					if err == nil {
						n = len(b)
						if *keysPath != "" {
							kmu.Lock()
							if len(classes) > 1 {
								keys = append(keys, cl.bucket+"\t"+k)
							} else {
								keys = append(keys, k)
							}
							kmu.Unlock()
						}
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
					o, err = cli.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(cl.bucket), Key: aws.String(k)})
					if err == nil {
						buf = buf[:0]
						bb := bytes.NewBuffer(buf)
						var m int64
						m, err = io.Copy(bb, o.Body)
						o.Body.Close()
						n = int(m)
					}
				}
				rc := rec{off: t0.Sub(start), d: time.Since(t0), cls: uint8(ci), ep: uint8(epi), bytes: int32(n), get: mixGet}
				if err != nil {
					rc.err = 1
					var re interface{ HTTPStatusCode() int }
					if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusServiceUnavailable {
						rc.err = 2
					}
					firstErr.CompareAndSwap(nil, err.Error())
				} else {
					okN.Add(1)
				}
				recs[w] = append(recs[w], rc)
			}
		}(w)
	}
	wg.Wait()
	el := time.Since(start).Seconds()
	var all []rec
	for _, l := range recs {
		all = append(all, l...)
	}
	fill := func(res *result) {
		res.Label, res.Mode, res.Bucket, res.Size, res.Conc, res.Rate = *label, *mode, classes[0].bucket, classes[0].min, *conc, *rate
		if len(classes) > 1 {
			res.Bucket, res.Size = "mix", 0
		}
		if classes[0].max > classes[0].min && len(classes) == 1 {
			res.MaxSize = classes[0].max
		}
		if e := firstErr.Load(); e != nil {
			res.FirstErr = e.(string)
		}
	}
	var lines [][]byte
	if *interval > 0 {
		n := int(el / interval.Seconds())
		if float64(n)*interval.Seconds() < el-1 {
			n++
		}
		by := make([][]rec, n)
		for _, r := range all {
			i := min(int(r.off / *interval), n-1)
			by[i] = append(by[i], r)
		}
		for i := range by {
			secs := interval.Seconds()
			if i == n-1 && el < float64(i+1)*secs {
				secs = el - float64(i)*secs
			}
			res := summarize(by[i], secs, classes, len(clis))
			fill(&res)
			res.Label, res.Minute = fmt.Sprintf("%s-m%d", *label, i+1), i+1
			j, _ := json.Marshal(res)
			lines = append(lines, j)
		}
	}
	tot, totSecs := all, el
	if *warmup > 0 && *warmup < time.Duration(el*float64(time.Second)) {
		tot, totSecs = afterWarmup(all, *warmup), el-warmup.Seconds()
	}
	res := summarize(tot, totSecs, classes, len(clis))
	fill(&res)
	j, _ := json.Marshal(res)
	lines = append(lines, j)
	for _, l := range lines {
		fmt.Println(string(l))
	}
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			for _, l := range lines {
				f.Write(append(l, '\n'))
			}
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
