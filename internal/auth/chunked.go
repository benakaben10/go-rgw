package auth

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Cac dang aws-chunked (x-amz-content-sha256).
const (
	StreamingUnsignedTrailer = "STREAMING-UNSIGNED-PAYLOAD-TRAILER"
	StreamingSigned          = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD"
	StreamingSignedTrailer   = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER"
)

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

var (
	errChunkMalformed = errf(http.StatusBadRequest, "IncompleteBody", "The aws-chunked body is malformed.")
	// RGW 19.2.7 tra 400 XAmzContentSHA256Mismatch khi chu ky mot chunk hoac trailer sai.
	errChunkSig  = errf(http.StatusBadRequest, "XAmzContentSHA256Mismatch", "The provided 'x-amz-content-sha256' header does not match what was computed.")
	errChunkSize = errf(http.StatusBadRequest, "IncompleteBody", "You did not provide the number of bytes specified by the x-amz-decoded-content-length header.")
)

// Checksum la mot checksum S3 (x-amz-checksum-<algo>) can doi chieu voi body.
type Checksum struct {
	Name  string // vd x-amz-checksum-crc32
	Value string // base64
}

var crc64NVMe = crc64.MakeTable(0x9a6c9329ac4bc9b5)

func newChecksum(header string) hash.Hash {
	switch strings.ToLower(header) {
	case "x-amz-checksum-crc32":
		return crc32.NewIEEE()
	case "x-amz-checksum-crc32c":
		return crc32.New(crc32.MakeTable(crc32.Castagnoli))
	case "x-amz-checksum-crc64nvme":
		return crc64.New(crc64NVMe)
	case "x-amz-checksum-sha1":
		return sha1.New()
	case "x-amz-checksum-sha256":
		return sha256.New()
	}
	return nil
}

// VerifyChecksum doi chieu checksum S3. Khac RGW 19.2.7 co chu y: RGW 19.2.7 chua kiem x-amz-checksum-*
// (bo qua gia tri sai va ghi du lieu), gateway tu choi BadDigest de khong luu du lieu hong.
// VerifyChecksum doi chieu checksum S3 voi body; algorithm la nhu "CRC32" trong thong bao loi.
func VerifyChecksum(c Checksum, body []byte) *Error {
	h := newChecksum(c.Name)
	if h == nil {
		return errf(http.StatusBadRequest, "InvalidRequest", "Unsupported checksum algorithm: "+c.Name)
	}
	h.Write(body)
	if base64.StdEncoding.EncodeToString(h.Sum(nil)) != c.Value {
		algo := strings.ToUpper(strings.TrimPrefix(strings.ToLower(c.Name), "x-amz-checksum-"))
		return errf(http.StatusBadRequest, "BadDigest", "The "+algo+" you specified did not match the calculated checksum.")
	}
	return nil
}

// HeaderChecksum tra checksum S3 khai trong header (PUT thuong), neu co.
func HeaderChecksum(r *http.Request) (Checksum, bool) {
	for name, v := range r.Header {
		if newChecksum(name) != nil && len(v) > 0 {
			return Checksum{Name: strings.ToLower(name), Value: v[0]}, true
		}
	}
	return Checksum{}, false
}

// DecodeChunked giai ma body aws-chunked vao dst (do dai dung bang x-amz-decoded-content-length),
// kiem chu ky tung chunk (dang co ky) va chu ky trailer, va tra checksum trong trailer (neu co).
func DecodeChunked(body io.Reader, dst []byte, res Result) (Checksum, *Error) {
	br := bufio.NewReaderSize(body, 64<<10)
	signed := res.Streaming == StreamingSigned || res.Streaming == StreamingSignedTrailer
	trailer := res.Streaming == StreamingUnsignedTrailer || res.Streaming == StreamingSignedTrailer
	prev := res.SeedSig
	n := 0
	readLine := func() (string, bool) {
		l, err := br.ReadString('\n')
		if err != nil || !strings.HasSuffix(l, "\r\n") || len(l) > 4096 {
			return "", false
		}
		return l[:len(l)-2], true
	}
	for {
		line, ok := readLine()
		if !ok {
			return Checksum{}, errChunkMalformed
		}
		sizeStr, ext, _ := strings.Cut(line, ";")
		size, err := strconv.ParseInt(strings.TrimSpace(sizeStr), 16, 64)
		if err != nil || size < 0 {
			return Checksum{}, errChunkMalformed
		}
		if int64(n)+size > int64(len(dst)) {
			return Checksum{}, errChunkSize
		}
		chunk := dst[n : n+int(size)]
		if _, err := io.ReadFull(br, chunk); err != nil {
			return Checksum{}, errChunkSize
		}
		if signed {
			sig, found := strings.CutPrefix(ext, "chunk-signature=")
			if !found {
				return Checksum{}, errChunkSig
			}
			sum := sha256.Sum256(chunk)
			sts := "AWS4-HMAC-SHA256-PAYLOAD\n" + res.AmzDate + "\n" + res.Scope + "\n" + prev + "\n" + emptySHA256 + "\n" + hex.EncodeToString(sum[:])
			want := hex.EncodeToString(hmacSHA256(res.SigningKey, sts))
			if !hmac.Equal([]byte(want), []byte(strings.ToLower(sig))) {
				return Checksum{}, errChunkSig
			}
			prev = want
		}
		n += int(size)
		if size == 0 {
			break
		}
		if l, ok := readLine(); !ok || l != "" {
			return Checksum{}, errChunkMalformed
		}
	}
	if n != len(dst) {
		return Checksum{}, errChunkSize
	}
	var cs Checksum
	if !trailer {
		// Dang co ky khong trailer: chunk 0 roi dong trong. Thieu dong trong van chap nhan.
		readLine()
		return cs, nil
	}
	var canon strings.Builder
	trailerSig := ""
	for {
		l, ok := readLine()
		if !ok {
			return Checksum{}, errChunkMalformed
		}
		if l == "" {
			break
		}
		name, val, found := strings.Cut(l, ":")
		if !found {
			return Checksum{}, errChunkMalformed
		}
		name = strings.ToLower(strings.TrimSpace(name))
		val = strings.TrimSpace(val)
		if name == "x-amz-trailer-signature" {
			trailerSig = val
			continue
		}
		canon.WriteString(name + ":" + val + "\n")
		if newChecksum(name) != nil {
			cs = Checksum{Name: name, Value: val}
		}
	}
	if res.Streaming == StreamingSignedTrailer {
		sum := sha256.Sum256([]byte(canon.String()))
		sts := "AWS4-HMAC-SHA256-TRAILER\n" + res.AmzDate + "\n" + res.Scope + "\n" + prev + "\n" + hex.EncodeToString(sum[:])
		want := hex.EncodeToString(hmacSHA256(res.SigningKey, sts))
		if !hmac.Equal([]byte(want), []byte(strings.ToLower(trailerSig))) {
			return Checksum{}, errChunkSig
		}
	}
	return cs, nil
}
