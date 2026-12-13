package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	testAK = "AKIDCAMOWNER00000001"
	testSK = "secret/with+chars0000000000000000000001"
)

type fakeCreds map[string]Credential

func (f fakeCreds) LookupKey(_ context.Context, ak string) (Credential, error) {
	if c, ok := f[ak]; ok {
		return c, nil
	}
	return Credential{}, ErrNoSuchKey
}

type fakeOwners map[string]string

func (f fakeOwners) BucketOwner(_ context.Context, b string) (string, error) {
	if o, ok := f[b]; ok {
		return o, nil
	}
	return "", ErrNoSuchBucket
}

var creds = fakeCreds{testAK: {AccessKey: testAK, SecretKey: testSK, UserID: "cam-owner"}}

type outcome struct {
	res  Result
	err  *Error
	body []byte
}

// serve chay Verify trong mot HTTP server that de request di qua net/http nhu thuc te.
func serve(t *testing.T, v *Verifier) (*httptest.Server, func() outcome) {
	t.Helper()
	ch := make(chan outcome, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := v.Verify(r.Context(), r)
		body, _ := io.ReadAll(r.Body)
		ch <- outcome{res, err, body}
	}))
	t.Cleanup(srv.Close)
	return srv, func() outcome { return <-ch }
}

func objURL(srv *httptest.Server, bucket, key string) *url.URL {
	u, _ := url.Parse(srv.URL)
	u.Path = "/" + bucket + "/" + key
	u.RawPath = "/" + bucket + "/" + uriEncode(key, false)
	return u
}

func sdkSign(t *testing.T, req *http.Request, body []byte, ak, sk string, at time.Time) {
	t.Helper()
	sum := sha256.Sum256(body)
	h := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", h)
	s := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	if err := s.SignHTTP(context.Background(), aws.Credentials{AccessKeyID: ak, SecretAccessKey: sk}, req, h, "s3", "us-east-1", at); err != nil {
		t.Fatal(err)
	}
}

func do(t *testing.T, req *http.Request) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestV4Header(t *testing.T) {
	now := time.Now().UTC()
	v := &Verifier{Creds: creds, Now: func() time.Time { return now }}
	srv, got := serve(t, v)
	key := "C01 AB/20261212103045/a+b=c&d(1)~é.jpg"

	// PUT co body va hash payload.
	body := []byte("hello camera")
	req, _ := http.NewRequest(http.MethodPut, objURL(srv, "cam-45d", key).String(), bytes.NewReader(body))
	req.URL = objURL(srv, "cam-45d", key)
	req.Header.Set("Content-Type", "image/jpeg")
	sdkSign(t, req, body, testAK, testSK, now)
	do(t, req)
	o := got()
	if o.err != nil || o.res.Kind != V4Header || o.res.Credential.UserID != "cam-owner" {
		t.Fatalf("PUT hop le bi tu choi: %+v %v", o.res, o.err)
	}
	sum := sha256.Sum256(o.body)
	if e := o.res.CheckPayload(sum[:]); e != nil {
		t.Fatalf("payload hop le: %v", e)
	}
	bad := sha256.Sum256([]byte("tampered"))
	if e := o.res.CheckPayload(bad[:]); e == nil || e.Code != "XAmzContentSHA256Mismatch" {
		t.Fatalf("body bi sua phai loi, got %v", e)
	}

	cases := []struct {
		name     string
		ak, sk   string
		at       time.Time
		mutate   func(*http.Request)
		wantCode string
	}{
		{"sai secret", testAK, "wrong", now, nil, "SignatureDoesNotMatch"},
		{"key khong ton tai", "AKIDNOPE", testSK, now, nil, "InvalidAccessKeyId"},
		{"lech dong ho 20 phut", testAK, testSK, now.Add(-20 * time.Minute), nil, "RequestTimeTooSkewed"},
		{"lech 14 phut van hop le", testAK, testSK, now.Add(-14 * time.Minute), nil, ""},
		{"sua header da ky", testAK, testSK, now, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, "SignatureDoesNotMatch"},
		{"them query sau khi ky", testAK, testSK, now, func(r *http.Request) { r.URL.RawQuery = "x=1" }, "SignatureDoesNotMatch"},
		{"thieu content-sha256", testAK, testSK, now, func(r *http.Request) { r.Header.Del("X-Amz-Content-Sha256") }, "InvalidRequest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, "", nil)
			req.URL = objURL(srv, "cam-45d", key)
			req.Host = req.URL.Host
			req.Header.Set("Content-Type", "image/jpeg")
			sdkSign(t, req, nil, tc.ak, tc.sk, tc.at)
			if tc.mutate != nil {
				tc.mutate(req)
			}
			do(t, req)
			o := got()
			code := ""
			if o.err != nil {
				code = o.err.Code
			}
			if code != tc.wantCode {
				t.Fatalf("muon %q, nhan %q (%v)", tc.wantCode, code, o.err)
			}
		})
	}
}

