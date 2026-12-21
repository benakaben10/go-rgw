// devseed tao bucket source tren RGW cua cum dev (chu bucket: obj-owner). Chi dung cho dev.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

func main() {
	endpoint := os.Getenv("RGW_ENDPOINT")
	c := s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint), UsePathStyle: true, Region: "default",
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "DEVCAMOWNER000000001", SecretAccessKey: "devcamownersecret00000000000000000000001"}, nil
		}),
	})
	// rgw-ec, rgw-r3: bucket RGW thuan de benchmark so sanh (du lieu EC 4+2 / replica 3 tren hdd).
	placement := map[string]string{"rgw-r3": "default:rep3", "rgw-lc-r3": "default:rep3", "rgw-mix-r3": "default:rep3", "obj-45d-r3": "default:rep3", "obj-45d-r3s": "default:rep3", "obj-big-r3": "default:rep3", "rgw-big-r3": "default:rep3", "rgw-lcbig-r3": "default:rep3",
		// object 200-267 KB / 5 s / 30 s tren replica 3 (bench/run-prodlike-objects.sh)
		"obj-w2-r3": "default:rep3", "obj-w5-r3": "default:rep3", "obj-w30-r3": "default:rep3", "obj-w30-r3b64": "default:rep3", "obj-w2-ssd": "default:rep3", "obj-w5-ssd": "default:rep3", "obj-w30-ssd": "default:rep3", "rgw-obj-w2-r3": "default:rep3", "rgw-obj-w5-r3": "default:rep3", "rgw-obj-w30-r3": "default:rep3",
		// vong 3: du lieu het han cua L1/L2 (bench/run-r3.sh), cung placement replica 3
		"rgw-lcx-2s-r3": "default:rep3", "rgw-lcx-5s-r3": "default:rep3", "rgw-lcx-30s-r3": "default:rep3"}
	for _, b := range []string{"obj-45d", "obj-7d", "obj-45d-r3", "obj-45d-trust", "obj-45d-r3s", "obj-45d-s", "obj-45d-b", "rgw-ec-b", "obj-45d-su", "plain-bucket", "rgw-ec", "rgw-r3", "rgw-lc-ec", "rgw-lc-r3", "rgw-mix-ec", "rgw-mix-r3", "obj-big-su", "obj-big-r3", "rgw-big-ec", "rgw-big-r3", "rgw-lcbig-r3", "rgw-ec-s11",
		"obj-w2-r3", "obj-w5-r3", "obj-w30-r3", "obj-w30-r3b64", "obj-w2-ssd", "obj-w5-ssd", "obj-w30-ssd", "rgw-obj-w2-r3", "rgw-obj-w5-r3", "rgw-obj-w30-r3", "rgw-lcx-2s-r3", "rgw-lcx-5s-r3", "rgw-lcx-30s-r3"} {
		in := &s3.CreateBucketInput{Bucket: aws.String(b)}
		if p, ok := placement[b]; ok {
			in.CreateBucketConfiguration = &types.CreateBucketConfiguration{LocationConstraint: types.BucketLocationConstraint(p)}
		}
		_, err := c.CreateBucket(context.Background(), in)
		var ae smithy.APIError
		if errors.As(err, &ae) && (ae.ErrorCode() == "BucketAlreadyOwnedByYou" || ae.ErrorCode() == "BucketAlreadyExists") {
			err = nil
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "tao bucket %s: %v\n", b, err)
			os.Exit(1)
		}
		fmt.Println("bucket san sang:", b)
	}
}
