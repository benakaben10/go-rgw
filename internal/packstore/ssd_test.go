package packstore

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"packgw/internal/blob"
	"packgw/internal/blob/walfake"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/keyparse"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

type ssdRig struct {
	s        *Store
	fi       *fakeIdx
	hdd, wal *walfake.Pool
	m        *blob.Manager
	b        *config.Bucket
	p        *keyparse.Pattern
}

func newSSDRig(t *testing.T, ack string, wp blob.WALParams) *ssdRig {
	t.Helper()
	p, err := keyparse.Compile("{source}/{yyyymmddhhmmss}/{rest}")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if wp.RetryMin == 0 {
		wp.RetryMin, wp.RetryMax = 5*time.Millisecond, 20*time.Millisecond
	}
	m := &blob.Manager{Instance: "gw1", Seqs: nopSeq{}, Params: blob.Params{BatchWait: time.Millisecond, MaxBlob: 1 << 20, Lanes: 1, ReplicaAlign: 4096, WAL: wp}}
	t.Cleanup(m.Close)
	r := &ssdRig{fi: newFakeIdx(), hdd: walfake.New(), wal: walfake.New(), m: m, p: p,
		b: &config.Bucket{Name: "bk", Window: "day", Dedupe: "check", Ack: ack}}
	r.s = &Store{Instance: "gw1", Now: func() time.Time { return now }, Blobs: m}
	if ack == "ssd" {
		r.s.WAL = r.wal
	}
	return r
}

func (r *ssdRig) put(t *testing.T, ctx context.Context, name, body string) (index.Entry, error) {
	t.Helper()
	k, err := r.p.Parse("src1/20261212100000/" + name)
	if err != nil {
		t.Fatal(err)
	}
	obj := s3api.PutObject{Body: []byte(body), MD5: md5.Sum([]byte(body)), CRC32C: crc32.Checksum([]byte(body), blob.CRCTable), ModTime: r.s.now()}
	if err := r.s.put(ctx, r.fi, r.m, r.hdd, 0, r.b, k, obj, r.s.now()); err != nil {
		return index.Entry{}, err
	}
	raw := r.fi.objs[index.ObjectName("bk", k.Day(), k.Source)][k.Suffix()]
	return index.Unmarshal(raw)
}

func (r *ssdRig) get(ctx context.Context, e index.Entry) ([]byte, error) {
	wal := blob.WALStore(nil)
	if r.b.Ack == "ssd" {
		wal = r.wal
	}
	return readEntry(ctx, r.hdd, wal, r.m.Stats(), blob.Name("bk", e.Window, e.Instance, e.Seq), e, 0, int64(e.Length))
}

func TestSSDPutAcksBeforeHDDAndGetsViaWAL(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{FlushInterval: 30 * time.Millisecond, CloseTimeout: 200 * time.Millisecond})
	block := make(chan struct{})
	r.hdd.SetBlock(block)
	body := string(bytes.Repeat([]byte("x"), 5000))
	e, err := r.put(t, context.Background(), "a.bin", body)
	if err != nil {
		t.Fatalf("PUT phai ack du HDD bi chan: %v", err)
	}
	if len(r.hdd.Writes()) != 0 {
		t.Fatal("khong duoc co ghi HDD truoc ack")
	}
	// Chua flush: HDD chua co blob -> doc qua WAL.
	got, err := r.get(context.Background(), e)
	if err != nil || string(got) != body {
		t.Fatalf("GET qua WAL: %v", err)
	}
	if r.m.Stats().WALReads.Load() != 1 {
		t.Fatalf("wal reads = %d", r.m.Stats().WALReads.Load())
	}
	// Doc khoang (range) cung qua WAL.
	rg, err := readEntry(context.Background(), r.hdd, r.wal, r.m.Stats(), blob.Name("bk", e.Window, e.Instance, e.Seq), e, 10, 20)
	if err != nil || string(rg) != body[10:30] {
		t.Fatalf("range qua WAL: %v", err)
	}
	close(block)
	deadline := time.Now().Add(3 * time.Second)
	for r.m.PendingBytes() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	before, hddBefore := r.m.Stats().WALReads.Load(), r.m.Stats().HDDReads.Load()
	got, err = r.get(context.Background(), e)
	if err != nil || string(got) != body || r.m.Stats().WALReads.Load() != before {
		t.Fatalf("sau flush phai doc HDD: %v reads=%d->%d", err, before, r.m.Stats().WALReads.Load())
	}
	if n := r.m.Stats().HDDReads.Load() - hddBefore; n != 1 {
		t.Fatalf("GET sau flush phai doc HDD dung 1 lan, duoc %d", n)
	}
	if a := r.m.Stats().FlushActive.Load(); a != 0 {
		t.Fatalf("flush_active = %d sau khi flush xong", a)
	}
}

// HDD thieu byte (chua flush) -> WAL; WAL da bi xoa giua chung (flush xong) -> doc lai HDD.
type shortOnce struct {
	n    atomic.Int32
	real *walfake.Pool
}

