package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	v4Algorithm   = "AWS4-HMAC-SHA256"
	amzDateLayout = "20060102T150405Z"
	maxPresignTTL = 7 * 24 * time.Hour
)

type v4Params struct {
	accessKey, date, region, service string
	signedHeaders                    []string
	signature                        string
	amzDate                          time.Time
	amzDateRaw                       string
}

func parseCredentialScope(s string) (ak, date, region, service string, ok bool) {
	p := strings.Split(s, "/")
	if len(p) != 5 || p[4] != "aws4_request" || p[0] == "" {
		return "", "", "", "", false
	}
	return p[0], p[1], p[2], p[3], true
}

func (v *Verifier) verifyV4Header(ctx context.Context, r *http.Request, authz string) (Result, *Error) {
	var p v4Params
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimSpace(authz[len(v4Algorithm):]), ",") {
		part = strings.TrimSpace(part)
		k, val, ok := strings.Cut(part, "=")
		if !ok {
			return Result{}, errHeaderMalform("The authorization header is malformed")
		}
		fields[k] = val
	}
	cred, sh, sig := fields["Credential"], fields["SignedHeaders"], fields["Signature"]
	if cred == "" || sh == "" || sig == "" {
		return Result{}, errHeaderMalform("The authorization header is malformed; missing Credential, SignedHeaders or Signature")
	}
	var ok bool
	if p.accessKey, p.date, p.region, p.service, ok = parseCredentialScope(cred); !ok {
		return Result{}, errHeaderMalform("The authorization header is malformed; the Credential is mal-formed")
	}
	p.signedHeaders, p.signature = strings.Split(sh, ";"), sig

	// Thoi diem: x-amz-date (ISO8601 basic), du phong header Date.
	if raw := r.Header.Get("X-Amz-Date"); raw != "" {
		t, err := time.Parse(amzDateLayout, raw)
		if err != nil {
			return Result{}, errAccessDenied("AWS authentication requires a valid Date or x-amz-date header")
		}
		p.amzDate, p.amzDateRaw = t, raw
	} else if raw := r.Header.Get("Date"); raw != "" {
		t, err := http.ParseTime(raw)
		if err != nil {
			return Result{}, errAccessDenied("AWS authentication requires a valid Date or x-amz-date header")
		}
		p.amzDate, p.amzDateRaw = t.UTC(), t.UTC().Format(amzDateLayout)
	} else {
		return Result{}, errAccessDenied("AWS authentication requires a valid Date or x-amz-date header")
	}
	if d := v.now().Sub(p.amzDate); d > v.skew() || d < -v.skew() {
		return Result{}, errSkewed
	}
	payload := r.Header.Get("X-Amz-Content-Sha256")
	if payload == "" {
		return Result{}, errf(http.StatusBadRequest, "InvalidRequest", "Missing required header for this request: x-amz-content-sha256")
	}
	streaming := ""
	if strings.HasPrefix(payload, "STREAMING-") {
		switch payload {
		case StreamingUnsignedTrailer, StreamingSigned, StreamingSignedTrailer:
			streaming = payload
		default: // SigV4a (ECDSA) chua ho tro
			return Result{}, errf(http.StatusNotImplemented, "NotImplemented", "This aws-chunked payload signing algorithm is not supported")
		}
	} else if payload != UnsignedPayload && !isHex64(payload) {
		return Result{}, errf(http.StatusBadRequest, "InvalidArgument", "x-amz-content-sha256 must be UNSIGNED-PAYLOAD or a valid sha256 value.")
	}
	c, key, e := v.checkV4(ctx, r, p, payload, false)
	if e != nil {
		return Result{}, e
	}
	res := Result{Kind: V4Header, Credential: c, PayloadSHA256: payload}
	if streaming != "" {
		res.PayloadSHA256 = ""
		res.Streaming, res.SeedSig, res.SigningKey = streaming, strings.ToLower(p.signature), key
		res.AmzDate, res.Scope = p.amzDateRaw, p.date+"/"+p.region+"/"+p.service+"/aws4_request"
	}
	return res, nil
}

func (v *Verifier) verifyV4Presigned(ctx context.Context, r *http.Request) (Result, *Error) {
	q := r.URL.Query()
	if q.Get("X-Amz-Algorithm") != v4Algorithm {
		return Result{}, errQueryMalformed("X-Amz-Algorithm only supports \"AWS4-HMAC-SHA256\"")
	}
	var p v4Params
	var ok bool
	if p.accessKey, p.date, p.region, p.service, ok = parseCredentialScope(q.Get("X-Amz-Credential")); !ok {
		return Result{}, errQueryMalformed("Error parsing the X-Amz-Credential parameter")
	}
	t, err := time.Parse(amzDateLayout, q.Get("X-Amz-Date"))
	if err != nil {
		return Result{}, errQueryMalformed("X-Amz-Date must be in the ISO8601 Long Format \"yyyyMMdd'T'HHmmss'Z'\"")
	}
	p.amzDate, p.amzDateRaw = t, q.Get("X-Amz-Date")
	// Giong RGW 19.2.7 (rgw_auth_s3.cc): X-Amz-Expires ngoai [1, 604800] tra AccessDenied.
	exp, err := strconv.ParseInt(q.Get("X-Amz-Expires"), 10, 64)
	if err != nil || exp < 1 || time.Duration(exp)*time.Second > maxPresignTTL {
		return Result{}, errAccessDenied("Access Denied")
	}
	if p.signature = q.Get("X-Amz-Signature"); p.signature == "" || q.Get("X-Amz-SignedHeaders") == "" {
		return Result{}, errQueryMalformed("Query-string authentication version 4 requires the X-Amz-Algorithm, X-Amz-Credential, X-Amz-Signature, X-Amz-Date, X-Amz-SignedHeaders, and X-Amz-Expires parameters.")
	}
	p.signedHeaders = strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
	now := v.now()
	if !now.Before(p.amzDate.Add(time.Duration(exp) * time.Second)) { // RGW: now >= ky + exp
		return Result{}, errExpired
	}
	if p.amzDate.Sub(now) > v.skew() {
		return Result{}, errAccessDenied("Request is not valid yet")
	}
	payload := q.Get("X-Amz-Content-Sha256")
	if payload == "" {
		payload = UnsignedPayload
	}
	c, _, e := v.checkV4(ctx, r, p, payload, true)
	if e != nil {
		return Result{}, e
	}
	return Result{Kind: V4Presigned, Credential: c, PayloadSHA256: payload}, nil
}

