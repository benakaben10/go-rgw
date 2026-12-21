package packstore

import (
	"context"
	"crypto/md5"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/keyparse"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

// fakeIdx: omap trong bo nho co phien ban, va cac diem tiem loi.
type fakeIdx struct {
	mu         sync.Mutex
	objs       map[string]map[string][]byte
	ver        map[string]uint64
	gets       int
	sets       int
	getErr     error
	getDelay   time.Duration
	conflicts  int    // so lan OmapSetIf dau tien tra ErrConflict
	onConflict func() // goi truoc khi tra xung dot (de chen ghi khac)
}

func newFakeIdx() *fakeIdx {
	return &fakeIdx{objs: map[string]map[string][]byte{}, ver: map[string]uint64{}}
}

func (f *fakeIdx) put(oid string, pairs map[string][]byte) {
	m := f.objs[oid]
	if m == nil {
		m = map[string][]byte{}
		f.objs[oid] = m
	}
	for k, v := range pairs {
		m[k] = v
	}
	f.ver[oid]++
}

func (f *fakeIdx) OmapSet(_ context.Context, oid string, pairs map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets++
	f.put(oid, pairs)
	return nil
}

func (f *fakeIdx) OmapGet(ctx context.Context, oid string, keys []string) (radosx.Versioned, error) {
	f.mu.Lock()
	f.gets++
	d, ge := f.getDelay, f.getErr
	f.mu.Unlock()
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return radosx.Versioned{}, ctx.Err()
		}
	}
	if ge != nil {
		return radosx.Versioned{}, ge
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := radosx.Versioned{Values: map[string][]byte{}, Version: f.ver[oid], Exists: f.ver[oid] > 0}
	for _, k := range keys {
		if v, ok := f.objs[oid][k]; ok {
			out.Values[k] = v
		}
	}
	return out, nil
}

func (f *fakeIdx) OmapSetIf(_ context.Context, oid string, base radosx.Versioned, pairs map[string][]byte) error {
	f.mu.Lock()
	if f.conflicts > 0 {
		f.conflicts--
		cb := f.onConflict
		f.mu.Unlock()
		if cb != nil {
			cb()
		}
		return radosx.ErrConflict
	}
	defer f.mu.Unlock()
	if f.ver[oid] != base.Version {
		return radosx.ErrConflict
	}
	f.sets++
	f.put(oid, pairs)
	return nil
}

type memAppender struct {
	mu      sync.Mutex
	appends int
	err     error
}

func (a *memAppender) Append(_ context.Context, _ string, _ []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.appends++
	return a.err
}

type nopSeq struct{}

func (nopSeq) RecordSeq(context.Context, string, string, string, uint32, uint64) error { return nil }

type rig struct {
	s   *Store
	fi  *fakeIdx
	app *memAppender
	m   *blob.Manager
	b   *config.Bucket
	key keyparse.Key
}

func newRig(t *testing.T, dedupe string) *rig {
	t.Helper()
	p, err := keyparse.Compile("{source}/{yyyymmddhhmmss}/{rest}")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	k, err := p.Parse("src1/20261212100000/a.bin")
	if err != nil {
		t.Fatal(err)
	}
	m := &blob.Manager{Instance: "gw1", Seqs: nopSeq{}, Params: blob.Params{BatchWait: time.Millisecond, BatchBytes: 1 << 20, MaxBlob: 1 << 20, Lanes: 1}}
	t.Cleanup(func() { m.Close() })
	return &rig{
		s:   &Store{Instance: "gw1", Now: func() time.Time { return now }},
		fi:  newFakeIdx(),
		app: &memAppender{},
		m:   m,
		b:   &config.Bucket{Name: "bk", Window: "day", Dedupe: dedupe},
		key: k,
	}
}

func (r *rig) put(ctx context.Context, body string) error {
	obj := s3api.PutObject{Body: []byte(body), MD5: md5.Sum([]byte(body)), CRC32C: 1, ModTime: r.s.now()}
	return r.s.put(ctx, r.fi, r.m, r.app, 0, r.b, r.key, obj, r.s.now())
}

func (r *rig) entryMD5(t *testing.T) [16]byte {
	t.Helper()
	raw := r.fi.objs[index.ObjectName("bk", r.key.Day(), r.key.Source)][r.key.Suffix()]
	if raw == nil {
		t.Fatal("khong co entry index")
	}
	e, err := index.Unmarshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return e.MD5
}

func TestPutNew(t *testing.T) {
	r := newRig(t, "check")
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if r.entryMD5(t) != md5.Sum([]byte("hello")) || r.app.appends != 1 {
		t.Fatalf("appends=%d", r.app.appends)
	}
	if r.fi.gets != 1 { // doc song song, khong doc lai
		t.Fatalf("gets=%d, muon 1", r.fi.gets)
	}
	st := r.m.Stats()
	if st.IndexGetCount.Load() != 1 || st.IndexSetCount.Load() != 1 || st.RegisterCount.Load() != 1 || st.IndexCount.Load() != 1 {
		t.Fatalf("metric get=%d set=%d reg=%d idx=%d", st.IndexGetCount.Load(), st.IndexSetCount.Load(), st.RegisterCount.Load(), st.IndexCount.Load())
	}
}

