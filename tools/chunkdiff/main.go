// chunkdiff gui cung mot PUT aws-chunked (ky bang SigV4) toi RGW va gateway, so ma tra ve.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

func hm(k []byte, s string) []byte {
	m := hmacNew(k)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func main() {
	ak, sk := os.Getenv("AK"), os.Getenv("SK")
	cred := aws.Credentials{AccessKeyID: ak, SecretAccessKey: sk}
	type tc struct {
		name, mode, crc string
		tamperSig       bool
	}
	cases := []tc{
		{"unsigned-trailer crc dung", "STREAMING-UNSIGNED-PAYLOAD-TRAILER", "NSRBwg==", false},
		{"unsigned-trailer crc sai", "STREAMING-UNSIGNED-PAYLOAD-TRAILER", "AAAAAA==", false},
		{"signed chunk dung", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD", "", false},
		{"signed chunk chu ky sai", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD", "", true},
	}
	targets := []struct{ name, base, bucket string }{{"rgw", os.Getenv("RGW"), os.Getenv("RGW_BUCKET")}, {"gw", os.Getenv("GW"), os.Getenv("GW_BUCKET")}}
	diff := 0
	for _, c := range cases {
		codes := []string{}
		for _, t := range targets {
			now := time.Now().UTC()
			key := "C01/" + now.Format("20060102150405") + "/chunk-" + fmt.Sprint(now.UnixNano())
			req, _ := http.NewRequest(http.MethodPut, t.base+"/"+t.bucket+"/"+key, nil)
			req.Header.Set("Content-Encoding", "aws-chunked")
			req.Header.Set("X-Amz-Decoded-Content-Length", "3")
			req.Header.Set("X-Amz-Content-Sha256", c.mode)
			if c.crc != "" {
				req.Header.Set("X-Amz-Trailer", "x-amz-checksum-crc32")
			}
			body := ""
			if c.mode == "STREAMING-AWS4-HMAC-SHA256-PAYLOAD" {
				body = "PLACEHOLDER"
			} else {
				body = "3\r\nabc\r\n0\r\nx-amz-checksum-crc32:" + c.crc + "\r\n\r\n"
			}
			if body == "PLACEHOLDER" {
				// do dai body co ky: biet truoc vi chu ky luon 64 hex
				l := func(n int) int { return len(fmt.Sprintf("%x", n)) + len(";chunk-signature=") + 64 + 2 + n + 2 }
				req.ContentLength = int64(l(3) + l(0))
			} else {
				req.ContentLength = int64(len(body))
			}
			req.Header.Set("Content-Length", fmt.Sprint(req.ContentLength))
			if err := v4.NewSigner().SignHTTP(context.Background(), cred, req, c.mode, "s3", "default", now); err != nil {
				panic(err)
			}
			if body == "PLACEHOLDER" {
				auth := req.Header.Get("Authorization")
				seed := auth[strings.LastIndex(auth, "Signature=")+10:]
				date := now.Format("20060102")
				k := hm([]byte("AWS4"+sk), date)
				k = hm(k, "default")
				k = hm(k, "s3")
				k = hm(k, "aws4_request")
				scope := date + "/default/s3/aws4_request"
				prev := seed
				var b strings.Builder
				for _, d := range []string{"abc", ""} {
					s := sha256.Sum256([]byte(d))
					sts := "AWS4-HMAC-SHA256-PAYLOAD\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + prev + "\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n" + hex.EncodeToString(s[:])
					sig := hex.EncodeToString(hm(k, sts))
					prev = sig
					if c.tamperSig && d == "abc" {
						sig = strings.Repeat("0", 64)
					}
					fmt.Fprintf(&b, "%x;chunk-signature=%s\r\n%s\r\n", len(d), sig, d)
				}
				body = b.String()
			}
			req.Body = io.NopCloser(strings.NewReader(body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes = append(codes, "ERR "+err.Error())
				continue
			}
			rb, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			code := ""
			if i := strings.Index(string(rb), "<Code>"); i >= 0 {
				code = string(rb)[i+6:]
				code = code[:strings.Index(code, "<")]
			}
			codes = append(codes, fmt.Sprintf("%d %s", resp.StatusCode, code))
		}
		mark := "  "
		if codes[0] != codes[1] {
			mark = "XX"
			diff++
		}
		fmt.Printf("%s %-28s rgw=%-28s gw=%s\n", mark, c.name, codes[0], codes[1])
	}
	fmt.Printf("%d/%d khac nhau\n", diff, len(cases))
}

func hmacNew(k []byte) interface {
	Write([]byte) (int, error)
	Sum([]byte) []byte
} {
	return hmac.New(sha256.New, k)
}
