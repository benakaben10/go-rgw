// Package auth kiem chu ky S3 (SigV4/SigV2, header va presigned) bang secret key cua RGW,
// va phan quyen theo chu bucket.
package auth

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Credential la mot access key cua RGW va user so huu no.
type Credential struct {
	AccessKey string
	SecretKey string
	UserID    string
}

// CredentialStore tra secret key theo access key.
type CredentialStore interface {
	LookupKey(ctx context.Context, accessKey string) (Credential, error)
}

// OwnerStore tra user so huu bucket.
type OwnerStore interface {
	BucketOwner(ctx context.Context, bucket string) (string, error)
}

var (
	ErrNoSuchKey    = errors.New("auth: access key khong ton tai")
	ErrNoSuchBucket = errors.New("auth: bucket khong ton tai")
)

// Error la loi xac thuc da gan ma loi S3.
type Error struct {
	Code    string
	Message string
	Status  int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(status int, code, msg string) *Error {
	return &Error{Code: code, Message: msg, Status: status}
}

var (
	errAccessDenied   = func(m string) *Error { return errf(http.StatusForbidden, "AccessDenied", m) }
	errSigMismatch    = errf(http.StatusForbidden, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.")
	errInvalidKey     = errf(http.StatusForbidden, "InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records.")
	errSkewed         = errf(http.StatusForbidden, "RequestTimeTooSkewed", "The difference between the request time and the current time is too large.")
	errExpired        = errAccessDenied("Request has expired")
	errHeaderMalform  = func(m string) *Error { return errf(http.StatusBadRequest, "AuthorizationHeaderMalformed", m) }
	errQueryMalformed = func(m string) *Error { return errf(http.StatusBadRequest, "AuthorizationQueryParametersError", m) }
	errInvalidArg     = func(m string) *Error { return errf(http.StatusBadRequest, "InvalidArgument", m) }
)

// Kind la dang xac thuc cua request.
type Kind int

const (
	Anonymous Kind = iota
	V4Header
	V4Presigned
	V2Header
	V2Presigned
)

func (k Kind) String() string {
	return [...]string{"anonymous", "v4-header", "v4-presigned", "v2-header", "v2-presigned"}[k]
}

// UnsignedPayload la gia tri x-amz-content-sha256 khi client khong ky noi dung.
const UnsignedPayload = "UNSIGNED-PAYLOAD"

// Result la ket qua kiem chu ky.
type Result struct {
	Kind       Kind
	Credential Credential
	// PayloadSHA256 la hash hex ma client khai trong x-amz-content-sha256 (chi SigV4 header);
	// rong hoac UNSIGNED-PAYLOAD nghia la khong can doi chieu body.
	PayloadSHA256 string
	// Streaming khac rong khi body la aws-chunked (gia tri x-amz-content-sha256 dang STREAMING-*).
	// Cac truong duoi day can de kiem chu ky tung chunk va trailer.
	Streaming  string
	SeedSig    string // chu ky cua request, la "chu ky truoc" cua chunk dau
	SigningKey []byte
	AmzDate    string // yyyymmddThhmmssZ
	Scope      string // date/region/s3/aws4_request
}

// Verifier kiem chu ky cua request.
type Verifier struct {
	Creds CredentialStore
	// Skew la do lech dong ho cho phep voi chu ky trong header (mac dinh 15 phut).
	Skew time.Duration
	// Now cho phep test co dinh thoi gian.
	Now func() time.Time
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *Verifier) skew() time.Duration {
	if v.Skew > 0 {
		return v.Skew
	}
	return 15 * time.Minute
}

// Verify xac dinh dang xac thuc va kiem chu ky. Request khong mang chu ky tra Kind=Anonymous.
// Voi SigV4 header co hash payload, s3api phai goi CheckPayload sau khi doc body.
func (v *Verifier) Verify(ctx context.Context, r *http.Request) (Result, *Error) {
	q := r.URL.Query()
	authz := r.Header.Get("Authorization")
	isV4q := q.Has("X-Amz-Algorithm") || q.Has("X-Amz-Credential") || q.Has("X-Amz-Signature")
	isV2q := q.Has("AWSAccessKeyId") || (q.Has("Signature") && q.Has("Expires"))
	n := 0
	for _, b := range []bool{authz != "", isV4q, isV2q} {
		if b {
			n++
		}
	}
	if n > 1 {
		return Result{}, errInvalidArg("Only one auth mechanism allowed; only the X-Amz-Algorithm query parameter, Signature query string parameter or the Authorization header should be specified")
	}
	switch {
	case authz != "":
		switch {
		case len(authz) > len(v4Algorithm) && authz[:len(v4Algorithm)+1] == v4Algorithm+" ":
			return v.verifyV4Header(ctx, r, authz)
		case len(authz) > 4 && authz[:4] == "AWS ":
			return v.verifyV2Header(ctx, r, authz)
		default:
			return Result{}, errInvalidArg("Unsupported Authorization Type")
		}
	case isV4q:
		return v.verifyV4Presigned(ctx, r)
	case isV2q:
		return v.verifyV2Presigned(ctx, r)
	}
	return Result{Kind: Anonymous}, nil
}

func (v *Verifier) lookup(ctx context.Context, ak string) (Credential, *Error) {
	c, err := v.Creds.LookupKey(ctx, ak)
	if errors.Is(err, ErrNoSuchKey) {
		return Credential{}, errInvalidKey
	}
	if err != nil {
		return Credential{}, errf(http.StatusServiceUnavailable, "ServiceUnavailable", "credential lookup failed")
	}
	return c, nil
}

// CheckPayload doi chieu sha256 cua body voi gia tri client da ky.
func (res Result) CheckPayload(sum []byte) *Error {
	h := res.PayloadSHA256
	if h == "" || h == UnsignedPayload {
		return nil
	}
	if !hexEqual(h, sum) {
		return errf(http.StatusBadRequest, "XAmzContentSHA256Mismatch", "The provided 'x-amz-content-sha256' header does not match what was computed.")
	}
	return nil
}

// Authorize kiem user da ky la chu bucket. Request an danh bi tu choi.
func Authorize(ctx context.Context, owners OwnerStore, res Result, bucket string) *Error {
	if res.Kind == Anonymous {
		return errAccessDenied("Access Denied")
	}
	owner, err := owners.BucketOwner(ctx, bucket)
	if errors.Is(err, ErrNoSuchBucket) {
		return errf(http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
	}
	if err != nil {
		return errf(http.StatusServiceUnavailable, "ServiceUnavailable", "bucket owner lookup failed")
	}
	if owner != res.Credential.UserID {
		return errAccessDenied("Access Denied")
	}
	return nil
}