func TestPutRepeatSameMD5(t *testing.T) {
	r := newRig(t, "check")
	for i := 0; i < 2; i++ {
		if err := r.put(context.Background(), "hello"); err != nil {
			t.Fatalf("lan %d: %v", i, err)
		}
	}
	if r.app.appends != 2 { // khong peek: append thua duoc chap nhan
		t.Fatalf("appends=%d", r.app.appends)
	}
}

func TestPutSameKeyOtherMD5(t *testing.T) {
	r := newRig(t, "check")
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := r.put(context.Background(), "world"); !errors.Is(err, s3api.ErrPreconditionFailed) {
		t.Fatalf("got %v", err)
	}
	if r.entryMD5(t) != md5.Sum([]byte("hello")) {
		t.Fatal("entry bi ghi de")
	}
}

func TestPutParallelGetErrorFallsBack(t *testing.T) {
	r := newRig(t, "check")
	r.fi.getErr = errors.New("loi doc gia lap")
	// doc loi ca lan tuan tu: PUT phai loi
	if err := r.put(context.Background(), "hello"); err == nil {
		t.Fatal("muon loi khi doc lai cung loi")
	}
	// doc song song loi, doc lai thanh cong
	r2 := newRig(t, "check")
	var once sync.Once
	r2.fi.getErr = errors.New("loi doc gia lap")
	r2.s.Fail = func(p string) {
		if p == "put.after_append" {
			once.Do(func() { r2.fi.mu.Lock(); r2.fi.getErr = nil; r2.fi.mu.Unlock() })
		}
	}
	if err := r2.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if r2.entryMD5(t) != md5.Sum([]byte("hello")) || r2.fi.gets != 2 {
		t.Fatalf("gets=%d", r2.fi.gets)
	}
}

func TestPutConflictThenSuccess(t *testing.T) {
	r := newRig(t, "check")
	r.fi.conflicts = 1
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if r.fi.gets != 2 { // 1 song song + 1 doc lai sau xung dot
		t.Fatalf("gets=%d", r.fi.gets)
	}
	if got := r.m.Stats().IndexConflicts.Load(); got != 1 {
		t.Fatalf("conflicts=%d", got)
	}
	if r.m.Stats().IndexSetCount.Load() != 2 {
		t.Fatalf("set count=%d", r.m.Stats().IndexSetCount.Load())
	}
}

func TestPutConflictThenOtherWriterSameMD5(t *testing.T) {
	r := newRig(t, "check")
	idx := index.ObjectName("bk", r.key.Day(), r.key.Source)
	r.fi.conflicts = 1
	r.fi.onConflict = func() { // writer khac chen vao cung noi dung
		e := index.Entry{MD5: md5.Sum([]byte("hello"))}
		r.fi.mu.Lock()
		r.fi.put(idx, map[string][]byte{r.key.Suffix(): e.Marshal()})
		r.fi.mu.Unlock()
	}
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
}

func TestPutWriteErrorNoGoroutineLeak(t *testing.T) {
	r := newRig(t, "check")
	r.app.err = errors.New("loi append gia lap")
	r.fi.getDelay = 20 * time.Millisecond // doc ket thuc sau khi Write da loi
	r.m.Stats()                           // khoi tao truoc
	before := runtime.NumGoroutine()
	if err := r.put(context.Background(), "hello"); err == nil {
		t.Fatal("muon loi")
	}
	r.m.Close() // dung goroutine cua writer (khong thuoc duong doc song song)
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("ro goroutine: %d > %d", n, before)
	}
	if _, ok := r.fi.objs[index.ObjectName("bk", r.key.Day(), r.key.Source)]; ok {
		t.Fatal("khong duoc co entry index khi append loi")
	}
}

func TestPutCtxCancelDuringGet(t *testing.T) {
	r := newRig(t, "check")
	r.fi.getDelay = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	before := runtime.NumGoroutine()
	if err := r.put(ctx, "hello"); err == nil {
		t.Fatal("muon loi khi ctx huy")
	}
	r.m.Close()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("ro goroutine: %d > %d", n, before)
	}
}

func TestPutTrustNoGet(t *testing.T) {
	r := newRig(t, "trust")
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if r.fi.gets != 0 || r.m.Stats().IndexGetCount.Load() != 0 {
		t.Fatalf("trust khong duoc OmapGet: %d", r.fi.gets)
	}
	if r.entryMD5(t) != md5.Sum([]byte("hello")) {
		t.Fatal("thieu entry")
	}
}

func TestPutDedupePeekSkipsAppend(t *testing.T) {
	r := newRig(t, "check")
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	r.s.DedupePeek = time.Second
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := r.put(context.Background(), "world"); !errors.Is(err, s3api.ErrPreconditionFailed) {
		t.Fatalf("got %v", err)
	}
	if r.app.appends != 1 {
		t.Fatalf("appends=%d, muon 1 (bo qua append khi key da co)", r.app.appends)
	}
}

func TestPutDedupePeekTimeoutStillAppends(t *testing.T) {
	r := newRig(t, "check")
	r.s.DedupePeek = 5 * time.Millisecond
	r.fi.getDelay = 50 * time.Millisecond
	if err := r.put(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if r.app.appends != 1 || r.fi.gets != 1 {
		t.Fatalf("appends=%d gets=%d", r.app.appends, r.fi.gets)
	}
}
