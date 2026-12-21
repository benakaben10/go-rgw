//go:build integration

package packstore_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/expiry"
	"packgw/internal/index"
	"packgw/internal/keyparse"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

type env struct {
	closers []func()
	conn    *radosx.Conn
	idx     *radosx.Pool
	pools   *packstore.Pools
}

func setup(t *testing.T) *env {
	t.Helper()
	c, err := radosx.Connect(radosx.Config{ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := c.OpenPool("pack.index", 4)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{conn: c, idx: ip, pools: &packstore.Pools{Conn: c, BalanceReads: true}}
	t.Cleanup(func() { // dung writer truoc khi dong ket noi
		for _, f := range e.closers {
			f()
		}
		c.Close()
	})
	return e
}

func (e *env) store(inst string, now func() time.Time) *packstore.Store {
	st := &packstore.Store{Index: e.idx, Data: e.pools, Instance: inst, Now: now}
	st.Blobs = &blob.Manager{Instance: inst, Seqs: st, Params: blob.Params{BatchWait: 2 * time.Millisecond}}
	e.closers = append(e.closers, st.Blobs.Close)
	return st
}

func bucket(t *testing.T, pool, window string, days int) *config.Bucket {
	p, err := keyparse.Compile("{source}/{yyyymmddhhmmss}/{rest}")
	if err != nil {
		t.Fatal(err)
	}
	return &config.Bucket{Name: fmt.Sprintf("it%d", time.Now().UnixNano()), RetentionDays: days, Window: window,
		DataPool: pool, Dedupe: "check", Pattern: p}
}

func obj(data []byte, mt time.Time) s3api.PutObject {
	return s3api.PutObject{Body: data, MD5: md5.Sum(data), CRC32C: crc32.Checksum(data, blob.CRCTable), ModTime: mt}
}

func get(t *testing.T, st *packstore.Store, b *config.Bucket, key string) ([]byte, error) {
	k, err := b.Pattern.Parse(key)
	if err != nil {
		t.Fatal(err)
	}
	info, err := st.Stat(context.Background(), b, k)
	if err != nil {
		return nil, err
	}
	return st.ReadRange(context.Background(), b, info, 0, info.Size)
}

// M2: PUT/GET theo key, chong ghi de, hai instance ghi song song khong mat entry.
func TestPutGetDedupeAndConcurrentWriters(t *testing.T) {
	for _, pool := range []string{"pack.data.ec42", "pack.data.rep3"} {
		t.Run(pool, func(t *testing.T) {
			e := setup(t)
			b := bucket(t, pool, "day", 45)
			now := time.Now
			a, c := e.store("gwA", now), e.store("gwB", now)
			day := time.Now().UTC().Format("20060102150405")
			ctx := context.Background()
			const sources, per = 8, 60
			var wg sync.WaitGroup
			var mu sync.Mutex
			results := map[string][2]error{}
			for source := 0; source < sources; source++ {
				for i := 0; i < per; i++ {
					key := fmt.Sprintf("obj-%03d/%s/%04d.bin", source, day, i)
					k, _ := b.Pattern.Parse(key)
					data := bytes.Repeat([]byte(key), 50+i)
					for w, st := range []*packstore.Store{a, c} {
						wg.Add(1)
						go func(w int, st *packstore.Store) {
							defer wg.Done()
							err := st.Put(ctx, b, k, obj(data, time.Now()))
							mu.Lock()
							r := results[key]
							r[w] = err
							results[key] = r
							mu.Unlock()
						}(w, st)
					}
				}
			}
			wg.Wait()
			for key, r := range results {
				if r[0] != nil || r[1] != nil {
					t.Fatalf("%s: hai instance cung noi dung phai deu thanh cong: %v %v", key, r[0], r[1])
				}
				got, err := get(t, a, b, key)
				if err != nil || !bytes.Equal(got, bytes.Repeat([]byte(key), len(got)/len(key))) || len(got) == 0 {
					t.Fatalf("%s doc lai sai: %v", key, err)
				}
			}
			// Dem entry: moi key dung mot entry.
			total := 0
			for source := 0; source < sources; source++ {
				err := e.idx.OmapList(ctx, index.ObjectName(b.Name, day[:8], fmt.Sprintf("obj-%03d", source)), "", "", 100000, func(string, []byte) { total++ })
				if err != nil {
					t.Fatal(err)
				}
			}
			if total != sources*per {
				t.Fatalf("so entry %d, muon %d", total, sources*per)
			}
			// Ghi de khac noi dung: 412. Cung noi dung: thanh cong.
			key := fmt.Sprintf("obj-000/%s/0000.bin", day)
			k, _ := b.Pattern.Parse(key)
			if err := c.Put(ctx, b, k, obj([]byte("khac"), time.Now())); !errors.Is(err, s3api.ErrPreconditionFailed) {
				t.Fatalf("ghi de khac md5 phai 412, nhan %v", err)
			}
			// Range read giua object.
			info, _ := a.Stat(ctx, b, k)
			part, err := a.ReadRange(ctx, b, info, 3, 10)
			full := bytes.Repeat([]byte(key), 50)
			if err != nil || !bytes.Equal(part, full[3:13]) {
				t.Fatalf("range sai: %q %v", part, err)
			}
			// Key lech qua mot ngay: tu choi.
			old, _ := b.Pattern.Parse("obj-000/20200101000000/x.bin")
			if err := a.Put(ctx, b, old, obj([]byte("x"), time.Now())); !errors.Is(err, s3api.ErrInvalidKeyDate) {
				t.Fatalf("key qua cu phai bi tu choi: %v", err)
			}
		})
	}
}

// M3: job het han xoa index, danh sach source, blob va khoa manifest; chay lai an toan
// khi chet giua chung; GET tra 404 cho object qua han du blob chua xoa.
func TestExpiry(t *testing.T) {
	e := setup(t)
	b := bucket(t, "pack.data.ec42", "hour", 1)
	ctx := context.Background()
	// Ghi "4 ngay truoc", 03:00-05:00 UTC: ca ba cua so gio nam trong mot ngay UTC. Muc ngay cua job xoa khi
	// D + 48 gio <= bay gio - luu - dem (key ngay lech <= 1 ngay), nen moc co dinh -72 gio tinh tu gio hien tai
	// bat qua nua dem UTC (22:00-01:00 UTC) va test hong theo gio chay chu khong theo code.
	d0 := time.Now().UTC().Truncate(24 * time.Hour).Add(-4*24*time.Hour + 3*time.Hour)
	clock := d0
	st := e.store("gwX", func() time.Time { return clock })
	var keys []string
	for h := 0; h < 3; h++ {
		clock = d0.Add(time.Duration(h) * time.Hour)
		for source := 0; source < 4; source++ {
			key := fmt.Sprintf("obj-%d/%s/%d.bin", source, clock.Format("20060102150405"), h)
			k, _ := b.Pattern.Parse(key)
			if err := st.Put(ctx, b, k, obj([]byte(key), clock)); err != nil {
				t.Fatal(err)
			}
			keys = append(keys, key)
		}
	}
	// Mot object moi (hom nay), khong duoc xoa.
	clock = time.Now()
	fresh := fmt.Sprintf("obj-0/%s/fresh.bin", clock.UTC().Format("20060102150405"))
	fk, _ := b.Pattern.Parse(fresh)
	if err := st.Put(ctx, b, fk, obj([]byte("fresh"), clock)); err != nil {
		t.Fatal(err)
	}
	// Qua han luu: GET 404 truoc khi job chay.
	if _, err := get(t, st, b, keys[0]); !errors.Is(err, s3api.ErrNoSuchKey) {
		t.Fatalf("object qua han phai 404: %v", err)
	}
	pool, _, _ := e.pools.Get(ctx, b.DataPool)
	blobName := blob.Name(b.Name, blob.Window(d0, true), blob.LaneID("gwX", 0), 0)
	if _, _, err := pool.Stat(ctx, blobName); err != nil {
		t.Fatalf("blob phai con truoc khi job chay: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	job := &expiry.Job{Index: e.idx, Data: e.pools, Buckets: config.NewBuckets(nil), Instance: "gwX", Log: log, DeleteConcurrency: 4}
	// Chet giua chung (sau khi xoa index, truoc khi xoa blob), roi chay lai.
	job.Fail = func(p string) {
		if p == "expiry.after_index" {
			panic("kill")
		}
	}
	func() {
		defer func() { recover() }()
		job.RunBucket(ctx, b)
	}()
	if _, _, err := pool.Stat(ctx, blobName); err != nil {
		t.Fatalf("blob van con sau lan chay bi kill: %v", err)
	}
	// Lock cua lan chet giua chung van con: chinh instance do (cung cookie) chay lai duoc.
	job.Fail = nil
	stt, err := job.RunBucket(ctx, b)
	if err != nil || stt.Skipped {
		t.Fatalf("chay lai: %+v %v", stt, err)
	}
	t.Logf("ket qua: %+v", stt)
	if _, _, err := pool.Stat(ctx, blobName); !errors.Is(err, radosx.ErrNotFound) {
		t.Fatalf("blob phai bi xoa: %v", err)
	}
	for _, k := range keys {
		pk, _ := b.Pattern.Parse(k)
		if _, err := e.idx.OmapGet(ctx, index.ObjectName(b.Name, pk.Day(), pk.Source), nil); err != nil {
			t.Fatal(err)
		}
		v, _ := e.idx.OmapGet(ctx, index.ObjectName(b.Name, pk.Day(), pk.Source), nil)
		if v.Exists {
			t.Fatalf("object index cua %s phai bi xoa", k)
		}
	}
	if got, err := get(t, st, b, fresh); err != nil || string(got) != "fresh" {
		t.Fatalf("object moi khong duoc xoa: %q %v", got, err)
	}
	if stt.Blobs < 3 {
		t.Fatalf("phai xoa it nhat 3 blob (3 cua so gio), xoa %d", stt.Blobs)
	}
}

// Khoang dem truoc khi xoa blob la min(cua so, 1 gio): blob cua cua so W bi xoa o lan chay dau tien
// sau (ket thuc W + N ngay + 1 gio), ca voi cua so ngay lan cua so gio. Truoc moc do blob phai con.
func TestExpiryGrace(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, win := range []string{"day", "hour"} {
		t.Run(win, func(t *testing.T) {
			b := bucket(t, "pack.data.rep3", win, 1)
			d0 := time.Now().UTC().Add(-96 * time.Hour).Truncate(24 * time.Hour).Add(30 * time.Minute) // dau cua so
			st := e.store("gwG"+win, func() time.Time { return d0 })
			key := fmt.Sprintf("obj-0/%s/a.bin", d0.Format("20060102150405"))
			k, _ := b.Pattern.Parse(key)
			if err := st.Put(ctx, b, k, obj([]byte(key), d0)); err != nil {
				t.Fatal(err)
			}
			st.Blobs.Close()
			pool, _, _ := e.pools.Get(ctx, b.DataPool)
			blobs := func() int {
				n, err := pool.CountPrefix("blob." + b.Name + ".")
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			_, wend, err := blob.WindowRange(blob.Window(d0, win == "hour"))
			if err != nil {
				t.Fatal(err)
			}
			due := wend.Add(b.Retention()).Add(time.Hour)
			clock := due.Add(-time.Minute)
			job := &expiry.Job{Index: e.idx, Data: e.pools, Buckets: config.NewBuckets(nil), Instance: "gwG" + win, Log: log,
				DeleteConcurrency: 4, Now: func() time.Time { return clock }}
			if stt, err := job.RunBucket(ctx, b); err != nil || blobs() != 1 {
				t.Fatalf("truoc moc (ket thuc cua so + luu + 1 gio) blob phai con: %+v %v con %d", stt, err, blobs())
			}
			clock = due
			if stt, err := job.RunBucket(ctx, b); err != nil || stt.Blobs != 1 || blobs() != 0 {
				t.Fatalf("tai moc blob phai bi xoa: %+v %v con %d", stt, err, blobs())
			}
		})
	}
}
