// Package packstore la backend RADOS cua s3api: object nho duoc goi vao blob chi append,
// index la omap theo (camera, ngay) trong pool replicated.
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
	Index    *radosx.Pool // pool index + manifest (replicated)
	Data     *Pools
	Blobs    *blob.Manager
	Instance string
	Now      func() time.Time
	// Fail goi o cac diem giua buoc de thu kill tien trinh (failpoint); nil khi chay that.
	Fail func(point string)

	seen sync.Map // "bucket/day/camera" va "bucket/day" da dang ky trong ngay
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

// register them camera vao cams.<bucket>.<ngay> va ngay vao manifest o lan PUT dau tien
// cua camera trong ngay, truoc khi co entry index, de job het han biet object index nao ton tai.
func (s *Store) register(ctx context.Context, bucket, day, camera string) error {
	dk := bucket + "/" + day
	if _, ok := s.seen.Load(dk); !ok {
		if err := s.Index.OmapSet(ctx, index.ManifestName(bucket), map[string][]byte{index.DayKey(day): nil}); err != nil {
			return err
		}
		s.seen.Store(dk, struct{}{})
	}
	ck := dk + "/" + camera
	if _, ok := s.seen.Load(ck); ok {
		return nil
	}
	if err := s.Index.OmapSet(ctx, index.CamsName(bucket, day), map[string][]byte{camera: nil}); err != nil {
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

func (s *Store) Put(ctx context.Context, b *config.Bucket, k keyparse.Key, obj s3api.PutObject) error {
	now := s.now()
	if d := dayDiff(k.Time, now); d > 24*time.Hour || d < -24*time.Hour {
		return fmt.Errorf("%w: %w", s3api.ErrInvalidKeyDate, ErrKeyDate)
	}
	pool, align, err := s.Data.Get(ctx, b.DataPool)
	if err != nil {
		return err
	}
	day := k.Day()
	if err := s.register(ctx, b.Name, day, k.Camera); err != nil {
		return err
	}
	mtime := obj.ModTime.Truncate(time.Millisecond)
	window := blob.Window(now, b.Window == "hour")
	_, wend, _ := blob.WindowRange(window)
	loc, err := s.Blobs.Write(ctx, pool, align, b.Name, window, wend, &blob.Record{
		Key: k.Raw, Data: obj.Body, MTime: mtime, MD5: obj.MD5, CRC32C: obj.CRC32C,
	})
	if err != nil {
		return err
	}
	s.fail("put.after_append")
	e := index.Entry{
		Window: loc.Window, Instance: loc.Instance, Seq: loc.Seq, Offset: loc.Offset, Length: loc.Length,
		CRC32C: obj.CRC32C, MD5: obj.MD5, MTime: mtime,
	}
	idx, key, val := index.ObjectName(b.Name, day, k.Camera), k.Suffix(), e.Marshal()
	tIdx := time.Now()
	if b.Dedupe == "trust" {
		err = s.Index.OmapSet(ctx, idx, map[string][]byte{key: val})
	} else {
		err = s.putIfAbsent(ctx, idx, key, val, obj.MD5)
	}
	s.Blobs.Stats().ObserveIndex(time.Since(tIdx))
	if err == nil {
		s.fail("put.after_index")
	}
	return err
}

// putIfAbsent: "key chua ton tai" lam theo kieu khoa lac quan voi AssertVersion vi go-ceph
// khong co guard so sanh omap trong write op.
func (s *Store) putIfAbsent(ctx context.Context, idx, key string, val []byte, md5 [16]byte) error {
	for attempt := 0; attempt < 20; attempt++ {
		v, err := s.Index.OmapGet(ctx, idx, []string{key})
		if err != nil {
			return err
		}
		if old, ok := v.Values[key]; ok {
			e, err := index.Unmarshal(old)
			if err != nil {
				return err
			}
			if e.MD5 == md5 {
				return nil // client gui lai cung noi dung
			}
			return s3api.ErrPreconditionFailed
		}
		err = s.Index.OmapSetIf(ctx, idx, v, map[string][]byte{key: val})
		if !errors.Is(err, radosx.ErrConflict) {
			return err
		}
	}
	return s3api.ErrBusy
}

func (s *Store) Stat(ctx context.Context, b *config.Bucket, k keyparse.Key) (s3api.ObjectInfo, error) {
	v, err := s.Index.OmapGet(ctx, index.ObjectName(b.Name, k.Day(), k.Camera), []string{k.Suffix()})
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
	buf := make([]byte, n)
	oid := blob.Name(b.Name, e.Window, e.Instance, e.Seq)
	got := 0
	for got < int(n) {
		m, err := pool.Read(ctx, oid, buf[got:], e.Offset+uint64(off)+uint64(got))
		if errors.Is(err, radosx.ErrNotFound) {
			return nil, s3api.ErrNoSuchKey // blob da bi job het han xoa
		}
		if err != nil {
			return nil, err
		}
		if m == 0 {
			return nil, fmt.Errorf("packstore: blob %s ngan hon entry index", oid)
		}
		got += m
	}
	if off == 0 && n == int64(e.Length) && crc32.Checksum(buf, blob.CRCTable) != e.CRC32C {
		return nil, fmt.Errorf("packstore: sai crc32c o %s@%d", oid, e.Offset)
	}
	return buf, nil
}
