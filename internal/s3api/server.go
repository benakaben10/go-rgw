// Package s3api nhan request S3 kieu path (/bucket/key) cho cac bucket camera:
// PUT, GET (co Range), HEAD; moi thao tac khac tra loi S3 chuan dang XML.
package s3api

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"packgw/internal/auth"
	"packgw/internal/config"
	"packgw/internal/keyparse"
)

// Duong dan noi bo cua gateway; ten bucket S3 khong chua "_" nen khong trung bucket.
const (
	HealthPath  = "/_packgw/health"
	MetricsPath = "/_packgw/metrics"
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// Cac query param duoc phep tren GET/HEAD/PUT object; con lai coi la sub-resource chua ho tro.
var allowedQuery = map[string]bool{
	"x-id":                  true, // AWS SDK them vao, vi du x-id=GetObject
	"response-content-type": true, "response-content-disposition": true, "response-content-encoding": true,
	"response-content-language": true, "response-cache-control": true, "response-expires": true,
	"X-Amz-Algorithm": true, "X-Amz-Credential": true, "X-Amz-Date": true, "X-Amz-Expires": true,
	"X-Amz-SignedHeaders": true, "X-Amz-Signature": true, "X-Amz-Content-Sha256": true, "X-Amz-Security-Token": true,
	"AWSAccessKeyId": true, "Expires": true, "Signature": true,
}

// Server la handler HTTP cua gateway.
type Server struct {
	Buckets  *config.Buckets
	Verifier *auth.Verifier
	Owners   auth.OwnerStore
	Backend  Backend
	// RGW nhan nguyen ven cac request co ngay trong key truoc moc chuyen doi.
	RGW           http.Handler
	MaxObjectSize int64
	// MaxInflightBytes gioi han tong bo nho dem body PUT (0: maxInflightPuts*MaxObjectSize).
	MaxInflightBytes int64
	Health           func(context.Context) error
	Log              *slog.Logger
	Registry         *prometheus.Registry

	putSlots chan struct{}
	bufs     putBuffers
	reqs     *prometheus.CounterVec
	lat      *prometheus.HistogramVec
	once     sync.Once
}

// Init chuan bi Server; maxInflightPuts gioi han so PUT dong thoi, MaxInflightBytes gioi han bo nho dem.
// Bo dem cap theo Content-Length (lop kich thuoc), nen clip nho khong chiem MaxObjectSize.
func (s *Server) Init(maxInflightPuts int) {
	s.putSlots = make(chan struct{}, maxInflightPuts)
	budget := s.MaxInflightBytes
	if budget <= 0 {
		budget = int64(maxInflightPuts) * s.MaxObjectSize
	}
	s.bufs.init(s.MaxObjectSize, budget)
	s.reqs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "packgw_requests_total", Help: "So request theo thao tac va ma HTTP.",
	}, []string{"op", "code"})
	s.lat = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "packgw_request_seconds", Help: "Thoi gian xu ly request.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 14),
	}, []string{"op"})
	if s.Registry != nil {
		s.Registry.MustRegister(s.reqs, s.lat)
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func newRequestID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case HealthPath:
		s.serveHealth(rw, r)
		return
	case MetricsPath:
		if s.Registry != nil {
			promhttp.HandlerFor(s.Registry, promhttp.HandlerOpts{}).ServeHTTP(rw, r)
			return
		}
	}
	start := time.Now()
	reqID := newRequestID()
	w := &statusWriter{ResponseWriter: rw}
	w.Header().Set("x-amz-request-id", reqID)
	op := s.route(w, r, reqID)
	if w.code == 0 {
		w.code = http.StatusOK
	}
	s.reqs.WithLabelValues(op, strconv.Itoa(w.code)).Inc()
	s.lat.WithLabelValues(op).Observe(time.Since(start).Seconds())
	s.Log.Debug("request", "id", reqID, "op", op, "method", r.Method, "path", r.URL.Path, "code", w.code, "dur", time.Since(start))
}

