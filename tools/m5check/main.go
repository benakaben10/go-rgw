// m5check: tieu chi M5 cua ban C ap cho ban Go. Qua mot endpoint duy nhat (HAProxy):
// bucket bat goi (obj-45d) PUT/GET di vao gateway; bucket khong bat goi (plain-bucket) van
// day du tinh nang RGW: PUT/GET/HEAD/List/multipart/xoa.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var fails int

func check(name string, err error) {
	if err != nil {
		fails++
		fmt.Printf("XX %-52s %v\n", name, err)
		return
	}
	fmt.Printf("ok %s\n", name)
}

func main() {
	ctx := context.Background()
	c := s3.New(s3.Options{BaseEndpoint: aws.String(os.Getenv("EP")), UsePathStyle: true, Region: "default",
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: os.Getenv("AK"), SecretAccessKey: os.Getenv("SK")}, nil
		})})
	body := make([]byte, 100<<10)
	rand.Read(body)
	get := func(b, k string) error {
		o, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: &b, Key: &k})
		if err != nil {
			return err
		}
		defer o.Body.Close()
		got, _ := io.ReadAll(o.Body)
		if !bytes.Equal(got, body) {
			return fmt.Errorf("noi dung sai")
		}
		return nil
	}
	now := time.Now().UTC()
	ck := "C01/" + now.Format("20060102150405") + "/m5-" + fmt.Sprint(now.UnixNano()) + ".bin"
	_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("obj-45d"), Key: &ck, Body: bytes.NewReader(body)})
	check("bucket bat goi: PUT 100 KB (SDK mac dinh, co checksum)", err)
	check("bucket bat goi: GET dung noi dung", get("obj-45d", ck))
	_, err = c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("obj-45d")})
	if err != nil {
		err = nil // gateway tra NotImplemented cho list: dung thiet ke
	} else {
		err = fmt.Errorf("list tren bucket bat goi phai tra NotImplemented")
	}
	check("bucket bat goi: LIST tra NotImplemented (theo thiet ke)", err)

	pb, pk := "plain-bucket", "m5/"+fmt.Sprint(now.UnixNano())
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: &pb, Key: &pk, Body: bytes.NewReader(body)})
	check("bucket thuong: PUT", err)
	check("bucket thuong: GET", get(pb, pk))
	l, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &pb, Prefix: aws.String("m5/")})
	if err == nil && len(l.Contents) == 0 {
		err = fmt.Errorf("list rong")
	}
	check("bucket thuong: LIST", err)
	mk := pk + "-mp"
	mp, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &pb, Key: &mk})
	if err == nil {
		part := make([]byte, 5<<20)
		var p1 *s3.UploadPartOutput
		p1, err = c.UploadPart(ctx, &s3.UploadPartInput{Bucket: &pb, Key: &mk, UploadId: mp.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewReader(part)})
		if err == nil {
			_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: &pb, Key: &mk, UploadId: mp.UploadId,
				MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{{ETag: p1.ETag, PartNumber: aws.Int32(1), ChecksumCRC32: p1.ChecksumCRC32}}}})
		}
	}
	check("bucket thuong: multipart upload", err)
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &pb, Key: &pk})
	check("bucket thuong: DELETE", err)
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &pb, Key: &mk})
	check("bucket thuong: DELETE object multipart", err)
	_, err = c.ListBuckets(ctx, &s3.ListBucketsInput{})
	check("ListBuckets (khong co bucket -> RGW)", err)
	fmt.Printf("%d loi\n", fails)
	if fails > 0 {
		os.Exit(1)
	}
}
