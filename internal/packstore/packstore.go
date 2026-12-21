// Package packstore la backend RADOS cua s3api: object nho duoc goi vao blob chi append,
// index la omap theo (source, ngay) trong pool replicated.
package packstore

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/keyparse"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

// ErrKeyDate: ngay trong key lech qua mot ngay so voi hien tai (PoC tu choi, vi blob het han
// theo thoi diem ghi con index het han theo ngay trong key).
var ErrKeyDate = errors.New("packstore: ngay trong key lech qua mot ngay")

// Pools mo pool du lieu theo ten va nho yeu cau can le.
type Pools struct {
	Conn       *radosx.Conn
	RWContexts int
	// BalanceReads: tren pool replica (khong can le) doc tu bat ky ban sao nao.
	BalanceReads bool

	mu    sync.Mutex
	pools map[string]*dataPool
}

type dataPool struct {
	p     *radosx.Pool
	align uint64
}

// Get mo (mot lan) pool du lieu va hoi yeu cau can le luc mo.
func (ps *Pools) Get(ctx context.Context, name string) (*radosx.Pool, uint64, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.pools == nil {
		ps.pools = map[string]*dataPool{}
	}
	if d, ok := ps.pools[name]; ok {
		return d.p, d.align, nil
	}
	p, err := ps.Conn.OpenPool(name, 1)
	if err != nil {
		return nil, 0, err
	}
	req, align, err := p.Alignment(ctx)
	if err != nil {
		p.Close()
		return nil, 0, err
	}
	if !req {
		align = 0
		p.SetBalancedReads(ps.BalanceReads)
	}
	ps.pools[name] = &dataPool{p, align}
	return p, align, nil
}

// Store thoa s3api.Backend.
type Store struct {
	Index *radosx.Pool // pool index + manifest (replicated)
	Data  *Pools
	// WAL: pool WAL tren SSD (nil: khong bucket nao duoc ack: ssd).
	WAL      blob.WALStore
	Blobs    *blob.Manager
	Instance string
	Now      func() time.Time
	// Fail goi o cac diem giua buoc de thu kill tien trinh (failpoint); nil khi chay that.
	Fail func(point string)
	// DedupePeek (dedupe: check): cho doc index song song toi da khoang nay truoc khi append;
	// key da ton tai thi bo qua append. 0 = khong cho (luon append, doc chay song song).
	DedupePeek time.Duration

	seen sync.Map // "bucket/day/source" va "bucket/day" da dang ky trong ngay
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) fail(p string) {
	if s.Fail != nil {
		s.Fail(p)
	}
}

// RecordSeq thoa blob.SeqRecorder: ghi seq cuoi va so byte vao manifest.<bucket>.
func (s *Store) RecordSeq(ctx context.Context, bucket, window, instance string, seq uint32, bytes uint64) error {
	return s.Index.OmapSet(ctx, index.ManifestName(bucket), map[string][]byte{
		index.WindowKey(window, instance): index.SeqValue{Seq: seq, Bytes: bytes}.Marshal(),
	})
}

// register them source vao sources.<bucket>.<ngay> va ngay vao manifest o lan PUT dau tien
// cua source trong ngay, truoc khi co entry index, de job het han biet object index nao ton tai.
func (s *Store) registerOn(ctx context.Context, ix omapIndex, bucket, day, source string) error {
	dk := bucket + "/" + day
	if _, ok := s.seen.Load(dk); !ok {
		if err := ix.OmapSet(ctx, index.ManifestName(bucket), map[string][]byte{index.DayKey(day): nil}); err != nil {
			return err
		}
		s.seen.Store(dk, struct{}{})
	}
	ck := dk + "/" + source
	if _, ok := s.seen.Load(ck); ok {
		return nil
	}
	if err := ix.OmapSet(ctx, index.SourcesName(bucket, day), map[string][]byte{source: nil}); err != nil {
		return err
	}
	s.seen.Store(ck, struct{}{})
	return nil
}

func dayDiff(a, b time.Time) time.Duration {
	ya, ma, da := a.UTC().Date()
	yb, mb, db := b.UTC().Date()
	return time.Date(ya, ma, da, 0, 0, 0, 0, time.UTC).Sub(time.Date(yb, mb, db, 0, 0, 0, 0, time.UTC))
}

