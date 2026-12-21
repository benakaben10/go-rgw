package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"packgw/internal/blob/walfake"
	"packgw/internal/radosx"
)

type nopRec struct{}

func (nopRec) RecordSeq(context.Context, string, string, string, uint32, uint64) error { return nil }

const wbucket, wwin = "bk", "20261212"

type env struct {
	hdd, wal *walfake.Pool
	m        *Manager
	end      time.Time
}

func newEnv(t *testing.T, instance string, p Params) *env {
	t.Helper()
	return newEnvOn(t, instance, p, walfake.New(), walfake.New())
}

func newEnvOn(t *testing.T, instance string, p Params, hdd, wal *walfake.Pool) *env {
	t.Helper()
	if p.BatchWait == 0 {
		p.BatchWait = time.Millisecond
	}
	if p.WAL.RetryMin == 0 {
		p.WAL.RetryMin, p.WAL.RetryMax = 5*time.Millisecond, 20*time.Millisecond
	}
	if p.OpTimeout == 0 {
		p.OpTimeout = 2 * time.Second
	}
	p.ReplicaAlign = 4096
	e := &env{hdd: hdd, wal: wal, m: &Manager{Instance: instance, Seqs: nopRec{}, Params: p}, end: time.Now().Add(time.Hour)}
	return e
}

func (e *env) put(ctx context.Context, key string, data []byte) (Location, error) {
	return e.m.WriteSSD(ctx, e.hdd, e.wal, 0, wbucket, wwin, e.end, rec(key, data))
}

func (e *env) blobOid(l Location) string { return Name(wbucket, wwin, l.Instance, l.Seq) }

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("het gio cho: %s", what)
}

func payload(i, n int) []byte { return bytes.Repeat([]byte{byte('a' + i%26)}, n) }

// scanAll quet blob va tra so ban ghi doc duoc (crc dung).
func scanAll(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	_, err := Scan(func(off uint64, buf []byte) (int, error) { return copy(buf, b[off:]), nil }, uint64(len(b)), 4096, true, func(r ScannedRecord) error {
		if !r.DataOK {
			t.Errorf("crc sai %s", r.Key)
		}
		out[r.Key] = append([]byte(nil), b[r.DataOffset:r.DataOffset+uint64(r.DataLen)]...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSSDAckBeforeHDD(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushInterval: 20 * time.Millisecond, CloseTimeout: 200 * time.Millisecond}})
	block := make(chan struct{})
	e.hdd.SetBlock(block) // HDD "chet" han: moi ghi HDD cho mai
	data := payload(1, 5000)
	l, err := e.put(context.Background(), "k1", data)
	if err != nil {
		t.Fatalf("PUT phai ack sau WAL du HDD bi chan: %v", err)
	}
	if n := e.hdd.Ops("write_at"); n != 0 && len(e.hdd.Writes()) != 0 {
		t.Fatalf("khong duoc co ghi HDD nao truoc ack: %d", n)
	}
	wal, ok := e.wal.Bytes(WALName(e.blobOid(l)))
	if !ok || !bytes.Equal(wal[l.Offset:l.Offset+uint64(l.Length)], data) {
		t.Fatal("WAL phai chua du lieu tai dung offset")
	}
	if e.m.PendingBytes() == 0 {
		t.Fatal("byte cho flush phai > 0")
	}
	close(block)
	waitFor(t, "flush", func() bool { return e.m.PendingBytes() == 0 })
	b, _ := e.hdd.Bytes(e.blobOid(l))
	if !bytes.Equal(b[l.Offset:l.Offset+uint64(l.Length)], data) {
		t.Fatal("HDD sai sau flush")
	}
	e.m.Close()
}

func TestFlushByBytesAndInterval(t *testing.T) {
	// flush_bytes: moi ~9000 byte (padded 12288) > 10000 -> flush sau 1 lo; interval rat dai.
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 10000, FlushInterval: time.Hour}})
	var l Location
	for i := 0; i < 3; i++ {
		var err error
		if l, err = e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 9000)); err != nil {
			t.Fatal(err)
		}
		i := i
		waitFor(t, "flush theo byte", func() bool { return e.m.PendingBytes() == 0 && len(e.hdd.Writes()) == i+1 })
	}
	off := uint64(0)
	for i, w := range e.hdd.Writes() { // moi dot: ghi lien tuc dung offset
		if w.Off != off || w.Len != 12288 {
			t.Fatalf("dot %d: %+v, muon off=%d len=12288", i, w, off)
		}
		off += uint64(w.Len)
	}
	if b, _ := e.hdd.Bytes(e.blobOid(l)); uint64(len(b)) != off {
		t.Fatalf("kich thuoc blob %d != moc flush %d", len(b), off)
	}
	e.m.Close()

	// flush_interval: flush_bytes rat lon, chi flush khi qua han.
	e = newEnv(t, "gw2", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 60 * time.Millisecond}})
	t0 := time.Now()
	l, err := e.put(context.Background(), "x", payload(1, 100))
	if err != nil {
		t.Fatal(err)
	}
	if len(e.hdd.Writes()) != 0 {
		t.Fatal("chua den han flush")
	}
	waitFor(t, "flush theo interval", func() bool { return len(e.hdd.Writes()) == 1 })
	if time.Since(t0) < 50*time.Millisecond {
		t.Fatalf("flush qua som: %v", time.Since(t0))
	}
	if w := e.hdd.Writes()[0]; w.Off != 0 || w.Len != 4096 {
		t.Fatalf("%+v", w)
	}
	e.m.Close()
}

