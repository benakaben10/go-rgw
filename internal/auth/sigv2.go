package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Cac sub-resource nam trong chuoi ky SigV2 (theo tai lieu S3 va RGW).
var v2SubResources = map[string]bool{
	"acl": true, "cors": true, "delete": true, "lifecycle": true, "location": true, "logging": true,
	"notification": true, "partNumber": true, "policy": true, "requestPayment": true, "restore": true,
	"tagging": true, "torrent": true, "uploadId": true, "uploads": true, "versionId": true,
	"versioning": true, "versions": true, "website": true, "append": true, "position": true,
	"response-cache-control": true, "response-content-disposition": true, "response-content-encoding": true,
	"response-content-language": true, "response-content-type": true, "response-expires": true,
}

func (v *Verifier) verifyV2Header(ctx context.Context, r *http.Request, authz string) (Result, *Error) {
	ak, sig, ok := strings.Cut(strings.TrimSpace(authz[4:]), ":")
	if !ok || ak == "" || sig == "" {
		return Result{}, errInvalidArg("AWS authorization header is invalid.  Expected AwsAccessKeyId:signature")
	}
	var dateLine string
	var t time.Time
	var err error
	if xd := r.Header.Get("X-Amz-Date"); xd != "" {
		t, err = http.ParseTime(xd) // x-amz-date nam trong amz headers, dong Date de trong
	} else if d := r.Header.Get("Date"); d != "" {
		t, err = http.ParseTime(d)
		dateLine = d
	} else {
		return Result{}, errAccessDenied("AWS authentication requires a valid Date or x-amz-date header")
	}
	if err != nil {
		return Result{}, errAccessDenied("AWS authentication requires a valid Date or x-amz-date header")
	}
	if d := v.now().Sub(t); d > v.skew() || d < -v.skew() {
		return Result{}, errSkewed
	}
	c, e := v.lookup(ctx, ak)
	if e != nil {
		return Result{}, e
	}
	if !hmac.Equal([]byte(signV2(r, c.SecretKey, dateLine)), []byte(sig)) {
		return Result{}, errSigMismatch
	}
	return Result{Kind: V2Header, Credential: c}, nil
}

func (v *Verifier) verifyV2Presigned(ctx context.Context, r *http.Request) (Result, *Error) {
	q := r.URL.Query()
	ak, sig, expRaw := q.Get("AWSAccessKeyId"), q.Get("Signature"), q.Get("Expires")
	if ak == "" || sig == "" || expRaw == "" {
		return Result{}, errAccessDenied("Query-string authentication requires the Signature, Expires and AWSAccessKeyId parameters")
	}
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil {
		return Result{}, errAccessDenied("Invalid date (should be seconds since epoch): " + expRaw)
	}
	if v.now().Unix() > exp {
		return Result{}, errExpired
	}
	c, e := v.lookup(ctx, ak)
	if e != nil {
		return Result{}, e
	}
	if !hmac.Equal([]byte(signV2(r, c.SecretKey, expRaw)), []byte(sig)) {
		return Result{}, errSigMismatch
	}
	return Result{Kind: V2Presigned, Credential: c}, nil
}

// signV2 tinh chu ky SigV2; dateLine la header Date (header auth) hoac Expires (presigned).
func signV2(r *http.Request, secret, dateLine string) string {
	var b strings.Builder
	b.WriteString(r.Method)
	b.WriteByte('\n')
	b.WriteString(r.Header.Get("Content-Md5"))
	b.WriteByte('\n')
	b.WriteString(r.Header.Get("Content-Type"))
	b.WriteByte('\n')
	b.WriteString(dateLine)
	b.WriteByte('\n')
	b.WriteString(canonicalAmzHeadersV2(r.Header))
	b.WriteString(canonicalResourceV2(r))
	m := hmac.New(sha1.New, []byte(secret))
	m.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func canonicalAmzHeadersV2(h http.Header) string {
	var names []string
	vals := map[string]string{}
	for k, vs := range h {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "x-amz-") {
			continue
		}
		parts := make([]string, len(vs))
		for i, v := range vs {
			parts[i] = trimAll(v)
		}
		if _, seen := vals[lk]; !seen {
			names = append(names, lk)
			vals[lk] = strings.Join(parts, ",")
		} else {
			vals[lk] += "," + strings.Join(parts, ",")
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte(':')
		b.WriteString(vals[n])
		b.WriteByte('\n')
	}
	return b.String()
}

// canonicalResourceV2: duong dan kieu path (/bucket/key) dung nhu client gui, cong
// cac sub-resource sap xep theo ten.
func canonicalResourceV2(r *http.Request) string {
	res := rawPath(r)
	if res == "" {
		res = "/"
	}
	if r.URL.RawQuery == "" {
		return res
	}
	type kv struct {
		k, v string
		has  bool
	}
	var subs []kv
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		k, val, has := strings.Cut(part, "=")
		dk, err := url.QueryUnescape(k)
		if err != nil || !v2SubResources[dk] {
			continue
		}
		dv, err := url.QueryUnescape(val)
		if err != nil {
			dv = val
		}
		subs = append(subs, kv{dk, dv, has})
	}
	if len(subs) == 0 {
		return res
	}
	sort.SliceStable(subs, func(i, j int) bool { return subs[i].k < subs[j].k })
	var b strings.Builder
	b.WriteString(res)
	for i, s := range subs {
		if i == 0 {
			b.WriteByte('?')
		} else {
			b.WriteByte('&')
		}
		b.WriteString(s.k)
		if s.has && s.v != "" {
			b.WriteByte('=')
			b.WriteString(s.v)
		}
	}
	return b.String()
}