func TestV4Presigned(t *testing.T) {
	signAt := time.Now().UTC().Add(-time.Minute)
	var now atomic.Value
	now.Store(time.Now().UTC())
	v := &Verifier{Creds: creds, Now: func() time.Time { return now.Load().(time.Time) }}
	srv, got := serve(t, v)
	key := "C01/20261212103045/clip 1.mp4"

	presign := func(expires time.Duration) string {
		req, _ := http.NewRequest(http.MethodGet, "", nil)
		req.URL = objURL(srv, "cam-45d", key)
		req.Host = req.URL.Host
		q := req.URL.Query()
		q.Set("X-Amz-Expires", strconv.Itoa(int(expires.Seconds())))
		req.URL.RawQuery = q.Encode()
		s := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
		u, _, err := s.PresignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAK, SecretAccessKey: testSK}, req, UnsignedPayload, "s3", "us-east-1", signAt)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	get := func(u string) outcome {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return got()
	}
	u := presign(time.Hour)
	if o := get(u); o.err != nil || o.res.Kind != V4Presigned {
		t.Fatalf("presigned hop le bi tu choi: %v", o.err)
	}
	if o := get(strings.Replace(u, "clip%201", "clip%202", 1)); o.err == nil || o.err.Code != "SignatureDoesNotMatch" {
		t.Fatalf("doi key phai loi chu ky, got %v", o.err)
	}
	now.Store(signAt.Add(2 * time.Hour))
	if o := get(u); o.err == nil || o.err.Message != "Request has expired" {
		t.Fatalf("URL het han phai bi tu choi, got %v", o.err)
	}
	if o := get(presign(8 * 24 * time.Hour)); o.err == nil || o.err.Code != "AccessDenied" {
		t.Fatalf("Expires qua 7 ngay phai loi, got %v", o.err)
	}
}

