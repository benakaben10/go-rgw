package s3api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"packgw/internal/auth"
	"packgw/internal/config"
	"packgw/internal/keyparse"
)

type fakeCreds map[string]auth.Credential

func (f fakeCreds) LookupKey(_ context.Context, ak string) (auth.Credential, error) {
	if c, ok := f[ak]; ok {
		return c, nil
	}
	return auth.Credential{}, auth.ErrNoSuchKey
}

type fakeOwners map[string]string

func (f fakeOwners) BucketOwner(_ context.Context, b string) (string, error) {
	if o, ok := f[b]; ok {
		return o, nil
	}
	return "", auth.ErrNoSuchBucket
}

const pattern = "{source}/{yyyymmddhhmmss}/{rest}"

func newTestServer(t *testing.T, cutover time.Time, rgw http.Handler) *httptest.Server {
	t.Helper()
	p, _ := keyparse.Compile(pattern)
	bs := config.NewBuckets([]config.Bucket{
		{Name: "obj-45d", RetentionDays: 45, Window: "day", DataPool: "x", KeyPattern: pattern, Dedupe: "check", Cutover: cutover, Pattern: p},
	})
	s := &Server{
		Buckets:  bs,
		Verifier: &auth.Verifier{Creds: fakeCreds{"OWNERKEY": {AccessKey: "OWNERKEY", SecretKey: "ownersecret", UserID: "obj-owner"}, "OTHERKEY": {AccessKey: "OTHERKEY", SecretKey: "othersecret", UserID: "other"}}},
		Owners:   fakeOwners{"obj-45d": "obj-owner"},
		Backend:  NewMemBackend(), RGW: rgw, MaxObjectSize: 4 << 20,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	s.Init(4)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv
}

func client(srv *httptest.Server, ak, sk string, opts ...func(*s3.Options)) *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint: aws.String(srv.URL), UsePathStyle: true, Region: "us-east-1",
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: ak, SecretAccessKey: sk}, nil
		}),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}, opts...)
}

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	var re interface{ HTTPStatusCode() int }
	if errors.As(err, &re) {
		return http.StatusText(re.HTTPStatusCode())
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestPutGetHead(t *testing.T) {
	srv := newTestServer(t, time.Time{}, nil)
	ctx := context.Background()
	c := client(srv, "OWNERKEY", "ownersecret")
	key := "C01/20261212103045/obj 1+2.bin"
	body := bytes.Repeat([]byte("0123456789"), 1000)

	out, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key), Body: bytes.NewReader(body), ContentType: aws.String("application/octet-stream")})
	if err != nil {
		t.Fatal(err)
	}
	if *out.ETag != `"0d22ba6fa77b2a7e0f8b1b3e3a7ab2a9"` && len(*out.ETag) != 34 {
		t.Fatalf("ETag la: %s", *out.ETag)
	}
	g, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(g.Body)
	if !bytes.Equal(got, body) || *g.ContentType != "application/octet-stream" || *g.ETag != *out.ETag {
		t.Fatalf("GET sai: len=%d ct=%s etag=%s", len(got), *g.ContentType, *g.ETag)
	}
	g, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key), Range: aws.String("bytes=5-14")})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(g.Body)
	if string(got) != "5678901234" || *g.ContentRange != "bytes 5-14/10000" {
		t.Fatalf("Range sai: %q %s", got, *g.ContentRange)
	}
	h, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key)})
	if err != nil || *h.ContentLength != 10000 {
		t.Fatalf("HEAD: %v", err)
	}
	// Ghi lai cung noi dung: thanh cong. Khac noi dung: 412.
	if _, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key), Body: bytes.NewReader(body)}); err != nil {
		t.Fatalf("PUT lap lai cung noi dung phai thanh cong: %v", err)
	}
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key), Body: strings.NewReader("khac")})
	if apiCode(err) != "PreconditionFailed" {
		t.Fatalf("ghi de noi dung khac phai 412, got %v", err)
	}
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key)})
	if apiCode(err) != "AccessDenied" {
		t.Fatalf("DELETE phai bi tu choi, got %v", err)
	}
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String("C01/20261212103045/khong-co")})
	if apiCode(err) != "NoSuchKey" {
		t.Fatalf("object khong co phai NoSuchKey, got %v", err)
	}
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key), Range: aws.String("bytes=20000-")})
	if apiCode(err) != "InvalidRange" {
		t.Fatalf("Range ngoai object phai InvalidRange, got %v", err)
	}

	// Presigned GET (dang client dung nhieu nhat).
	ps := s3.NewPresignClient(c)
	req, err := ps.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(key)}, s3.WithPresignExpires(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(req.URL)
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(got, body) {
		t.Fatalf("presigned GET: %d len=%d", resp.StatusCode, len(got))
	}
}