// omapIndex la phan cua *radosx.Pool ma duong PUT dung; tach ra de test don vi bang fake.
type omapIndex interface {
	OmapSet(ctx context.Context, oid string, pairs map[string][]byte) error
	OmapGet(ctx context.Context, oid string, keys []string) (radosx.Versioned, error)
	OmapSetIf(ctx context.Context, oid string, base radosx.Versioned, pairs map[string][]byte) error
}

// blobWriter la phan cua *blob.Manager ma duong PUT dung.
type blobWriter interface {
	Write(ctx context.Context, store blob.Appender, align uint64, bucket, window string, windowEnd time.Time, rec *blob.Record) (blob.Location, error)
	WriteSSD(ctx context.Context, hdd blob.OffsetWriter, wal blob.WALStore, align uint64, bucket, window string, windowEnd time.Time, rec *blob.Record) (blob.Location, error)
	Stats() *blob.Stats
}

func (s *Store) Put(ctx context.Context, b *config.Bucket, k keyparse.Key, obj s3api.PutObject) error {
	now := s.now()
	if d := dayDiff(k.Time, now); d > 24*time.Hour || d < -24*time.Hour {
		return fmt.Errorf("%w: %w", s3api.ErrInvalidKeyDate, ErrKeyDate)
	}
	pool, align, err := s.Data.Get(ctx, b.DataPool)
	if err != nil {
		return err
	}
	return s.put(ctx, s.Index, s.Blobs, pool, align, b, k, obj, now)
}

// dedupeRead la ket qua doc index chay song song voi append.
type dedupeRead struct {
	v   radosx.Versioned
	err error
}

