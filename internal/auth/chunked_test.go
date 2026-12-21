package auth

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// Vi du trong tai lieu AWS "Signature Calculations for the Authorization Header: Transferring
// Payload in Multiple Chunks": 65 KiB + 1 KiB chu 'a', khoa mau, 20130524T000000Z us-east-1.
func TestSignedChunksAWSVector(t *testing.T) {
	key := hmacSHA256([]byte("AWS4wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"), "20130524")
	key = hmacSHA256(key, "us-east-1")
	key = hmacSHA256(key, "s3")
	key = hmacSHA256(key, "aws4_request")
	res := Result{Streaming: StreamingSigned, SigningKey: key, AmzDate: "20130524T000000Z", Scope: "20130524/us-east-1/s3/aws4_request",
		SeedSig: "4f232c4386841ef735655705268965c44a0e4690baa4adea153f7db9fa80a0a9"}
	sigs := []string{"ad80c730a21e5b8d04586a2213dd63b9a0e99e0e2307b0ade35a65485a288648",
		"0055627c9e194cb4542bae2aa5492e3c1575bbb81b612b7d234b86a503ef5497",
		"b6c6ea8a5354eaf15b3cb7646744f4275b71ea724fed81ceb9323e279d449df9"}
	var body bytes.Buffer
	for i, n := range []int{65536, 1024, 0} {
		fmt.Fprintf(&body, "%x;chunk-signature=%s\r\n%s\r\n", n, sigs[i], strings.Repeat("a", n))
	}
	dst := make([]byte, 66560)
	if _, e := DecodeChunked(bytes.NewReader(body.Bytes()), dst, res); e != nil {
		t.Fatalf("vi du cua AWS phai hop le: %v", e)
	}
	if !bytes.Equal(dst, bytes.Repeat([]byte("a"), 66560)) {
		t.Fatal("du lieu giai ma sai")
	}
	bad := bytes.Replace(body.Bytes(), []byte(sigs[1]), []byte(strings.Repeat("0", 64)), 1)
	if _, e := DecodeChunked(bytes.NewReader(bad), dst, res); e == nil || e.Code != "XAmzContentSHA256Mismatch" {
		t.Fatalf("chu ky chunk sai phai bi tu choi: %v", e)
	}
	if _, e := DecodeChunked(bytes.NewReader(body.Bytes()), make([]byte, 66561), res); e == nil {
		t.Fatal("thieu byte so voi x-amz-decoded-content-length phai bi tu choi")
	}
}

func TestUnsignedTrailer(t *testing.T) {
	res := Result{Streaming: StreamingUnsignedTrailer}
	ok := "3\r\nabc\r\n0\r\nx-amz-checksum-crc32:NSRBwg==\r\n\r\n"
	dst := make([]byte, 3)
	cs, e := DecodeChunked(strings.NewReader(ok), dst, res)
	if e != nil || string(dst) != "abc" || cs.Name != "x-amz-checksum-crc32" {
		t.Fatalf("%v %q %+v", e, dst, cs)
	}
	if e := VerifyChecksum(cs, dst); e != nil {
		t.Fatalf("crc32 cua abc phai khop: %v", e)
	}
	if e := VerifyChecksum(Checksum{"x-amz-checksum-crc32", "AAAAAA=="}, dst); e == nil || e.Code != "BadDigest" {
		t.Fatalf("crc sai phai BadDigest: %v", e)
	}
}