func TestFlushIsOneWritePerRound(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 150 * time.Millisecond}})
	for i := 0; i < 5; i++ {
		if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "flush", func() bool { return len(e.hdd.Writes()) > 0 })
	e.m.Close()
	ws := e.hdd.Writes()
	if len(ws) != 1 || ws[0].Off != 0 || ws[0].Len != 5*4096 {
		t.Fatalf("muon 1 lan ghi lien tuc 5 lo, duoc %+v", ws)
	}
}

func TestCloseFlushesAndRemovesWAL(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour}})
	var ls []Location
	for i := 0; i < 4; i++ {
		l, err := e.put(context.Background(), fmt.Sprintf("c/20261212000000/%d", i), payload(i, 2000))
		if err != nil {
			t.Fatal(err)
		}
		ls = append(ls, l)
	}
	e.m.Close()
	b, ok := e.hdd.Bytes(e.blobOid(ls[0]))
	if !ok || len(scanAll(t, b)) != 4 {
		t.Fatalf("HDD phai co du 4 ban ghi sau Close")
	}
	if names, _ := e.wal.ListPrefix("wal."); len(names) != 0 {
		t.Fatalf("WAL con sot: %v", names)
	}
	if e.m.PendingBytes() != 0 || e.m.gate.inUse() != 0 {
		t.Fatal("con byte cho")
	}
}

func TestRollFlushesOldBlobAndRemovesItsWAL(t *testing.T) {
	e := newEnv(t, "gw1", Params{MaxBlob: 8192, WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour}})
	var first Location
	for i := 0; i < 3; i++ {
		l, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = l
		}
	}
	// blob 0 da roll (2 lo x 4096 = 8192 >= MaxBlob): flush het va xoa WAL cua no ngay.
	waitFor(t, "WAL blob cu bi xoa", func() bool { _, ok := e.wal.Bytes(WALName(e.blobOid(first))); return !ok })
	b, _ := e.hdd.Bytes(e.blobOid(first))
	if len(b) != 8192 {
		t.Fatalf("blob 0 dai %d", len(b))
	}
	e.m.Close()
}

