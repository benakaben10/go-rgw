package config

import (
	"strings"
	"testing"
	"time"
)

func TestWALFlushKnobsValidation(t *testing.T) {
	w := WAL{FlushBytes: 1, FlushInterval: 1, MaxPendingBytes: 1, PendingWait: 1, LockTTL: time.Second, RecoverInterval: 1}
	if err := w.validate(); err != nil {
		t.Fatal(err)
	}
	w.FlushParallel = -1
	if w.validate() == nil {
		t.Fatal("flush_parallel am phai bi tu choi")
	}
	w.FlushParallel, w.FlushMaxBytes = 4, -5
	if w.validate() == nil {
		t.Fatal("flush_max_bytes am phai bi tu choi")
	}
}

func TestAckValidation(t *testing.T) {
	base := Config{WAL: WAL{Pool: "pack.wal"}, Blob: BlobParams{ReplicaAlign: 4096}}
	mk := func(ack string) []Bucket {
		return []Bucket{{Name: "b", RetentionDays: 1, Window: "day", DataPool: "p", KeyPattern: "{source}/{yyyymmddhhmmss}/{rest}", Ack: ack}}
	}
	bs := mk("ssd")
	if err := validateBuckets(bs, base.SSDPrereq()); err != nil {
		t.Fatal(err)
	}
	if mk("")[0].Ack != "" {
		t.Fatal("setup")
	}
	bs = mk("")
	if err := validateBuckets(bs, nil); err != nil || bs[0].Ack != "hdd" {
		t.Fatalf("mac dinh phai la hdd: %v %q", err, bs[0].Ack)
	}
	if err := validateBuckets(mk("nvme"), nil); err == nil {
		t.Fatal("ack la gia tri la phai bi tu choi")
	}
	noPool := Config{Blob: BlobParams{ReplicaAlign: 4096}}
	if err := validateBuckets(mk("ssd"), noPool.SSDPrereq()); err == nil || !strings.Contains(err.Error(), "wal.pool") {
		t.Fatalf("thieu wal.pool phai bi tu choi: %v", err)
	}
	noAlign := Config{WAL: WAL{Pool: "pack.wal"}, Blob: BlobParams{ReplicaAlign: 0}}
	if err := validateBuckets(mk("ssd"), noAlign.SSDPrereq()); err == nil || !strings.Contains(err.Error(), "replica_align") {
		t.Fatalf("thieu replica_align phai bi tu choi: %v", err)
	}
	if err := validateBuckets(mk("hdd"), noPool.SSDPrereq()); err != nil {
		t.Fatalf("hdd khong can wal: %v", err)
	}
}

func TestWALValidate(t *testing.T) {
	ok := WAL{FlushBytes: 1, FlushInterval: time.Second, MaxPendingBytes: 1, PendingWait: time.Second, LockTTL: time.Second, RecoverInterval: time.Second}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	bad := ok
	bad.LockTTL = time.Millisecond
	if bad.validate() == nil {
		t.Fatal("lock_ttl nho phai bi tu choi")
	}
}

func TestDevConfigLoads(t *testing.T) {
	t.Setenv("PACKGW_RGW_ADMIN_SECRET_KEY", "x")
	c, err := Load("../../deploy/dev/packgw.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ssd := 0
	for _, b := range c.Buckets {
		if b.Ack == "ssd" {
			ssd++
		}
	}
	if ssd != 3 || c.WAL.Pool != "pack.wal" {
		t.Fatalf("ssd=%d pool=%q", ssd, c.WAL.Pool)
	}
}
