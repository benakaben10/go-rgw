// Package expiry xoa du lieu qua han theo nguyen nhom: object index va danh sach source cua
// ngay, roi blob cua cua so, cuoi cung la khoa manifest. Chi phi ti le voi so blob.
package expiry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
)

const lockName = "packgw.expiry"

// Job chay trong moi instance; chi instance giu duoc lock tren manifest.<bucket> moi xoa.
type Job struct {
	Index *radosx.Pool
	Data  *packstore.Pools
	// WAL: pool WAL (nil: khong co bucket ack: ssd); xoa kem wal.<blob> con sot cua cua so qua han.
	WAL      blob.WALStore
	Buckets  *config.Buckets
	Instance string
	Log      *slog.Logger
	Now      func() time.Time
	// Interval ghi de chu ky (0: moi gio).
	Interval          time.Duration
	LockTTL           time.Duration
	DeleteConcurrency int
	Fail              func(point string)
}

// Stats la ket qua mot lan chay cho mot bucket.
type Stats struct {
	Days, Windows                int
	IndexObjects, Blobs, Missing int64
	Duration                     time.Duration
	Skipped                      bool // instance khac dang giu lock
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *Job) fail(p string) {
	if j.Fail != nil {
		j.Fail(p)
	}
}

func windowDur(b *config.Bucket) time.Duration {
	if b.Window == "hour" {
		return time.Hour
	}
	return 24 * time.Hour
}

// grace la khoang dem truoc khi xoa: mot cua so, nhung khong qua 1 gio.
func grace(b *config.Bucket) time.Duration {
	return min(windowDur(b), time.Hour)
}

