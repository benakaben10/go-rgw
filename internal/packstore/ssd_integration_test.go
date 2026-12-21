//go:build integration

package packstore_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
)

// Can pool pack.wal (replica 3, SSD) va pack.data.rep3 (WAL_POOL doi duoc ten pool WAL).
func walPool(t *testing.T, e *env) *radosx.Pool {
	t.Helper()
	name := os.Getenv("WAL_POOL")
	if name == "" {
		name = "pack.wal"
	}
	p, err := e.conn.OpenPool(name, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ssdStore(e *env, inst string, wal *radosx.Pool) *packstore.Store {
	st := &packstore.Store{Index: e.idx, Data: e.pools, Instance: inst, WAL: wal}
	st.Blobs = &blob.Manager{Instance: inst, Seqs: st, Params: blob.Params{
		BatchWait: 2 * time.Millisecond, ReplicaAlign: 4096,
		WAL: blob.WALParams{FlushBytes: 1 << 20, FlushInterval: 300 * time.Millisecond, LockTTL: 10 * time.Second},
	}}
	e.closers = append(e.closers, st.Blobs.Close)
	return st
}

// PUT ack: ssd roi GET ngay (doc qua WAL hoac HDD), sau Close blob HDD day du va WAL bi xoa.
func TestSSDPutGetFlush(t *testing.T) {
	e := setup(t)
	wal := walPool(t, e)
	b := bucket(t, "pack.data.rep3", "day", 45)
	b.Ack = "ssd"
	st := ssdStore(e, "gwSSD", wal)
	ctx := context.Background()
	day := time.Now().UTC().Format("20060102150405")
	want := map[string][]byte{}
	for i := 0; i < 20; i++ {
		key := fmt.Sprintf("obj-001/%s/%04d.bin", day, i)
		k, _ := b.Pattern.Parse(key)
		data := bytes.Repeat([]byte(key), 100+i*13)
		want[key] = data
		if err := st.Put(ctx, b, k, obj(data, time.Now())); err != nil {
			t.Fatal(err)
		}
		got, err := get(t, st, b, key)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("GET ngay sau PUT %s: %v", key, err)
		}
	}
	st.Blobs.Close()
	names, err := wal.ListPrefix(blob.WALPrefix + "blob." + b.Name + ".")
	if err != nil || len(names) != 0 {
		t.Fatalf("WAL con sot sau Close: %v %v", names, err)
	}
	for key, data := range want {
		got, err := get(t, st, b, key)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("GET %s sau flush: %v", key, err)
		}
	}
}

// Khoi phuc: dat san mot WAL mo coi (chu da chet, khong giu khoa) roi chay Recoverer; blob HDD phai
// quet ra du ban ghi va WAL bi xoa.
func TestSSDRecoverOrphanWAL(t *testing.T) {
	e := setup(t)
	wal := walPool(t, e)
	b := bucket(t, "pack.data.rep3", "day", 45)
	b.Ack = "ssd"
	ctx := context.Background()
	hdd, _, err := e.pools.Get(ctx, b.DataPool)
	if err != nil {
		t.Fatal(err)
	}
	window := blob.Window(time.Now(), false)
	blobOid := blob.Name(b.Name, window, "gwDead-l0", 0)
	var raw []byte
	const n = 5
	for i := 0; i < n; i++ {
		r := &blob.Record{Key: fmt.Sprintf("obj-001/20261212000000/%d", i), Data: bytes.Repeat([]byte{byte(i + 1)}, 3000+i), MTime: time.Now(), CRC32C: 0}
		raw, _ = blob.Encode(raw, r)
		raw = append(raw, make([]byte, blob.PaddedLen(uint64(len(raw)), 4096)-uint64(len(raw)))...)
	}
	if err := wal.WriteAt(ctx, blob.WALName(blobOid), raw, 0); err != nil {
		t.Fatal(err)
	}
	// Mot phan da flush truoc khi chet: kiem tra idempotent.
	if err := hdd.WriteAt(ctx, blobOid, raw[:4096*2], 0); err != nil {
		t.Fatal(err)
	}
	rec := &packstore.Recoverer{WAL: wal, Buckets: config.NewBuckets([]config.Bucket{*b}), Instance: "gwRec", LockTTL: 10 * time.Second,
		Stats: &blob.Stats{}, Log: slog.Default(),
		Pool: func(ctx context.Context, name string) (blob.BlobStore, error) {
			p, _, err := e.pools.Get(ctx, name)
			return p, err
		}}
	for i := 0; i < 2; i++ { // hai lan: lan hai khong lam gi
		if _, err := rec.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	size, _, err := hdd.Stat(ctx, blobOid)
	if err != nil || size != uint64(len(raw)) {
		t.Fatalf("blob HDD: size=%d err=%v muon %d", size, err, len(raw))
	}
	found := 0
	_, err = blob.Scan(func(off uint64, buf []byte) (int, error) { return hdd.Read(ctx, blobOid, buf, off) }, size, 4096, false, func(blob.ScannedRecord) error { found++; return nil })
	if err != nil || found != n {
		t.Fatalf("quet thay %d ban ghi (err %v), muon %d", found, err, n)
	}
	if ok, _ := wal.Exists(ctx, blob.WALName(blobOid)); ok {
		t.Fatal("WAL phai bi xoa")
	}
	hdd.Remove(ctx, blobOid)
}
