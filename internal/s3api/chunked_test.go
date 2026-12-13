package s3api

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"packgw/internal/auth"
	"packgw/internal/config"
	"packgw/internal/keyparse"
)

// SDK mac dinh qua HTTPS gui aws-chunked (STREAMING-UNSIGNED-PAYLOAD-TRAILER) kem checksum o
// trailer: gateway phai ghi dung va doc lai dung, voi moi thuat toan checksum.
func TestAWSChunkedOverTLS(t *testing.T) {
	p, _ := keyparse.Compile(pattern)
	s := &Server{
		Buckets:  config.NewBuckets([]config.Bucket{{Name: "cam-45d", RetentionDays: 45, Window: "day", DataPool: "x", KeyPattern: pattern, Dedupe: "check", Pattern: p}}),
		Verifier: &auth.Verifier{Creds: fakeCreds{"OWNERKEY": {AccessKey: "OWNERKEY", SecretKey: "ownersecret", UserID: "cam-owner"}}},
		Owners:   fakeOwners{"cam-45d": "cam-owner"},
		Backend:  NewMemBackend(), MaxObjectSize: 4 << 20, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	s.Init(8)
	var seen []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			seen = append(seen, r.Header.Get("X-Amz-Content-Sha256"))
		}
		s.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := s3.New(s3.Options{BaseEndpoint: aws.String(srv.URL), UsePathStyle: true, Region: "us-east-1", HTTPClient: srv.Client(),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "OWNERKEY", SecretAccessKey: "ownersecret"}, nil
		})}) // checksum mac dinh: WhenSupported
	ctx := context.Background()
	ts := time.Now().UTC().Format("20060102150405")
	for _, algo := range []types.ChecksumAlgorithm{"", types.ChecksumAlgorithmCrc32, types.ChecksumAlgorithmCrc32c, types.ChecksumAlgorithmCrc64nvme, types.ChecksumAlgorithmSha1, types.ChecksumAlgorithmSha256} {
		for _, n := range []int{0, 3, 100 << 10, 4 << 20} {
			body := make([]byte, n)
			rand.Read(body)
			key := "C01/" + ts + "/" + string(algo) + "-" + time.Now().Format("150405.000000000")
			_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("cam-45d"), Key: aws.String(key), Body: bytes.NewReader(body), ChecksumAlgorithm: algo})
			if err != nil {
				t.Fatalf("PUT %s %d byte: %v", algo, n, err)
			}
			out, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("cam-45d"), Key: aws.String(key)})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(out.Body)
			out.Body.Close()
			if !bytes.Equal(got, body) {
				t.Fatalf("%s %d byte: doc lai sai", algo, n)
			}
		}
	}
	streaming := 0
	for _, v := range seen {
		if strings.HasPrefix(v, "STREAMING-") {
			streaming++
		}
	}
	if streaming == 0 {
		t.Fatalf("SDK khong gui aws-chunked lan nao: %v", seen[:3])
	}
	t.Logf("%d/%d PUT dung aws-chunked (%s)", streaming, len(seen), seen[0])
}

// Body aws-chunked voi checksum trailer sai phai bi tu choi BadDigest; dung thi ghi duoc.
func TestAWSChunkedTrailerChecksum(t *testing.T) {
	srv := newTestServer(t, time.Time{}, nil)
	signer := v4.NewSigner()
	send := func(key, crc string) int {
		body := "3\r\nabc\r\n0\r\nx-amz-checksum-crc32:" + crc + "\r\n\r\n"
		r, _ := http.NewRequest(http.MethodPut, srv.URL+"/cam-45d/C01/"+time.Now().UTC().Format("20060102150405")+"/"+key, strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Encoding", "aws-chunked")
		r.Header.Set("X-Amz-Decoded-Content-Length", "3")
		r.Header.Set("X-Amz-Trailer", "x-amz-checksum-crc32")
		r.Header.Set("X-Amz-Content-Sha256", auth.StreamingUnsignedTrailer)
		if err := signer.SignHTTP(context.Background(), aws.Credentials{AccessKeyID: "OWNERKEY", SecretAccessKey: "ownersecret"}, r, auth.StreamingUnsignedTrailer, "s3", "us-east-1", time.Now()); err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 && !bytes.Contains(b, []byte("BadDigest")) {
			t.Logf("body: %s", b)
		}
		return resp.StatusCode
	}
	if c := send("good", "NSRBwg=="); c != 200 {
		t.Fatalf("checksum dung phai 200, nhan %d", c)
	}
	if c := send("bad", "AAAAAA=="); c != 400 {
		t.Fatalf("checksum sai phai 400 BadDigest, nhan %d", c)
	}
}