func (s *shortOnce) Read(ctx context.Context, oid string, buf []byte, off uint64) (int, error) {
	if s.n.Add(1) == 1 {
		return 0, nil // doc truoc khi flush: thieu byte
	}
	return s.real.Read(ctx, oid, buf, off)
}

type walGone struct{}

func (walGone) Read(context.Context, string, []byte, uint64) (int, error) {
	return 0, radosx.ErrNotFound
}
func (walGone) WriteAt(context.Context, string, []byte, uint64) error { return nil }
func (walGone) Stat(context.Context, string) (uint64, time.Time, error) {
	return 0, time.Time{}, radosx.ErrNotFound
}
func (walGone) Exists(context.Context, string) (bool, error) { return false, nil }
func (walGone) Remove(context.Context, string) error         { return radosx.ErrNotFound }
func (walGone) LockExclusive(context.Context, string, string, string, string, time.Duration) error {
	return nil
}
func (walGone) Unlock(context.Context, string, string, string) error { return nil }

func TestSSDGetRaceFlushAndWALDelete(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{FlushInterval: 10 * time.Millisecond})
	body := string(bytes.Repeat([]byte("y"), 3000))
	e, err := r.put(t, context.Background(), "a.bin", body)
	if err != nil {
		t.Fatal(err)
	}
	r.m.Close() // flush het, xoa WAL: HDD day du
	hdd := &shortOnce{real: r.hdd}
	got, err := readEntry(context.Background(), hdd, walGone{}, r.m.Stats(), blob.Name("bk", e.Window, e.Instance, e.Seq), e, 0, int64(e.Length))
	if err != nil || string(got) != body {
		t.Fatalf("dua flush/xoa WAL: phai doc lai HDD: %v", err)
	}
	if hdd.n.Load() != 2 {
		t.Fatalf("HDD doc %d lan, muon 2", hdd.n.Load())
	}
}

func TestSSDGetBadCRCFallsBackToWALThenFails(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{FlushInterval: time.Hour, FlushBytes: 1 << 30})
	body := string(bytes.Repeat([]byte("z"), 3000))
	e, err := r.put(t, context.Background(), "a.bin", body)
	if err != nil {
		t.Fatal(err)
	}
	oid := blob.Name("bk", e.Window, e.Instance, e.Seq)
	// HDD co byte sai (vd mot ban ghi cu cung ten): WAL dung -> tra WAL.
	bad := make([]byte, 8192)
	r.hdd.Put(oid, bad)
	got, err := r.get(context.Background(), e)
	if err != nil || string(got) != body {
		t.Fatalf("sai crc o HDD phai doc WAL: %v", err)
	}
	// Ca WAL cung sai: loi crc.
	r.wal.Put(blob.WALName(oid), bad)
	if _, err := r.get(context.Background(), e); err == nil {
		t.Fatal("crc sai o ca hai phai bao loi")
	}
}

func TestHDDBucketNeverUsesWAL(t *testing.T) {
	r := newSSDRig(t, "hdd", blob.WALParams{})
	r.s.WAL = r.wal // co pool WAL nhung bucket la hdd
	body := "hello world"
	e, err := r.put(t, context.Background(), "a.bin", body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.get(context.Background(), e)
	if err != nil || string(got) != body {
		t.Fatal(err)
	}
	// HDD thieu: bucket hdd khong duoc thu WAL.
	r.hdd.Put(blob.Name("bk", e.Window, e.Instance, e.Seq), nil)
	if _, err := readEntry(context.Background(), r.hdd, nil, r.m.Stats(), blob.Name("bk", e.Window, e.Instance, e.Seq), e, 0, int64(e.Length)); err == nil {
		t.Fatal("phai loi")
	}
	if r.wal.TotalOps() != 0 {
		t.Fatalf("ack hdd da goi pool WAL %d lan", r.wal.TotalOps())
	}
	if r.hdd.Ops("append") != 1 || r.hdd.Ops("write_at") != 0 {
		t.Fatalf("ack hdd phai chi append: append=%d write_at=%d", r.hdd.Ops("append"), r.hdd.Ops("write_at"))
	}
	if names, _ := r.wal.ListPrefix("wal."); len(names) != 0 {
		t.Fatal("khong duoc tao WAL")
	}
}

func TestSSDRejectedOnECOrMissingWAL(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{})
	k, _ := r.p.Parse("src1/20261212100000/a.bin")
	obj := s3api.PutObject{Body: []byte("x"), ModTime: r.s.now()}
	// Pool EC: align > 0.
	if err := r.s.put(context.Background(), r.fi, r.m, r.hdd, 16384, r.b, k, obj, r.s.now()); err == nil {
		t.Fatal("ack: ssd tren pool EC phai bi tu choi")
	}
	r.s.WAL = nil
	if err := r.s.put(context.Background(), r.fi, r.m, r.hdd, 0, r.b, k, obj, r.s.now()); err == nil {
		t.Fatal("thieu pool WAL phai bi tu choi")
	}
}

