package packstore

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
)

// WALLister liet ke object WAL (radosx.Pool thoa).
type WALLister interface {
	blob.WALStore
	ListPrefix(prefix string) ([]string, error)
}

// Recoverer khoi phuc WAL cua gateway da chet: liet ke wal.*, voi WAL khoa duoc thi ghi phan
// chua flush xuong blob HDD roi xoa WAL. Chay luc khoi dong va moi Interval.
type Recoverer struct {
	WAL      WALLister
	Pool     func(ctx context.Context, name string) (blob.BlobStore, error) // pool du lieu theo ten
	Buckets  *config.Buckets
	Instance string
	Interval time.Duration
	LockTTL  time.Duration
	Stats    *blob.Stats
	Log      *slog.Logger
	Now      func() time.Time
	Hook     func(point string)
}

func (r *Recoverer) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Recoverer) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Run chay RunOnce ngay roi moi Interval toi khi ctx bi huy.
func (r *Recoverer) Run(ctx context.Context) {
	iv := r.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	for {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.log().Error("khoi phuc WAL loi", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(iv):
		}
	}
}

// RunOnce duyet moi WAL mot lan va tra so WAL da khoi phuc. Hai goi dong thoi (cung hay khac
// gateway) khong cung khoi phuc mot WAL: khoa RADOS loai tru.
func (r *Recoverer) RunOnce(ctx context.Context) (int, error) {
	names, err := r.WAL.ListPrefix(blob.WALPrefix)
	if err != nil {
		return 0, err
	}
	sort.Strings(names)
	done := 0
	for _, wal := range names {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		blobOid, _ := blob.BlobNameOfWAL(wal)
		bucket, window, _, _, ok := blob.ParseName(blobOid)
		if !ok {
			continue
		}
		b := r.Buckets.Get(bucket)
		if b == nil {
			r.log().Warn("WAL cua bucket khong co trong cau hinh, bo qua", "wal", wal)
			continue
		}
		pool, err := r.Pool(ctx, b.DataPool)
		if err != nil {
			r.log().Error("mo pool du lieu de khoi phuc WAL", "wal", wal, "err", err)
			continue
		}
		o := blob.RecoverOpts{Cookie: r.Instance + "-rec", TTL: r.LockTTL, Hook: r.Hook}
		// Cua so da qua han luu: blob da/se bi job het han xoa, khong tao lai blob tu WAL.
		if _, wend, err := blob.WindowRange(window); err == nil && r.now().After(wend.Add(b.Retention()+48*time.Hour)) {
			o.Discard = true
		}
		res, n, err := blob.RecoverWAL(ctx, r.WAL, pool, wal, o)
		switch {
		case err != nil:
			r.log().Error("khoi phuc WAL that bai", "wal", wal, "err", err)
		case res == blob.RecoverRecovered || res == blob.RecoverDiscarded:
			done++
			if r.Stats != nil {
				r.Stats.Recovered.Add(1)
				r.Stats.RecoveredBytes.Add(n)
			}
			r.log().Info("da khoi phuc WAL", "wal", wal, "byte", n, "bo", res == blob.RecoverDiscarded)
		}
	}
	return done, nil
}