// Run lap lich cho moi bucket toi khi ctx bi huy.
func (j *Job) Run(ctx context.Context) {
	next := map[string]time.Time{}
	t := time.NewTicker(time.Minute)
	if j.Interval > 0 && j.Interval < time.Minute {
		t.Reset(j.Interval)
	}
	defer t.Stop()
	for {
		for _, b := range j.Buckets.All() {
			if j.now().Before(next[b.Name]) {
				continue
			}
			iv := j.Interval
			if iv == 0 {
				iv = time.Hour // quet manifest re; chay moi gio de du lieu khong song qua han them ca ngay
			}
			st, err := j.RunBucket(ctx, b)
			if err != nil {
				j.Log.Error("job het han loi", "bucket", b.Name, "err", err)
				next[b.Name] = j.now().Add(time.Minute)
				continue
			}
			next[b.Name] = j.now().Add(iv)
			if !st.Skipped && (st.Days > 0 || st.Windows > 0) {
				j.Log.Info("job het han xong", "bucket", b.Name, "ngay", st.Days, "cua_so", st.Windows,
					"object_index", st.IndexObjects, "blob", st.Blobs, "khong_ton_tai", st.Missing, "thoi_gian", st.Duration)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type window struct {
	key string
	w   string
	sv  index.SeqValue
	ins string
}

// RunBucket chay mot lan cho mot bucket.
func (j *Job) RunBucket(parent context.Context, b *config.Bucket) (Stats, error) {
	start := time.Now()
	var st Stats
	ttl := j.LockTTL
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	man := index.ManifestName(b.Name)
	err := j.Index.LockExclusive(parent, man, lockName, j.Instance, "expiry", ttl)
	if errors.Is(err, radosx.ErrBusy) {
		st.Skipped = true
		return st, nil
	}
	if err != nil {
		return st, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() { // gia han lock; mat lock thi dung ngay
		tk := time.NewTicker(ttl / 3)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				if err := j.Index.LockExclusive(ctx, man, lockName, j.Instance, "expiry", ttl); err != nil {
					j.Log.Error("mat lock job het han", "bucket", b.Name, "err", err)
					cancel()
					return
				}
			}
		}
	}()
	defer j.Index.Unlock(context.Background(), man, lockName, j.Instance)

	// Moc: hien tai tru N ngay, tru them khoang dem (lech dong ho giua cac instance + lo dang ghi do).
	// Object trong blob cua cua so W co mtime < ket thuc W, va GET da tra 404 sau mtime + N ngay,
	// nen xoa blob tai ket thuc W + N ngay + dem la an toan. Rule hien tai cua bucket.
	cutoff := j.now().Add(-b.Retention() - grace(b))
	var days []string
	var wins []window
	after := ""
	for {
		n := 0
		err := j.Index.OmapList(ctx, man, after, "", 1000, func(k string, v []byte) {
			n++
			after = k
			if d, ok := strings.CutPrefix(k, index.DayPrefix); ok {
				// Entry cua ngay D co mtime toi da D+2 ngay (ngay trong key lech <= 1 ngay so voi luc ghi).
				if t, err := time.ParseInLocation("20060102", d, time.UTC); err == nil && !t.Add(48*time.Hour).After(cutoff) {
					days = append(days, d)
				}
				return
			}
			w, ins, ok := index.ParseWindowKey(k)
			if !ok {
				return
			}
			_, wend, err := blob.WindowRange(w)
			sv, err2 := index.UnmarshalSeq(v)
			if err == nil && err2 == nil && !wend.After(cutoff) {
				wins = append(wins, window{key: k, w: w, sv: sv, ins: ins})
			}
		})
		if err != nil {
			return st, err
		}
		if n < 1000 {
			break
		}
	}
	if len(days) == 0 && len(wins) == 0 {
		st.Duration = time.Since(start)
		return st, nil
	}
	conc := j.DeleteConcurrency
	if conc <= 0 {
		conc = 32
	}
	var idxN, blobN, missN atomic.Int64
	del := func(g *errgroup.Group, gctx context.Context, p *radosx.Pool, oid string, ctr *atomic.Int64) {
		g.Go(func() error {
			err := p.Remove(gctx, oid)
			switch {
			case err == nil:
				ctr.Add(1)
			case errors.Is(err, radosx.ErrNotFound): // lam lai sau khi chet giua chung
				missN.Add(1)
			default:
				return fmt.Errorf("xoa %s: %w", oid, err)
			}
			return nil
		})
	}

	// 1. Object index va danh sach source cua cac ngay qua han.
	for _, d := range days {
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(conc)
		sources := index.SourcesName(b.Name, d)
		start := ""
		for {
			n := 0
			err := j.Index.OmapList(ctx, sources, start, "", 1000, func(source string, _ []byte) {
				n++
				start = source
				del(g, gctx, j.Index, index.ObjectName(b.Name, d, source), &idxN)
			})
			if errors.Is(err, radosx.ErrNotFound) {
				break
			}
			if err != nil {
				g.Wait()
				return st, err
			}
			if n < 1000 {
				break
			}
		}
		if err := g.Wait(); err != nil {
			return st, err
		}
		if err := j.Index.Remove(ctx, sources); err != nil && !errors.Is(err, radosx.ErrNotFound) {
			return st, err
		}
	}
	j.fail("expiry.after_index")

	// 2. Blob cua cac cua so qua han: suy ten tu seq 0 toi seq cuoi trong manifest.
	if len(wins) > 0 {
		pool, _, err := j.Data.Get(ctx, b.DataPool)
		if err != nil {
			return st, err
		}
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(conc)
		for _, w := range wins {
			for seq := uint32(0); seq <= w.sv.Seq; seq++ {
				oid := blob.Name(b.Name, w.w, w.ins, seq)
				if j.WAL != nil && b.Ack == "ssd" {
					// WAL truoc, blob sau: khong de nguoi khoi phuc tao lai blob tu WAL da bi bo roi.
					g.Go(func() error {
						if err := j.WAL.Remove(gctx, blob.WALName(oid)); err != nil && !errors.Is(err, radosx.ErrNotFound) {
							return fmt.Errorf("xoa %s: %w", blob.WALName(oid), err)
						}
						return nil
					})
				}
				del(g, gctx, pool, oid, &blobN)
			}
		}
		if err := g.Wait(); err != nil {
			return st, err
		}
	}
	j.fail("expiry.after_blobs")

	// 3. Khoa manifest, sau cung.
	var keys []string
	for _, d := range days {
		keys = append(keys, index.DayKey(d))
	}
	for _, w := range wins {
		keys = append(keys, w.key)
	}
	for i := 0; i < len(keys); i += 500 {
		e := min(i+500, len(keys))
		if err := j.Index.OmapRemove(ctx, man, keys[i:e]); err != nil {
			return st, err
		}
	}
	st.Days, st.Windows = len(days), len(wins)
	st.IndexObjects, st.Blobs, st.Missing = idxN.Load(), blobN.Load(), missN.Load()
	st.Duration = time.Since(start)
	return st, nil
}