func TestRecoverAfterCrash(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	p := Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour, LockTTL: time.Second, CloseTimeout: 100 * time.Millisecond}}
	a := newEnvOn(t, "gwA", p, hdd, wal)
	want := map[string][]byte{}
	var l Location
	for i := 0; i < 6; i++ {
		k := fmt.Sprintf("c/20261212000000/%d", i)
		want[k] = payload(i, 1500+i*700)
		var err error
		if l, err = a.put(context.Background(), k, want[k]); err != nil {
			t.Fatal(err)
		}
	}
	// "Chet": HDD khong ghi duoc, Close het han -> flusher bi huy, WAL con lai.
	hdd.SetFail(func(string, uint64, int) error { return errors.New("hdd chet") })
	a.m.Close()
	if _, ok := hdd.Bytes(a.blobOid(l)); ok {
		t.Fatal("blob HDD khong duoc co du lieu")
	}
	walOid := WALName(a.blobOid(l))
	if _, ok := wal.Bytes(walOid); !ok {
		t.Fatal("WAL phai con de khoi phuc")
	}
	hdd.SetFail(nil)

	// Gateway moi khoi phuc.
	res, n, err := RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: "gwB-rec", TTL: time.Second, Chunk: 4096})
	if err != nil || res != RecoverRecovered || n == 0 {
		t.Fatalf("recover: %v %v %d", res, err, n)
	}
	b, _ := hdd.Bytes(a.blobOid(l))
	got := scanAll(t, b)
	if len(got) != len(want) {
		t.Fatalf("quet duoc %d ban ghi, muon %d", len(got), len(want))
	}
	for k, v := range want {
		if !bytes.Equal(got[k], v) {
			t.Fatalf("ban ghi %s sai", k)
		}
	}
	if _, ok := wal.Bytes(walOid); ok {
		t.Fatal("WAL phai bi xoa")
	}
	// Chay lan hai: khong con gi, khong loi, blob khong doi.
	res, _, err = RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: "gwB-rec", TTL: time.Second})
	if err != nil || res != RecoverGone {
		t.Fatalf("lan 2: %v %v", res, err)
	}
	if b2, _ := hdd.Bytes(a.blobOid(l)); !bytes.Equal(b, b2) {
		t.Fatal("blob doi sau lan 2")
	}
}

func TestRecoverIdempotentPartial(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	a := newEnvOn(t, "gwA", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour, CloseTimeout: 100 * time.Millisecond}}, hdd, wal)
	var l Location
	for i := 0; i < 5; i++ {
		var err error
		if l, err = a.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 2500)); err != nil {
			t.Fatal(err)
		}
	}
	hdd.SetFail(func(string, uint64, int) error { return errors.New("x") })
	a.m.Close()
	hdd.SetFail(nil)
	walOid := WALName(a.blobOid(l))
	full, _ := wal.Bytes(walOid)
	// Crash giua khoi phuc: HDD moi co 2 lo dau (va WAL con nguyen).
	hdd.Put(a.blobOid(l), full[:2*4096])
	if _, _, err := RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: "r", TTL: time.Second}); err != nil {
		t.Fatal(err)
	}
	if b, _ := hdd.Bytes(a.blobOid(l)); !bytes.Equal(b, full) {
		t.Fatal("blob phai bang WAL")
	}
}

func TestConcurrentRecoverersOnlyOneWorks(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	a := newEnvOn(t, "gwA", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour, CloseTimeout: 100 * time.Millisecond}}, hdd, wal)
	l, err := a.put(context.Background(), "k", payload(1, 3000))
	if err != nil {
		t.Fatal(err)
	}
	hdd.SetFail(func(string, uint64, int) error { return errors.New("x") })
	a.m.Close()
	hdd.SetFail(nil)
	walOid := WALName(a.blobOid(l))
	var wg sync.WaitGroup
	var recovered, bad atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, n, err := RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: fmt.Sprintf("r%d", i), TTL: time.Second})
			switch {
			case err != nil:
				bad.Add(1)
			case res == RecoverRecovered && n > 0: // ke den lam that; n=0: toi sau khi xong, chi don object rong
				recovered.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if recovered.Load() != 1 || bad.Load() != 0 {
		t.Fatalf("recovered=%d loi=%d", recovered.Load(), bad.Load())
	}
	if len(hdd.Writes()) != 1 {
		t.Fatalf("HDD bi ghi %d lan", len(hdd.Writes()))
	}
}