func TestRejections(t *testing.T) {
	srv := newTestServer(t, time.Time{}, nil)
	ctx := context.Background()
	owner := client(srv, "OWNERKEY", "ownersecret")
	cases := []struct {
		name string
		c    *s3.Client
		key  string
		body []byte
		want string
	}{
		{"khong phai chu bucket", client(srv, "OTHERKEY", "othersecret"), "C01/20261212103045/a.jpg", []byte("x"), "AccessDenied"},
		{"sai secret", client(srv, "OWNERKEY", "nope"), "C01/20261212103045/a.jpg", []byte("x"), "SignatureDoesNotMatch"},
		{"key sai mau", owner, "C01/2026-12-12/a.jpg", []byte("x"), "InvalidArgument"},
		{"qua 4 MB", owner, "C01/20261212103045/big.bin", make([]byte, 4<<20+1), "EntityTooLarge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String(tc.key), Body: bytes.NewReader(tc.body)})
			if apiCode(err) != tc.want {
				t.Fatalf("muon %s, nhan %v", tc.want, err)
			}
		})
	}
	_, err := owner.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("obj-45d")})
	if apiCode(err) != "NotImplemented" {
		t.Fatalf("list phai NotImplemented, got %v", err)
	}
	resp, _ := http.Get(srv.URL + "/obj-45d/C01/20261212103045/a.jpg")
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("GET an danh phai 403, got %d", resp.StatusCode)
	}
}

// Client mac dinh cua SDK moi (tinh checksum CRC cho moi PUT) van phai ghi duoc.
func TestDefaultSDKChecksums(t *testing.T) {
	srv := newTestServer(t, time.Time{}, nil)
	c := client(srv, "OWNERKEY", "ownersecret", func(o *s3.Options) {
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenSupported
	})
	_, err := c.PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String("C01/20261212103045/crc.jpg"), Body: bytes.NewReader([]byte("abc"))})
	if err != nil {
		t.Fatalf("PUT voi checksum mac dinh cua SDK: %v", err)
	}
}

// Key co ngay truoc moc T duoc chuyen nguyen ven sang RGW, ke ca Host va duong dan da ma hoa.
func TestCutoverProxy(t *testing.T) {
	var gotHost, gotPath string
	rgw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost, gotPath = r.Host, r.URL.EscapedPath()
		w.Header().Set("X-From", "rgw")
		w.Write([]byte("tu-rgw"))
	})
	cut := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	srv := newTestServer(t, cut, rgw)
	c := client(srv, "OWNERKEY", "ownersecret")
	ctx := context.Background()
	g, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String("C01/20261130235959/cu nhat.jpg")})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(g.Body)
	if string(b) != "tu-rgw" || gotPath != "/obj-45d/C01/20261130235959/cu%20nhat.jpg" || gotHost != strings.TrimPrefix(srv.URL, "http://") {
		t.Fatalf("chuyen tiep sai: body=%q path=%s host=%s", b, gotPath, gotHost)
	}
	gotPath = ""
	if _, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String("C01/20261201000000/moi.jpg"), Body: strings.NewReader("x")}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "" {
		t.Fatal("key tu moc T tro di phai do gateway xu ly")
	}
}
