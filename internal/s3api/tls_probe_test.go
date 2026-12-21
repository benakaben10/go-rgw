package s3api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Ghi lai cach SDK moi gui PUT qua HTTPS voi cau hinh checksum mac dinh: neu no dung
// aws-chunked thi cau hoi mo so 1 cua thiet ke khong con la gia thuyet.
func TestProbeSDKOverTLS(t *testing.T) {
	var seen http.Header
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(200)
	}))
	defer srv.Close()
	for _, mode := range []aws.RequestChecksumCalculation{aws.RequestChecksumCalculationWhenSupported, aws.RequestChecksumCalculationWhenRequired} {
		c := s3.New(s3.Options{
			BaseEndpoint: aws.String(srv.URL), UsePathStyle: true, Region: "us-east-1", HTTPClient: srv.Client(),
			Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "a", SecretAccessKey: "b"}, nil
			}),
			RequestChecksumCalculation: mode,
		})
		c.PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: aws.String("C01/20261212103045/x"), Body: bytes.NewReader([]byte("abc"))})
		t.Logf("checksum=%v: x-amz-content-sha256=%q content-encoding=%q x-amz-trailer=%q x-amz-decoded-content-length=%q",
			mode, seen.Get("X-Amz-Content-Sha256"), seen.Get("Content-Encoding"), seen.Get("X-Amz-Trailer"), seen.Get("X-Amz-Decoded-Content-Length"))
	}
}