func TestSSDBackpressureMapsToSlowDown(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{MaxPending: 4000, PendingWait: 50 * time.Millisecond, FlushBytes: 1 << 30, FlushInterval: 5 * time.Millisecond, CloseTimeout: 100 * time.Millisecond})
	r.hdd.SetBlock(make(chan struct{}))
	if _, err := r.put(t, context.Background(), "a.bin", string(bytes.Repeat([]byte("a"), 3000))); err != nil {
		t.Fatal(err)
	}
	_, err := r.put(t, context.Background(), "b.bin", string(bytes.Repeat([]byte("b"), 3000)))
	if !errors.Is(err, s3api.ErrBusy) || !errors.Is(err, blob.ErrBackpressure) {
		t.Fatalf("muon ErrBusy (503 SlowDown), duoc %v", err)
	}
}

// Kich ban crash day du qua Recoverer: gateway A chet (HDD khong ghi duoc, Close het han), gateway B
// (Recoverer) khoi phuc; Recoverer chay hai lan va hai Recoverer song song van dung.
func TestRecovererEndToEnd(t *testing.T) {
	r := newSSDRig(t, "ssd", blob.WALParams{FlushInterval: time.Hour, FlushBytes: 1 << 30, CloseTimeout: 100 * time.Millisecond})
	var es []index.Entry
	for i := 0; i < 5; i++ {
		e, err := r.put(t, context.Background(), fmt.Sprintf("%d.bin", i), string(bytes.Repeat([]byte{byte('a' + i)}, 2000+i*500)))
		if err != nil {
			t.Fatal(err)
		}
		es = append(es, e)
	}
	r.hdd.SetFail(func(string, uint64, int) error { return errors.New("hdd chet") })
	r.m.Close()
	r.hdd.SetFail(nil)
	if names, _ := r.wal.ListPrefix("wal."); len(names) != 1 {
		t.Fatalf("muon 1 WAL con lai, co %v", names)
	}
	bk := config.NewBuckets([]config.Bucket{*r.b})
	mk := func(inst string) *Recoverer {
		return &Recoverer{WAL: r.wal, Buckets: bk, Instance: inst, LockTTL: time.Second, Stats: &blob.Stats{},
			Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: r.s.Now,
			Pool: func(context.Context, string) (blob.BlobStore, error) { return r.hdd, nil }}
	}
	rb, rc := mk("gwB"), mk("gwC")
	type res struct {
		n   int
		err error
	}
	ch := make(chan res, 2)
	for _, rv := range []*Recoverer{rb, rc} {
		go func() { n, err := rv.RunOnce(context.Background()); ch <- res{n, err} }()
	}
	total := 0
	for i := 0; i < 2; i++ {
		x := <-ch
		if x.err != nil {
			t.Fatal(x.err)
		}
		total += x.n
	}
	if total < 1 {
		t.Fatalf("khong ai khoi phuc: %d", total)
	}
	if rb.Stats.Recovered.Load()+rc.Stats.Recovered.Load() != 1 {
		t.Fatalf("WAL bi khoi phuc %d lan", rb.Stats.Recovered.Load()+rc.Stats.Recovered.Load())
	}
	if names, _ := r.wal.ListPrefix("wal."); len(names) != 0 {
		t.Fatalf("WAL con sot %v", names)
	}
	for i, e := range es { // doc bang HDD thuan, khong WAL
		got, err := readEntry(context.Background(), r.hdd, nil, nil, blob.Name("bk", e.Window, e.Instance, e.Seq), e, 0, int64(e.Length))
		if err != nil || !bytes.Equal(got, bytes.Repeat([]byte{byte('a' + i)}, 2000+i*500)) {
			t.Fatalf("object %d sau khoi phuc: %v", i, err)
		}
	}
	if n, err := rb.RunOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("lan 2: %d %v", n, err)
	}
}

func TestRecovererSkipsUnknownBucketAndDiscardsExpired(t *testing.T) {
	wal, hdd := walfake.New(), walfake.New()
	wal.Put(blob.WALName(blob.Name("other", "20261212", "gw-l0", 0)), []byte("x"))
	wal.Put(blob.WALName(blob.Name("bk", "20200101", "gw-l0", 0)), bytes.Repeat([]byte("o"), 4096))
	bk := config.NewBuckets([]config.Bucket{{Name: "bk", RetentionDays: 45, Window: "day", Ack: "ssd"}})
	rv := &Recoverer{WAL: wal, Buckets: bk, Instance: "gwB", LockTTL: time.Second, Stats: &blob.Stats{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) },
		Pool: func(context.Context, string) (blob.BlobStore, error) { return hdd, nil }}
	if _, err := rv.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := wal.Bytes(blob.WALName(blob.Name("other", "20261212", "gw-l0", 0))); !ok {
		t.Fatal("WAL cua bucket la phai duoc giu nguyen")
	}
	if _, ok := wal.Bytes(blob.WALName(blob.Name("bk", "20200101", "gw-l0", 0))); ok {
		t.Fatal("WAL cua cua so qua han phai bi xoa")
	}
	if _, ok := hdd.Bytes(blob.Name("bk", "20200101", "gw-l0", 0)); ok {
		t.Fatal("khong duoc tao lai blob het han")
	}
}