func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if s.Health != nil {
		if err := s.Health(ctx); err != nil {
			http.Error(w, "rados unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	w.Write([]byte("ok\n"))
}

// route tach bucket/key va chon thao tac; tra ten thao tac cho metrics.
func (s *Server) route(w http.ResponseWriter, r *http.Request, reqID string) string {
	p := strings.TrimPrefix(r.URL.Path, "/")
	bucketName, key, _ := strings.Cut(p, "/")
	b := s.Buckets.Get(bucketName)
	if b == nil {
		writeError(w, r, reqID, errNoSuchBucket)
		return "unknown_bucket"
	}
	if key == "" { // thao tac cap bucket (list, ACL, ...) chua ho tro
		writeError(w, r, reqID, errNotImplemented)
		return "bucket_op"
	}
	for q := range r.URL.Query() {
		if !allowedQuery[q] {
			writeError(w, r, reqID, errNotImplemented)
			return "subresource"
		}
	}
	k, perr := b.Pattern.Parse(key)

	// Du lieu truoc moc chuyen doi T nam o RGW: chuyen tiep nguyen ven, RGW tu xac thuc.
	// Key khong khop mau chi co the do RGW ghi truoc T, nen cung chuyen tiep khi da co moc T.
	if s.RGW != nil && !b.Cutover.IsZero() && (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPut) {
		if (perr == nil && b.BeforeCutover(k.Time)) || (perr != nil && r.Method != http.MethodPut) {
			s.RGW.ServeHTTP(w, r)
			return "proxy_rgw"
		}
	}

	switch r.Method {
	case http.MethodPut:
		s.put(w, r, reqID, b, k, perr)
		return "put"
	case http.MethodGet, http.MethodHead:
		s.get(w, r, reqID, b, k, perr)
		return strings.ToLower(r.Method)
	case http.MethodDelete:
		if _, e := s.authenticate(r, b); e != nil {
			writeAuthError(w, r, reqID, e)
			return "delete"
		}
		writeError(w, r, reqID, errDeleteDenied)
		return "delete"
	case http.MethodPost:
		writeError(w, r, reqID, errNotImplemented)
		return "post"
	}
	writeError(w, r, reqID, errMethodNotAllow)
	return "other"
}

func writeAuthError(w http.ResponseWriter, r *http.Request, reqID string, e *auth.Error) {
	writeError(w, r, reqID, apiError{Status: e.Status, Code: e.Code, Message: e.Message})
}

func (s *Server) authenticate(r *http.Request, b *config.Bucket) (auth.Result, *auth.Error) {
	res, e := s.Verifier.Verify(r.Context(), r)
	if e != nil {
		return res, e
	}
	return res, auth.Authorize(r.Context(), s.Owners, res, b.Name)
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, reqID string, b *config.Bucket, k keyparse.Key, perr error) {
	res, e := s.authenticate(r, b)
	if e != nil {
		writeAuthError(w, r, reqID, e)
		return
	}
	if r.Header.Get("X-Amz-Copy-Source") != "" {
		writeError(w, r, reqID, errNotImplemented)
		return
	}
	size := r.ContentLength
	if res.Streaming != "" { // aws-chunked: do dai that nam o x-amz-decoded-content-length
		d, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
		if err != nil || d < 0 {
			writeError(w, r, reqID, errMissingLength)
			return
		}
		size = d
	}
	if size < 0 {
		writeError(w, r, reqID, errMissingLength)
		return
	}
	if size > s.MaxObjectSize {
		writeError(w, r, reqID, errTooLarge)
		return
	}
	if perr != nil {
		writeError(w, r, reqID, errKeyPattern)
		return
	}
	var wantMD5 []byte
	if h := r.Header.Get("Content-Md5"); h != "" {
		d, err := base64.StdEncoding.DecodeString(h)
		if err != nil || len(d) != md5.Size {
			writeError(w, r, reqID, errInvalidDigest)
			return
		}
		wantMD5 = d
	}
	select { // gioi han so PUT dong thoi
	case s.putSlots <- struct{}{}:
		defer func() { <-s.putSlots }()
	default:
		writeError(w, r, reqID, errSlowDown)
		return
	}
	bp, class, ok := s.bufs.get(size) // gioi han bo nho: tinh theo lop kich thuoc cua body
	if !ok {
		writeError(w, r, reqID, errSlowDown)
		return
	}
	defer s.bufs.put(bp, class)
	buf := (*bp)[:size]
	var checksum auth.Checksum
	var hasChecksum bool
	if res.Streaming != "" {
		cs, e := auth.DecodeChunked(r.Body, buf, res)
		if e != nil {
			writeAuthError(w, r, reqID, e)
			return
		}
		checksum, hasChecksum = cs, cs.Name != ""
	} else if _, err := io.ReadFull(r.Body, buf); err != nil {
		writeError(w, r, reqID, errIncompleteBody)
		return
	}
	if !hasChecksum {
		checksum, hasChecksum = auth.HeaderChecksum(r)
	}
	if hasChecksum {
		if e := auth.VerifyChecksum(checksum, buf); e != nil {
			writeAuthError(w, r, reqID, e)
			return
		}
	}
	if res.PayloadSHA256 != "" && res.PayloadSHA256 != auth.UnsignedPayload {
		sum := sha256.Sum256(buf)
		if e := res.CheckPayload(sum[:]); e != nil {
			writeAuthError(w, r, reqID, e)
			return
		}
	}
	obj := PutObject{
		Body: buf, MD5: md5.Sum(buf), CRC32C: crc32.Checksum(buf, crcTable),
		ContentType: r.Header.Get("Content-Type"), ModTime: time.Now().UTC(),
	}
	if wantMD5 != nil && string(wantMD5) != string(obj.MD5[:]) {
		writeError(w, r, reqID, errBadDigest)
		return
	}
	err := s.Backend.Put(r.Context(), b, k, obj)
	switch {
	case err == nil:
	case errors.Is(err, ErrPreconditionFailed):
		writeError(w, r, reqID, errPrecondition)
		return
	case errors.Is(err, ErrBusy):
		writeError(w, r, reqID, errSlowDown)
		return
	case errors.Is(err, ErrInvalidKeyDate):
		writeError(w, r, reqID, apiError{http.StatusBadRequest, "InvalidArgument", "The date in the object key is more than one day away from the current date."})
		return
	default:
		s.Log.Error("put that bai", "id", reqID, "bucket", b.Name, "err", err)
		writeError(w, r, reqID, errInternal)
		return
	}
	w.Header().Set("ETag", `"`+hex.EncodeToString(obj.MD5[:])+`"`)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, reqID string, b *config.Bucket, k keyparse.Key, perr error) {
	if _, e := s.authenticate(r, b); e != nil {
		writeAuthError(w, r, reqID, e)
		return
	}
	if perr != nil {
		writeError(w, r, reqID, errNoSuchKey)
		return
	}
	info, err := s.Backend.Stat(r.Context(), b, k)
	if err != nil {
		if errors.Is(err, ErrNoSuchKey) {
			writeError(w, r, reqID, errNoSuchKey)
		} else {
			s.Log.Error("stat that bai", "id", reqID, "err", err)
			writeError(w, r, reqID, errInternal)
		}
		return
	}
	etag := `"` + hex.EncodeToString(info.MD5[:]) + `"`
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Last-Modified", info.ModTime.UTC().Format(http.TimeFormat))
	h.Set("Accept-Ranges", "bytes")
	ct := info.ContentType
	if ct == "" {
		ct = "binary/octet-stream"
	}
	h.Set("Content-Type", ct)
	applyResponseOverrides(h, r.URL.Query())
	if code := checkPreconditions(r, etag, info.ModTime); code != 0 {
		if code == http.StatusPreconditionFailed {
			writeError(w, r, reqID, apiError{http.StatusPreconditionFailed, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold"})
			return
		}
		h.Del("Content-Type")
		w.WriteHeader(code)
		return
	}
	off, n, partial, ok := parseRange(r.Header.Get("Range"), info.Size)
	if !ok {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(info.Size, 10))
		writeError(w, r, reqID, errInvalidRange)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	status := http.StatusOK
	if partial {
		h.Set("Content-Range", "bytes "+strconv.FormatInt(off, 10)+"-"+strconv.FormatInt(off+n-1, 10)+"/"+strconv.FormatInt(info.Size, 10))
		status = http.StatusPartialContent
	}
	if r.Method == http.MethodHead { // HEAD dung o entry index, khong doc blob
		w.WriteHeader(status)
		return
	}
	data, err := s.Backend.ReadRange(r.Context(), b, info, off, n)
	if err != nil {
		s.Log.Error("doc blob that bai", "id", reqID, "err", err)
		h.Del("Content-Length")
		h.Del("Content-Range")
		writeError(w, r, reqID, errInternal)
		return
	}
	w.WriteHeader(status)
	w.Write(data)
}

func applyResponseOverrides(h http.Header, q url.Values) {
	for p, hdr := range map[string]string{
		"response-content-type": "Content-Type", "response-content-disposition": "Content-Disposition",
		"response-content-encoding": "Content-Encoding", "response-content-language": "Content-Language",
		"response-cache-control": "Cache-Control", "response-expires": "Expires",
	} {
		if v := q.Get(p); v != "" {
			h.Set(hdr, v)
		}
	}
}

// checkPreconditions tra 0 neu tiep tuc, 304 hoac 412 neu dieu kien khong thoa.
func checkPreconditions(r *http.Request, etag string, mtime time.Time) int {
	match := func(list string) bool {
		for _, t := range strings.Split(list, ",") {
			t = strings.TrimSpace(t)
			if t == "*" || t == etag || `"`+t+`"` == etag {
				return true
			}
		}
		return false
	}
	mtime = mtime.Truncate(time.Second)
	if v := r.Header.Get("If-Match"); v != "" && !match(v) {
		return http.StatusPreconditionFailed
	}
	if v := r.Header.Get("If-Unmodified-Since"); v != "" && r.Header.Get("If-Match") == "" {
		if t, err := http.ParseTime(v); err == nil && mtime.After(t) {
			return http.StatusPreconditionFailed
		}
	}
	if v := r.Header.Get("If-None-Match"); v != "" {
		if match(v) {
			return http.StatusNotModified
		}
	} else if v := r.Header.Get("If-Modified-Since"); v != "" {
		if t, err := http.ParseTime(v); err == nil && !mtime.After(t) {
			return http.StatusNotModified
		}
	}
	return 0
}

// parseRange xu ly mot khoang "bytes=a-b", "bytes=a-", "bytes=-n". Header sai cu phap
// hoac nhieu khoang thi bo qua (tra ca object) nhu S3; khoang ngoai object thi ok=false.
func parseRange(h string, size int64) (off, n int64, partial, ok bool) {
	full := func() (int64, int64, bool, bool) { return 0, size, false, true }
	if h == "" || !strings.HasPrefix(h, "bytes=") || strings.Contains(h, ",") {
		return full()
	}
	a, b, found := strings.Cut(strings.TrimSpace(h[len("bytes="):]), "-")
	if !found {
		return full()
	}
	if a == "" { // n byte cuoi
		last, err := strconv.ParseInt(b, 10, 64)
		if err != nil || last < 0 {
			return full()
		}
		if last == 0 || size == 0 {
			return 0, 0, false, false
		}
		if last > size {
			last = size
		}
		return size - last, last, true, true
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 {
		return full()
	}
	end := size - 1
	if b != "" {
		if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
			return full()
		}
	}
	if start >= size {
		return 0, 0, false, false
	}
	if end >= size {
		end = size - 1
	}
	return start, end - start + 1, true, true
}