func TestLiveOwnerNotRobbed(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	a := newEnvOn(t, "gwA", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour, LockTTL: 300 * time.Millisecond}}, hdd, wal)
	l, err := a.put(context.Background(), "k", payload(1, 3000))
	if err != nil {
		t.Fatal(err)
	}
	walOid := WALName(a.blobOid(l))
	time.Sleep(700 * time.Millisecond) // > 2 TTL: chi song nho gia han
	res, _, err := RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: "r", TTL: time.Second})
	if err != nil || res != RecoverBusy {
		t.Fatalf("khong duoc cuop WAL cua chu song: %v %v", res, err)
	}
	a.m.Close()
	if _, ok := hdd.Bytes(a.blobOid(l)); !ok {
		t.Fatal("chu phai flush")
	}
}

func TestLeaseLapseStopsAckThenRecovererTakesOver(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	a := newEnvOn(t, "gwA", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 30 * time.Millisecond, LockTTL: 300 * time.Millisecond, CloseTimeout: 200 * time.Millisecond}}, hdd, wal)
	hdd.SetFail(func(string, uint64, int) error { return errors.New("hdd chet") }) // du lieu o lai WAL
	l1, err := a.put(context.Background(), "k1", payload(1, 3000))
	if err != nil {
		t.Fatal(err)
	}
	// A bi cach ly: khong gia han duoc. Sau TTL khong duoc ack nua.
	wal.Kill("gwA", true)
	time.Sleep(450 * time.Millisecond)
	if _, err := a.put(context.Background(), "k2", payload(2, 3000)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("khong duoc ack khi khong con chac giu khoa: %v", err)
	}
	walOid := WALName(a.blobOid(l1))
	hdd.SetFail(nil)
	res, n, err := RecoverWAL(context.Background(), wal, hdd, walOid, RecoverOpts{Cookie: "r", TTL: time.Second})
	if err != nil || res != RecoverRecovered || n == 0 {
		t.Fatalf("nguoi khoi phuc phai lay duoc WAL het han: %v %v %d", res, err, n)
	}
	// A tro lai: roll sang blob moi, ack lai.
	wal.Kill("gwA", false)
	l3, err := a.put(context.Background(), "k3", payload(3, 3000))
	if err != nil || l3.Seq == l1.Seq {
		t.Fatalf("sau mat khoa phai roll sang blob moi: %+v %v", l3, err)
	}
	a.m.Close()
	b, _ := hdd.Bytes(a.blobOid(l1))
	// k2 (PUT bi tu choi) co the nam o duoi WAL nen duoc ghi xuong blob, nhung khong co index: chi k1 duoc tin.
	if got := scanAll(t, b); !bytes.Equal(got["k1"], payload(1, 3000)) {
		t.Fatalf("blob 0 thieu k1: %v", len(got))
	}
	if names, _ := wal.ListPrefix("wal."); len(names) != 0 {
		t.Fatalf("WAL con sot: %v", names)
	}
}

func TestLockStolenFlusherAbandonsWithoutDeletingWAL(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	a := newEnvOn(t, "gwA", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 20 * time.Millisecond, LockTTL: 300 * time.Millisecond}}, hdd, wal)
	hdd.SetFail(func(string, uint64, int) error { return errors.New("hdd chet") })
	l1, err := a.put(context.Background(), "k1", payload(1, 3000))
	if err != nil {
		t.Fatal(err)
	}
	walOid := WALName(a.blobOid(l1))
	wal.Kill("gwA", true)
	time.Sleep(450 * time.Millisecond)
	if err := wal.LockExclusive(context.Background(), walOid, WALLockName, "thief", "", time.Minute); err != nil {
		t.Fatal(err)
	}
	wal.Kill("gwA", false) // lan gia han tiep theo gap EBUSY: da mat khoa that su
	waitFor(t, "flusher bo", func() bool { return a.m.PendingBytes() == 0 })
	if _, ok := wal.Bytes(walOid); !ok {
		t.Fatal("mat khoa thi khong duoc xoa WAL")
	}
	if a.m.gate.inUse() != 0 {
		t.Fatalf("ngan sach con %d", a.m.gate.inUse())
	}
	a.m.Close()
	if _, ok := wal.Bytes(walOid); !ok {
		t.Fatal("WAL phai con cho nguoi khoi phuc")
	}
}

