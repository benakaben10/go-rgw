// killtest (M3): cho gateway tu chet (SIGKILL) dung tai tung buoc cua PUT, khoi dong lai, roi
// kiem tra: moi PUT da nhan 200 doc lai dung noi dung; moi PUT chua nhan tra loi gui lai cung
// noi dung thi thanh cong (khong 412). Cuoi cung xoa mot object index va dung lai bang rebuild.
package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"packgw/internal/index"
	"packgw/internal/keyparse"
	"packgw/internal/radosx"
)

var (
	bin      = flag.String("bin", "/tmp/kt/packgw", "")
	rebuild  = flag.String("rebuild", "/tmp/kt/rebuild", "")
	cfg      = flag.String("config", "deploy/dev/killtest.yaml", "")
	endpoint = "http://127.0.0.1:18090"
	bucket   = "obj-45d"
)

type obj struct {
	key  string
	body []byte
}

func client() *s3.Client {
	return s3.New(s3.Options{Region: "default", BaseEndpoint: aws.String(endpoint), UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider("DEVCAMOWNER000000001", "devcamownersecret00000000000000000000001", ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, RetryMaxAttempts: 1,
		HTTPClient: &http.Client{Timeout: 30 * time.Second}})
}

func start(env ...string) *exec.Cmd {
	c := exec.Command(*bin, "-config", *cfg)
	c.Env = append(os.Environ(), env...)
	lf, _ := os.OpenFile("/tmp/kt/gw.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	c.Stdout, c.Stderr = lf, lf
	if err := c.Start(); err != nil {
		panic(err)
	}
	for i := 0; i < 100; i++ {
		if r, err := http.Get(endpoint + "/_packgw/health"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				return c
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	panic("gateway khong len")
}

func newObj(r *mrand.Rand) obj {
	var rb [8]byte
	rand.Read(rb[:])
	b := make([]byte, 4096+r.IntN(60000))
	rand.Read(b)
	return obj{fmt.Sprintf("obj-%03d/%s/%s.bin", r.IntN(50), time.Now().UTC().Format("20060102150405"), hex.EncodeToString(rb[:])), b}
}

func put(c *s3.Client, o obj) error {
	_, err := c.PutObject(context.Background(), &s3.PutObjectInput{Bucket: &bucket, Key: &o.key, Body: bytes.NewReader(o.body), ContentLength: aws.Int64(int64(len(o.body)))})
	return err
}

func check(c *s3.Client, o obj) error {
	out, err := c.GetObject(context.Background(), &s3.GetObjectInput{Bucket: &bucket, Key: &o.key})
	if err != nil {
		return err
	}
	defer out.Body.Close()
	got, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}
	if md5.Sum(got) != md5.Sum(o.body) {
		return errors.New("noi dung sai")
	}
	return nil
}

func main() {
	flag.Parse()
	points := []string{"blob.before_append", "blob.after_append", "put.after_append", "put.after_index"}
	c := client()
	var acked []obj
	failed := 0
	for round, p := range points {
		for rep := 0; rep < 3; rep++ {
			after := 1 + mrand.IntN(40)
			gw := start("PACKGW_FAILPOINT="+p, fmt.Sprintf("PACKGW_FAILPOINT_AFTER=%d", after))
			done := make(chan error, 1)
			go func() { done <- gw.Wait() }()
			var mu sync.Mutex
			var ok, pending []obj
			var wg sync.WaitGroup
			stop := make(chan struct{})
			for w := 0; w < 24; w++ {
				wg.Add(1)
				go func(w int) {
					defer wg.Done()
					r := mrand.New(mrand.NewPCG(uint64(round*100+rep*10+w), uint64(time.Now().UnixNano())))
					for {
						select {
						case <-stop:
							return
						default:
						}
						o := newObj(r)
						err := put(c, o)
						mu.Lock()
						if err == nil {
							ok = append(ok, o)
						} else {
							pending = append(pending, o)
						}
						mu.Unlock()
					}
				}(w)
			}
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				gw.Process.Kill()
				<-done
				fmt.Printf("  [%s] failpoint khong duoc cham trong 60s\n", p)
			}
			close(stop)
			wg.Wait()
			// Khoi dong lai binh thuong; gui lai moi PUT chua nhan tra loi, cung noi dung.
			gw = start()
			ackedBefore := len(ok)
			retryFail := 0
			for _, o := range pending {
				if err := put(c, o); err != nil {
					retryFail++
					if retryFail <= 3 {
						fmt.Printf("  gui lai %s loi: %v\n", o.key, err)
					}
					continue
				}
				ok = append(ok, o)
			}
			lost := 0
			for _, o := range ok {
				if err := check(c, o); err != nil {
					lost++
					if lost <= 3 {
						fmt.Printf("  MAT %s: %v\n", o.key, err)
					}
				}
			}
			fmt.Printf("[%s lan %d, chet o lan cham %d] PUT da nhan 200: %d, chua nhan tra loi: %d, gui lai loi: %d, doc lai sai/mat: %d\n",
				p, rep+1, after, ackedBefore, len(pending), retryFail, lost)
			failed += lost + retryFail
			acked = append(acked, ok...)
			gw.Process.Kill()
			gw.Wait()
		}
	}

	// Rebuild: xoa object index cua mot source trong ngay, dung lai tu blob, doc lai.
	pat, _ := keyparse.Compile("{source}/{yyyymmddhhmmss}/{rest}")
	k0, _ := pat.Parse(acked[0].key)
	var victims []obj
	for _, o := range acked {
		if k, _ := pat.Parse(o.key); k.Source == k0.Source && k.Day() == k0.Day() {
			victims = append(victims, o)
		}
	}
	conn, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING")}, nil)
	if err != nil {
		panic(err)
	}
	ip, _ := conn.OpenPool("pack.index", 1)
	oid := index.ObjectName(bucket, k0.Day(), k0.Source)
	if err := ip.Remove(context.Background(), oid); err != nil {
		panic(err)
	}
	conn.Close()
	gw := start()
	missing := 0
	for _, o := range victims {
		if check(c, o) != nil {
			missing++
		}
	}
	out, err := exec.Command(*rebuild, "-config", *cfg, "-bucket", bucket, "-day", k0.Day()).CombinedOutput()
	fmt.Printf("rebuild: %s", out)
	if err != nil {
		panic(err)
	}
	back := 0
	for _, o := range victims {
		if check(c, o) == nil {
			back++
		}
	}
	gw.Process.Kill()
	gw.Wait()
	fmt.Printf("rebuild %s: %d object, mat sau khi xoa index: %d, doc lai duoc sau rebuild: %d\n", oid, len(victims), missing, back)
	if back != len(victims) || missing != len(victims) {
		failed++
	}
	if failed > 0 {
		fmt.Println("M3 KHONG DAT")
		os.Exit(1)
	}
	fmt.Println("M3 DAT:", len(acked), "object da xac nhan, khong mat object nao")
	_ = strings.TrimSpace
}