// Vi du chinh thuc trong tai lieu S3 "Signing and authenticating REST requests" (path-style).
func TestV2DocExample(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/awsexamplebucket1/photos/puppy.jpg", nil)
	req.Header.Set("Date", "Tue, 27 Mar 2007 19:36:42 +0000")
	got := signV2(req, "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "Tue, 27 Mar 2007 19:36:42 +0000")
	if got != "qgk2+6Sv9/oM7G3qLEjTH1a1l1g=" {
		t.Fatalf("chu ky SigV2 sai: %s", got)
	}
}

func TestV2HeaderAndPresigned(t *testing.T) {
	now := time.Now().UTC()
	v := &Verifier{Creds: creds, Now: func() time.Time { return now }}
	date := now.Format(http.TimeFormat)

	req := httptest.NewRequest(http.MethodPut, "/cam-45d/C01/20261212103045/x%20y.jpg", strings.NewReader("abc"))
	req.Header.Set("Date", date)
	req.Header.Set("Content-Type", "image/jpeg")
	req.Header.Set("X-Amz-Meta-Foo", " bar  baz ")
	req.Header.Set("Authorization", "AWS "+testAK+":"+signV2(req, testSK, date))
	if res, e := v.Verify(context.Background(), req); e != nil || res.Kind != V2Header {
		t.Fatalf("v2 header hop le bi tu choi: %v", e)
	}
	req.Header.Set("X-Amz-Meta-Foo", "changed")
	if _, e := v.Verify(context.Background(), req); e == nil || e.Code != "SignatureDoesNotMatch" {
		t.Fatalf("sua x-amz header phai loi, got %v", e)
	}

	exp := strconv.FormatInt(now.Add(time.Hour).Unix(), 10)
	base := httptest.NewRequest(http.MethodGet, "/cam-45d/C01/20261212103045/x.jpg?response-content-type=image%2Fpng", nil)
	sig := signV2(base, testSK, exp)
	u := "/cam-45d/C01/20261212103045/x.jpg?response-content-type=image%2Fpng&AWSAccessKeyId=" + testAK + "&Expires=" + exp + "&Signature=" + url.QueryEscape(sig)
	if res, e := v.Verify(context.Background(), httptest.NewRequest(http.MethodGet, u, nil)); e != nil || res.Kind != V2Presigned {
		t.Fatalf("v2 presigned hop le bi tu choi: %v", e)
	}
	v.Now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, e := v.Verify(context.Background(), httptest.NewRequest(http.MethodGet, u, nil)); e == nil || e.Message != "Request has expired" {
		t.Fatalf("v2 presigned het han phai loi, got %v", e)
	}
}

func TestMultipleAuthAndAnonymous(t *testing.T) {
	v := &Verifier{Creds: creds}
	r := httptest.NewRequest(http.MethodGet, "/b/k?X-Amz-Signature=x", nil)
	r.Header.Set("Authorization", "AWS a:b")
	if _, e := v.Verify(context.Background(), r); e == nil || e.Code != "InvalidArgument" {
		t.Fatalf("hai co che xac thuc phai loi, got %v", e)
	}
	res, e := v.Verify(context.Background(), httptest.NewRequest(http.MethodGet, "/b/k", nil))
	if e != nil || res.Kind != Anonymous {
		t.Fatalf("request an danh: %v %v", res, e)
	}
	owners := fakeOwners{"cam-45d": "cam-owner"}
	if e := Authorize(context.Background(), owners, res, "cam-45d"); e == nil || e.Code != "AccessDenied" {
		t.Fatalf("an danh phai bi tu choi, got %v", e)
	}
	signed := Result{Kind: V4Header, Credential: Credential{UserID: "other"}}
	if e := Authorize(context.Background(), owners, signed, "cam-45d"); e == nil || e.Code != "AccessDenied" {
		t.Fatalf("khong phai chu bucket phai bi tu choi, got %v", e)
	}
	signed.Credential.UserID = "cam-owner"
	if e := Authorize(context.Background(), owners, signed, "cam-45d"); e != nil {
		t.Fatalf("chu bucket bi tu choi: %v", e)
	}
	if e := Authorize(context.Background(), owners, signed, "nope"); e == nil || e.Code != "NoSuchBucket" {
		t.Fatalf("bucket khong ton tai, got %v", e)
	}
}

type countingCreds struct {
	fakeCreds
	n atomic.Int32
}

func (c *countingCreds) LookupKey(ctx context.Context, ak string) (Credential, error) {
	c.n.Add(1)
	time.Sleep(5 * time.Millisecond)
	return c.fakeCreds.LookupKey(ctx, ak)
}

func TestCache(t *testing.T) {
	src := &countingCreds{fakeCreds: creds}
	c := NewCachedCredentials(src, time.Minute, 10*time.Second)
	now := time.Now()
	c.cache.now = func() time.Time { return now }
	done := make(chan struct{})
	for i := 0; i < 20; i++ {
		go func() { c.LookupKey(context.Background(), testAK); done <- struct{}{} }()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
	if n := src.n.Load(); n != 1 {
		t.Fatalf("20 tra cuu dong thoi phai gop thanh 1, got %d", n)
	}
	if _, err := c.LookupKey(context.Background(), "NOPE"); err != ErrNoSuchKey {
		t.Fatal(err)
	}
	c.LookupKey(context.Background(), "NOPE")
	if n := src.n.Load(); n != 2 {
		t.Fatalf("key khong ton tai phai duoc cache, so lan goi = %d", n)
	}
	now = now.Add(11 * time.Second)
	c.LookupKey(context.Background(), "NOPE")
	c.LookupKey(context.Background(), testAK)
	if n := src.n.Load(); n != 3 {
		t.Fatalf("sau 11s chi cache phu dinh het han, so lan goi = %d", n)
	}
	now = now.Add(time.Minute)
	c.LookupKey(context.Background(), testAK)
	if n := src.n.Load(); n != 4 {
		t.Fatalf("sau 71s cache key het han, so lan goi = %d", n)
	}
}