func (v *Verifier) checkV4(ctx context.Context, r *http.Request, p v4Params, payload string, presigned bool) (Credential, []byte, *Error) {
	if p.date != p.amzDateRaw[:8] {
		return Credential{}, nil, errHeaderMalform("Invalid credential date. Date is not the same as X-Amz-Date.")
	}
	if p.service != "s3" {
		return Credential{}, nil, errHeaderMalform("The authorization header is malformed; incorrect service \"" + p.service + "\". This endpoint belongs to \"s3\".")
	}
	hasHost := false
	for _, h := range p.signedHeaders {
		if h == "host" {
			hasHost = true
		}
	}
	if !hasHost {
		return Credential{}, nil, errAccessDenied("Host header must be signed")
	}
	c, e := v.lookup(ctx, p.accessKey)
	if e != nil {
		return Credential{}, nil, e
	}
	creq := canonicalRequestV4(r, p.signedHeaders, payload, presigned)
	scope := p.date + "/" + p.region + "/" + p.service + "/aws4_request"
	sum := sha256.Sum256([]byte(creq))
	sts := v4Algorithm + "\n" + p.amzDateRaw + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := hmacSHA256([]byte("AWS4"+c.SecretKey), p.date)
	key = hmacSHA256(key, p.region)
	key = hmacSHA256(key, p.service)
	key = hmacSHA256(key, "aws4_request")
	want := hex.EncodeToString(hmacSHA256(key, sts))
	if !hmac.Equal([]byte(want), []byte(strings.ToLower(p.signature))) {
		return Credential{}, nil, errSigMismatch
	}
	return c, key, nil
}

func canonicalRequestV4(r *http.Request, signed []string, payload string, presigned bool) string {
	var b strings.Builder
	b.WriteString(r.Method)
	b.WriteByte('\n')
	b.WriteString(canonicalURI(r))
	b.WriteByte('\n')
	b.WriteString(canonicalQueryV4(r.URL.RawQuery, presigned))
	b.WriteByte('\n')
	for _, h := range signed {
		b.WriteString(h)
		b.WriteByte(':')
		b.WriteString(headerValue(r, h))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(strings.Join(signed, ";"))
	b.WriteByte('\n')
	b.WriteString(payload)
	return b.String()
}

// canonicalURI: giai ma duong dan roi ma hoa lai theo quy tac URI-encode cua AWS, giu "/".
// S3 khong chuan hoa "." / ".." va khong ma hoa hai lan.
func canonicalURI(r *http.Request) string {
	raw := rawPath(r)
	dec, err := url.PathUnescape(raw)
	if err != nil {
		dec = raw
	}
	if dec == "" {
		return "/"
	}
	return uriEncode(dec, false)
}

// rawPath tra phan duong dan dung nhu client gui (chua giai ma).
func rawPath(r *http.Request) string {
	if r.RequestURI != "" && !strings.HasPrefix(r.RequestURI, "http") {
		p, _, _ := strings.Cut(r.RequestURI, "?")
		return p
	}
	return r.URL.EscapedPath()
}

func canonicalQueryV4(raw string, presigned bool) string {
	if raw == "" {
		return ""
	}
	type kv struct{ k, v string }
	var pairs []kv
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, val, _ := strings.Cut(part, "=")
		dk, err := url.QueryUnescape(k)
		if err != nil {
			dk = k
		}
		if presigned && dk == "X-Amz-Signature" {
			continue
		}
		dv, err := url.QueryUnescape(val)
		if err != nil {
			dv = val
		}
		pairs = append(pairs, kv{uriEncode(dk, true), uriEncode(dv, true)})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}

// headerValue tra gia tri chuan hoa cua header da ky: gop nhieu gia tri bang ",",
// bo khoang trang dau cuoi, rut gon chuoi khoang trang lien tiep.
func headerValue(r *http.Request, name string) string {
	switch name {
	case "host":
		return r.Host
	case "content-length":
		if vs := r.Header.Values("Content-Length"); len(vs) > 0 {
			return trimAll(vs[0])
		}
		if r.ContentLength >= 0 {
			return strconv.FormatInt(r.ContentLength, 10)
		}
		return ""
	case "transfer-encoding":
		return strings.Join(r.TransferEncoding, ",")
	}
	vs := r.Header.Values(name)
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = trimAll(v)
	}
	return strings.Join(out, ",")
}

func trimAll(s string) string { return strings.Join(strings.Fields(s), " ") }

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// uriEncode ma hoa theo quy tac SigV4: giu A-Z a-z 0-9 - . _ ~, con lai %XX viet hoa.
func uriEncode(s string, encodeSlash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' || (c == '/' && !encodeSlash) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexd[c>>4])
		b.WriteByte(hexd[c&15])
	}
	return b.String()
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func hexEqual(h string, sum []byte) bool {
	want := hex.EncodeToString(sum)
	return hmac.Equal([]byte(want), []byte(strings.ToLower(h)))
}