func TestWALWriteFailureRollsBlob(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: time.Hour}})
	var calls atomic.Int32
	e.wal.SetFail(func(oid string, off uint64, n int) error {
		if calls.Add(1) == 2 {
			return errors.New("wal loi")
		}
		return nil
	})
	l1, err := e.put(context.Background(), "k1", payload(1, 2000))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.put(context.Background(), "k2", payload(2, 2000)); err == nil {
		t.Fatal("loi ghi WAL phai lam PUT loi")
	}
	l3, err := e.put(context.Background(), "k3", payload(3, 2000))
	if err != nil || l3.Seq != l1.Seq+1 || l3.Offset != uint64(HeaderSize+2) {
		t.Fatalf("lo sau loi phai o blob moi: %+v %v", l3, err)
	}
	e.m.Close()
	b0, _ := e.hdd.Bytes(e.blobOid(l1))
	if got := scanAll(t, b0); len(got) != 1 || len(b0) != 4096 {
		t.Fatalf("blob 0: %d ban ghi, dai %d (muon 1, 4096)", len(got), len(b0))
	}
	b1, _ := e.hdd.Bytes(e.blobOid(l3))
	if got := scanAll(t, b1); len(got) != 1 {
		t.Fatalf("blob 1: %d ban ghi", len(got))
	}
	if e.m.gate.inUse() != 0 {
		t.Fatalf("ngan sach con %d", e.m.gate.inUse())
	}
}

func TestHDDTransientErrorRetries(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 20 * time.Millisecond}})
	var fails atomic.Int32
	e.hdd.SetFail(func(string, uint64, int) error {
		if fails.Add(1) <= 3 {
			return errors.New("hdd tam thoi")
		}
		return nil
	})
	data := payload(7, 3000)
	l, err := e.put(context.Background(), "k", data)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "da qua cac lan loi", func() bool { return fails.Load() >= 3 })
	if _, ok := e.wal.Bytes(WALName(e.blobOid(l))); !ok {
		t.Fatal("WAL khong duoc xoa khi chua flush xong")
	}
	waitFor(t, "flush thanh cong", func() bool { return e.m.PendingBytes() == 0 })
	b, _ := e.hdd.Bytes(e.blobOid(l))
	if !bytes.Equal(b[l.Offset:l.Offset+uint64(l.Length)], data) {
		t.Fatal("du lieu sai")
	}
	if e.m.stats.FlushErrors.Load() != 3 {
		t.Fatalf("flush errors = %d", e.m.stats.FlushErrors.Load())
	}
	e.m.Close()
}

func TestBackpressure(t *testing.T) {
	// Tran 8000 byte; moi ban ghi ~3000+: 2 ban ghi vua, ban ghi thu 3 phai cho.
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 1 << 30, FlushInterval: 10 * time.Millisecond, MaxPending: 8000, PendingWait: 400 * time.Millisecond, CloseTimeout: 100 * time.Millisecond}})
	block := make(chan struct{})
	e.hdd.SetBlock(block)
	for i := 0; i < 2; i++ {
		if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000)); err != nil {
			t.Fatal(err)
		}
	}
	// ctx huy trong luc cho.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	t0 := time.Now()
	_, err := e.put(ctx, "k2", payload(2, 3000))
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(t0) < 30*time.Millisecond {
		t.Fatalf("muon ctx het han sau khi cho, duoc %v sau %v", err, time.Since(t0))
	}
	// Cho qua lau -> ErrBackpressure.
	if _, err := e.put(context.Background(), "k2", payload(2, 3000)); !errors.Is(err, ErrBackpressure) {
		t.Fatalf("muon ErrBackpressure, duoc %v", err)
	}
	if e.m.stats.Backpressure.Load() < 2 {
		t.Fatalf("metric backpressure = %d", e.m.stats.Backpressure.Load())
	}
	// HDD song lai: PUT dang cho duoc qua.
	done := make(chan error, 1)
	go func() {
		_, err := e.put(context.Background(), "k3", payload(3, 3000))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(block)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PUT khong duoc giai phong khi flush xong")
	}
	e.m.Close()
	if e.m.gate.inUse() != 0 {
		t.Fatalf("ngan sach con %d", e.m.gate.inUse())
	}
}