func (s *Store) put(ctx context.Context, ix omapIndex, bw blobWriter, pool blob.Appender, align uint64,
	b *config.Bucket, k keyparse.Key, obj s3api.PutObject, now time.Time) error {
	st := bw.Stats()
	day := k.Day()
	tReg := time.Now()
	err := s.registerOn(ctx, ix, b.Name, day, k.Source)
	st.ObserveRegister(time.Since(tReg))
	if err != nil {
		return err
	}
	idx, key := index.ObjectName(b.Name, day, k.Source), k.Suffix()
	trust := b.Dedupe == "trust"

	// dedupe: check -> doc index chay song song voi append (kenh co dem: goroutine luon ket thuc,
	// ke ca khi Write loi hay ctx bi huy).
	var pre chan dedupeRead
	if !trust {
		pre = make(chan dedupeRead, 1)
		go func() {
			t := time.Now()
			v, err := ix.OmapGet(ctx, idx, []string{key})
			st.ObserveIndexGet(time.Since(t))
			pre <- dedupeRead{v, err}
		}()
	}
	var first *dedupeRead
	if pre != nil && s.DedupePeek > 0 {
		// Cho doc xong toi da DedupePeek; neu key da ton tai thi bo qua append.
		tm := time.NewTimer(s.DedupePeek)
		select {
		case r := <-pre:
			first = &r
		case <-tm.C:
		case <-ctx.Done():
			tm.Stop()
			return ctx.Err()
		}
		tm.Stop()
		if first != nil && first.err == nil {
			if done, err := dedupeDecision(first.v, key, obj.MD5); done {
				return err
			}
		}
	}

	mtime := obj.ModTime.Truncate(time.Millisecond)
	window := blob.Window(now, b.Window == "hour")
	_, wend, _ := blob.WindowRange(window)
	rec := &blob.Record{Key: k.Raw, Data: obj.Body, MTime: mtime, MD5: obj.MD5, CRC32C: obj.CRC32C}
	var loc blob.Location
	if b.Ack == "ssd" {
		// Pool EC (align > 0) khong ho tro ghi theo offset kieu nay; WAL phai co.
		hdd, ok := pool.(blob.OffsetWriter)
		if !ok || s.WAL == nil || align != 0 {
			return fmt.Errorf("packstore: bucket %s ack: ssd can pool replica va wal.pool", b.Name)
		}
		loc, err = bw.WriteSSD(ctx, hdd, s.WAL, 0, b.Name, window, wend, rec)
	} else {
		loc, err = bw.Write(ctx, pool, align, b.Name, window, wend, rec)
	}
	if err != nil {
		if errors.Is(err, blob.ErrBackpressure) {
			return fmt.Errorf("%w: %w", s3api.ErrBusy, err)
		}
		return err
	}
	s.fail("put.after_append")
	e := index.Entry{
		Window: loc.Window, Instance: loc.Instance, Seq: loc.Seq, Offset: loc.Offset, Length: loc.Length,
		CRC32C: obj.CRC32C, MD5: obj.MD5, MTime: mtime,
	}
	val := e.Marshal()
	tIdx := time.Now()
	if trust {
		t := time.Now()
		err = ix.OmapSet(ctx, idx, map[string][]byte{key: val})
		st.ObserveIndexSet(time.Since(t))
	} else {
		if first == nil {
			select {
			case r := <-pre:
				first = &r
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		var pv *radosx.Versioned
		if first.err == nil { // doc song song loi: doc lai tuan tu nhu cu
			pv = &first.v
		}
		err = s.putIfAbsent(ctx, ix, st, idx, key, val, obj.MD5, pv)
	}
	st.ObserveIndex(time.Since(tIdx))
	if err == nil {
		s.fail("put.after_index")
	}
	return err
}

// dedupeDecision: key da ton tai thi done=true va err la ket qua (nil neu cung MD5).
func dedupeDecision(v radosx.Versioned, key string, md5 [16]byte) (done bool, err error) {
	old, ok := v.Values[key]
	if !ok {
		return false, nil
	}
	e, err := index.Unmarshal(old)
	if err != nil {
		return true, err
	}
	if e.MD5 == md5 {
		return true, nil // client gui lai cung noi dung
	}
	return true, s3api.ErrPreconditionFailed
}

// putIfAbsent: "key chua ton tai" lam theo kieu khoa lac quan voi AssertVersion vi go-ceph
// khong co guard so sanh omap trong write op. pre (neu co) la ket qua doc dung cho lan thu dau.
func (s *Store) putIfAbsent(ctx context.Context, ix omapIndex, st *blob.Stats, idx, key string, val []byte, md5 [16]byte, pre *radosx.Versioned) error {
	for attempt := 0; attempt < 20; attempt++ {
		var v radosx.Versioned
		if pre != nil {
			v, pre = *pre, nil
		} else {
			t := time.Now()
			var err error
			v, err = ix.OmapGet(ctx, idx, []string{key})
			st.ObserveIndexGet(time.Since(t))
			if err != nil {
				return err
			}
		}
		if done, err := dedupeDecision(v, key, md5); done {
			return err
		}
		t := time.Now()
		err := ix.OmapSetIf(ctx, idx, v, map[string][]byte{key: val})
		st.ObserveIndexSet(time.Since(t))
		if !errors.Is(err, radosx.ErrConflict) {
			return err
		}
		st.IndexConflicts.Add(1)
	}
	return s3api.ErrBusy
}

func (s *Store) Stat(ctx context.Context, b *config.Bucket, k keyparse.Key) (s3api.ObjectInfo, error) {
	if st := s.blobStats(); st != nil {
		t := time.Now()
		defer func() { st.ObserveGetStat(time.Since(t)) }()
	}
	v, err := s.Index.OmapGet(ctx, index.ObjectName(b.Name, k.Day(), k.Source), []string{k.Suffix()})
	if err != nil {
		return s3api.ObjectInfo{}, err
	}
	raw, ok := v.Values[k.Suffix()]
	if !ok {
		return s3api.ObjectInfo{}, s3api.ErrNoSuchKey
	}
	e, err := index.Unmarshal(raw)
	if err != nil {
		return s3api.ObjectInfo{}, err
	}
	if !s.now().Before(e.MTime.Add(b.Retention())) { // qua han luu: 404 du blob chua bi xoa
		return s3api.ObjectInfo{}, s3api.ErrNoSuchKey
	}
	return s3api.ObjectInfo{Size: int64(e.Length), MD5: e.MD5, ModTime: e.MTime, Locator: e}, nil
}

func (s *Store) ReadRange(ctx context.Context, b *config.Bucket, info s3api.ObjectInfo, off, n int64) ([]byte, error) {
	e := info.Locator.(index.Entry)
	pool, _, err := s.Data.Get(ctx, b.DataPool)
	if err != nil {
		return nil, err
	}
	var wal blob.WALStore
	if b.Ack == "ssd" {
		wal = s.WAL
	}
	if st := s.blobStats(); st != nil {
		t := time.Now()
		defer func() { st.ObserveGetRead(time.Since(t)) }()
	}
	return readEntry(ctx, pool, wal, s.blobStats(), blob.Name(b.Name, e.Window, e.Instance, e.Seq), e, off, n)
}

func (s *Store) blobStats() *blob.Stats {
	if s.Blobs == nil {
		return nil
	}
	return s.Blobs.Stats()
}

// blobReader la phan cua radosx.Pool ma GET dung.
type blobReader interface {
	Read(ctx context.Context, oid string, buf []byte, off uint64) (int, error)
}

var errShortBlob = errors.New("packstore: blob ngan hon entry index")

// readFull doc n byte tu offset; thieu byte -> errShortBlob, khong co object -> radosx.ErrNotFound.
func readFull(ctx context.Context, r blobReader, oid string, buf []byte, off uint64) error {
	got := 0
	for got < len(buf) {
		m, err := r.Read(ctx, oid, buf[got:], off+uint64(got))
		if err != nil {
			return err
		}
		if m == 0 {
			return fmt.Errorf("%w: %s", errShortBlob, oid)
		}
		got += m
	}
	return nil
}

func crcOK(buf []byte, e index.Entry, off, n int64) bool {
	return !(off == 0 && n == int64(e.Length)) || crc32.Checksum(buf, blob.CRCTable) == e.CRC32C
}

// readEntry doc [off, off+n) cua object e trong blob oid. Bucket ack: ssd (wal != nil): du lieu co the
// chua flush xuong blob HDD, nen neu HDD thieu byte, chua co blob hoac sai crc thi doc cung offset tu
// WAL; WAL da bi xoa (vua flush xong) thi doc lai HDD mot lan. Kiem crc luon la dieu kien cuoi.
func readEntry(ctx context.Context, hdd blobReader, wal blob.WALStore, st *blob.Stats, oid string, e index.Entry, off, n int64) ([]byte, error) {
	buf := make([]byte, n)
	pos := e.Offset + uint64(off)
	if st != nil {
		st.HDDReads.Add(1)
	}
	err := readFull(ctx, hdd, oid, buf, pos)
	if err == nil && crcOK(buf, e, off, n) {
		return buf, nil
	}
	if wal != nil && (err == nil || errors.Is(err, radosx.ErrNotFound) || errors.Is(err, errShortBlob)) {
		werr := readFull(ctx, wal, blob.WALName(oid), buf, pos)
		if werr == nil {
			if st != nil {
				st.WALReads.Add(1)
			}
			if crcOK(buf, e, off, n) {
				return buf, nil
			}
			return nil, fmt.Errorf("packstore: sai crc32c o %s@%d (WAL)", oid, e.Offset)
		}
		if !errors.Is(werr, radosx.ErrNotFound) && !errors.Is(werr, errShortBlob) {
			return nil, werr
		}
		// WAL khong con (flush xong va da xoa): du lieu da o HDD.
		buf = make([]byte, n)
		if st != nil {
			st.HDDReads.Add(1)
		}
		err = readFull(ctx, hdd, oid, buf, pos)
		if err == nil && crcOK(buf, e, off, n) {
			return buf, nil
		}
		if err == nil {
			return nil, fmt.Errorf("packstore: sai crc32c o %s@%d", oid, e.Offset)
		}
	}
	switch {
	case err == nil:
		return nil, fmt.Errorf("packstore: sai crc32c o %s@%d", oid, e.Offset)
	case errors.Is(err, radosx.ErrNotFound):
		return nil, s3api.ErrNoSuchKey // blob da bi job het han xoa
	}
	return nil, err
}
