package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ceph/go-ceph/rgw/admin"
)

// RGWAdmin tra key va chu bucket qua admin API cua RGW. Tai khoan dung o day chi can
// cap users=read va buckets=read.
type RGWAdmin struct {
	api *admin.API
}

func NewRGWAdmin(endpoint, accessKey, secretKey string, timeout time.Duration) (*RGWAdmin, error) {
	api, err := admin.New(endpoint, accessKey, secretKey, &http.Client{Timeout: timeout})
	if err != nil {
		return nil, fmt.Errorf("rgw admin: %w", err)
	}
	return &RGWAdmin{api: api}, nil
}

func (a *RGWAdmin) LookupKey(ctx context.Context, ak string) (Credential, error) {
	u, err := a.api.GetUser(ctx, admin.User{Keys: []admin.UserKeySpec{{AccessKey: ak}}})
	if err != nil {
		// RGW 19.2.7 tra InvalidArgument cho access key khong ton tai (da kiem tren cum dev).
		if errors.Is(err, admin.ErrNoSuchUser) || errors.Is(err, admin.ErrInvalidAccessKey) ||
			errors.Is(err, admin.ErrNoSuchKey) || errors.Is(err, admin.ErrInvalidArgument) {
			return Credential{}, ErrNoSuchKey
		}
		return Credential{}, err
	}
	for _, k := range u.Keys {
		if k.AccessKey == ak {
			return Credential{AccessKey: ak, SecretKey: k.SecretKey, UserID: u.ID}, nil
		}
	}
	return Credential{}, ErrNoSuchKey
}

func (a *RGWAdmin) BucketOwner(ctx context.Context, bucket string) (string, error) {
	b, err := a.api.GetBucketInfo(ctx, admin.Bucket{Bucket: bucket})
	if err != nil {
		if errors.Is(err, admin.ErrNoSuchBucket) {
			return "", ErrNoSuchBucket
		}
		return "", err
	}
	return b.Owner, nil
}