func TestHDDModeNeverTouchesWAL(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}}
	wal := walfake.New()
	m := &Manager{Instance: "gw1", Seqs: st, Params: Params{BatchWait: time.Millisecond, ReplicaAlign: 4096}}
	for i := 0; i < 5; i++ {
		if _, err := m.Write(context.Background(), st, 0, "b", "20261212", time.Now().Add(time.Hour), rec("k", payload(i, 100))); err != nil {
			t.Fatal(err)
		}
	}
	m.Close()
	if wal.TotalOps() != 0 || m.PendingBytes() != 0 || m.gate.inUse() != 0 {
		t.Fatal("ack hdd khong duoc dung WAL")
	}
	for oid := range st.objs {
		if len(oid) >= 4 && oid[:4] == WALPrefix {
			t.Fatal("khong duoc tao object WAL")
		}
	}
}

func TestSSDNeedsAlign(t *testing.T) {
	m := &Manager{Instance: "gw1", Seqs: nopRec{}}
	defer m.Close()
	_, err := m.WriteSSD(context.Background(), walfake.New(), walfake.New(), 0, "b", "20261212", time.Now().Add(time.Hour), rec("k", []byte("v")))
	if !errors.Is(err, ErrNoWAL) {
		t.Fatalf("%v", err)
	}
}

func TestStaleWALSkipsSeq(t *testing.T) {
	hdd, wal := walfake.New(), walfake.New()
	// WAL con sot tu lan chay truoc cung ID (chua khoi phuc): khong duoc ghi de.
	wal.Put(WALName(Name(wbucket, wwin, LaneID("gw1", 0), 0)), payload(9, 4096))
	e := newEnvOn(t, "gw1", Params{}, hdd, wal)
	l, err := e.put(context.Background(), "k", payload(1, 100))
	if err != nil || l.Seq != 1 {
		t.Fatalf("phai sang seq 1: %+v %v", l, err)
	}
	e.m.Close()
	if b, _ := wal.Bytes(WALName(Name(wbucket, wwin, LaneID("gw1", 0), 0))); !bytes.Equal(b, payload(9, 4096)) {
		t.Fatal("WAL cu bi ghi de")
	}
}

func TestParseName(t *testing.T) {
	b, w, i, s, ok := ParseName(Name("my.bucket", "2026121200", "gw-1-l3", 7))
	if !ok || b != "my.bucket" || w != "2026121200" || i != "gw-1-l3" || s != 7 {
		t.Fatalf("%q %q %q %d %v", b, w, i, s, ok)
	}
	if _, _, _, _, ok := ParseName("junk"); ok {
		t.Fatal("phai tu choi")
	}
}

var _ = radosx.ErrBusy

// FlushMax: moi lan ghi HDD khong vuot flush_max_bytes (chi mot lo lon hon thi van di nguyen lo).
func TestFlushMaxBoundsWrites(t *testing.T) {
	e := newEnv(t, "gw1", Params{BatchBytes: 1, WAL: WALParams{FlushBytes: 4096, FlushMax: 16384, FlushInterval: 20 * time.Millisecond, MaxPending: 1 << 30}})
	block := make(chan struct{})
	e.hdd.SetBlock(block)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	close(block)
	waitFor(t, "flush", func() bool { return e.m.PendingBytes() == 0 })
	for _, w := range e.hdd.Writes() {
		if w.Len > 16384 {
			t.Fatalf("lan ghi %d byte > flush_max 16384", w.Len)
		}
	}
	e.m.Close()
}

// FlushParallel = 1: khong bao gio co hai lan ghi HDD cung luc du co nhieu blob (lane) dang flush.
func TestFlushParallelLimit(t *testing.T) {
	e := newEnv(t, "gw1", Params{Lanes: 4, PackSpillBytes: 1, WAL: WALParams{FlushBytes: 4096, FlushInterval: 10 * time.Millisecond, FlushParallel: 1, MaxPending: 1 << 30}})
	var act, peak atomic.Int32
	e.hdd.SetFail(func(string, uint64, int) error {
		n := act.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		act.Add(-1)
		return nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 6000)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	waitFor(t, "flush", func() bool { return e.m.PendingBytes() == 0 })
	if peak.Load() != 1 {
		t.Fatalf("dong thoi toi da %d, mong 1", peak.Load())
	}
	e.m.Close()
}

// Roll trong cung mot writer khong Stat lai tren HDD (chi blob dau duoc kiem tra ton tai).
func TestRollSkipsExistsAfterFirst(t *testing.T) {
	e := newEnv(t, "gw1", Params{MaxBlob: 8192, WAL: WALParams{FlushBytes: 4096, FlushInterval: 10 * time.Millisecond}})
	for i := 0; i < 8; i++ { // moi lo 4096 byte -> 4 lan roll
		if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "flush", func() bool { return e.m.PendingBytes() == 0 })
	if n := e.hdd.Ops("stat"); n != 1 {
		t.Fatalf("Stat HDD %d lan, mong 1 (chi blob dau)", n)
	}
	e.m.Close()
}

// InstanceUnique (ID tu sinh): khong Stat HDD kem ca blob dau tien o ack: ssd.
func TestInstanceUniqueSkipsHDDStat(t *testing.T) {
	e := newEnv(t, "gw1", Params{InstanceUnique: true, MaxBlob: 8192, WAL: WALParams{FlushBytes: 4096, FlushInterval: 10 * time.Millisecond}})
	for i := 0; i < 6; i++ {
		if _, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "flush", func() bool { return e.m.PendingBytes() == 0 })
	if n := e.hdd.Ops("stat"); n != 0 {
		t.Fatalf("Stat HDD %d lan, mong 0", n)
	}
	e.m.Close()
}

// Loc nha ngan sach (release_smooth) o duong ghi that: nhieu PUT vuot tran deu qua, du lieu dung, gate ve 0.
func TestBackpressureSmoothedRelease(t *testing.T) {
	e := newEnv(t, "gw1", Params{WAL: WALParams{FlushBytes: 4000, FlushInterval: 5 * time.Millisecond, MaxPending: 12000, PendingWait: 10 * time.Second,
		ReleaseSmooth: 40 * time.Millisecond, CloseTimeout: 2 * time.Second}})
	const n = 60
	var wg sync.WaitGroup
	locs := make([]Location, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := e.put(context.Background(), fmt.Sprintf("k%d", i), payload(i, 3000))
			if err != nil {
				t.Error(err)
				return
			}
			locs[i] = l
		}()
	}
	wg.Wait()
	e.m.Close()
	waitFor(t, "gate ve 0", func() bool { return e.m.gate.inUse() == 0 })
	if e.m.PendingBytes() != 0 {
		t.Fatalf("pending %d", e.m.PendingBytes())
	}
	got := map[string][]byte{}
	for _, l := range locs {
		oid := e.blobOid(l)
		b, _ := e.hdd.Bytes(oid)
		for k, v := range scanAll(t, b) {
			got[k] = v
		}
	}
	for i := 0; i < n; i++ {
		if !bytes.Equal(got[fmt.Sprintf("k%d", i)], payload(i, 3000)) {
			t.Fatalf("k%d sai/mat", i)
		}
	}
}
