//go:build integration

package radosx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func connect(t *testing.T) *Conn {
	t.Helper()
	c, err := Connect(Config{
		ConfFile: os.Getenv("CEPH_CONF"), User: os.Getenv("CEPH_USER"), Keyring: os.Getenv("CEPH_KEYRING"),
		OpTimeout: 20 * time.Second,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func oid(t *testing.T, p string) string {
	return fmt.Sprintf("itest.%s.%s.%d", t.Name(), p, time.Now().UnixNano())
}

// G1: pool EC 4+2 doi can le 16 KiB va append can le chay dung.
func TestECAlignedAppend(t *testing.T) {
	ctx := context.Background()
	c := connect(t)
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := c.OpenPool("pack.data.ec42", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	req, align, err := p.Alignment(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pack.data.ec42: requires_alignment=%v alignment=%d", req, align)
	if !req || align != 16384 {
		t.Fatalf("muon can le 16384, nhan required=%v align=%d", req, align)
	}
	o := oid(t, "blob")
	a := bytes.Repeat([]byte{'a'}, int(align))
	b := bytes.Repeat([]byte{'b'}, int(2*align))
	if err := p.Append(ctx, o, a); err != nil {
		t.Fatal(err)
	}
	if err := p.Append(ctx, o, b); err != nil {
		t.Fatal(err)
	}
	// OSD chi kiem offset: append lech do dai van thanh cong, nhung "khoa" object lai.
	o2 := oid(t, "tail")
	if err := p.Append(ctx, o2, []byte("lech le")); err != nil {
		t.Fatalf("append dau tien lech do dai van phai thanh cong: %v", err)
	}
	if err := p.Append(ctx, o2, a); !errors.Is(err, ErrUnaligned) {
		t.Fatalf("append sau mot lan lech phai ErrUnaligned, got %v", err)
	}
	p.Remove(ctx, o2)
	buf := make([]byte, 100)
	n, err := p.Read(ctx, o, buf, uint64(align)-50)
	if err != nil || n != 100 || !bytes.Equal(buf[:50], a[:50]) || !bytes.Equal(buf[50:], b[:50]) {
		t.Fatalf("doc theo khoang qua ranh gioi sai: n=%d err=%v", n, err)
	}
	size, _, err := p.Stat(ctx, o)
	if err != nil || size != 3*align {
		t.Fatalf("stat: size=%d err=%v", size, err)
	}
	if err := p.Remove(ctx, o); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Stat(ctx, o); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sau khi xoa phai ErrNotFound, got %v", err)
	}
	rp, err := c.OpenPool("pack.data.rep3", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if req, _, err := rp.Alignment(ctx); err != nil || req {
		t.Fatalf("pool replica khong doi can le: req=%v err=%v", req, err)
	}
}

// G2: ghi omap co dieu kien bang AssertVersion; hai tien trinh chen nhau thi dung mot ben thang.
func TestOmapConditional(t *testing.T) {
	ctx := context.Background()
	c := connect(t)
	p, err := c.OpenPool("pack.index", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	o := oid(t, "index")
	base, err := p.OmapGet(ctx, o, []string{"k1"})
	if err != nil || base.Exists {
		t.Fatalf("index moi: %+v %v", base, err)
	}
	if err := p.OmapSetIf(ctx, o, base, map[string][]byte{"k1": []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	if err := p.OmapSetIf(ctx, o, base, map[string][]byte{"k2": []byte("v2")}); !errors.Is(err, ErrConflict) {
		t.Fatalf("tao doc quyen lan hai phai ErrConflict, got %v", err)
	}
	v1, err := p.OmapGet(ctx, o, []string{"k1", "k2"})
	if err != nil || !v1.Exists || string(v1.Values["k1"]) != "v1" || len(v1.Values) != 1 {
		t.Fatalf("doc lai: %+v %v", v1, err)
	}
	if err := p.OmapSetIf(ctx, o, v1, map[string][]byte{"k2": []byte("v2")}); err != nil {
		t.Fatal(err)
	}
	if err := p.OmapSetIf(ctx, o, v1, map[string][]byte{"k3": []byte("v3")}); !errors.Is(err, ErrConflict) {
		t.Fatalf("phien ban cu phai ErrConflict, got %v", err)
	}
	v2, _ := p.OmapGet(ctx, o, []string{"k2"})
	t.Logf("phien ban: lan 1=%d, lan 2=%d", v1.Version, v2.Version)
	if v2.Version <= v1.Version {
		t.Fatalf("phien ban phai tang: %d -> %d", v1.Version, v2.Version)
	}

	// Nhieu goroutine cung chen mot khoa moi tu cung phien ban: dung mot ben thang.
	shared, _ := p.OmapGet(ctx, o, []string{"race"})
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if p.OmapSetIf(ctx, o, shared, map[string][]byte{"race": []byte(fmt.Sprint(i))}) == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("dung mot goroutine phai thang, nhan %d", wins)
	}
	var keys []string
	if err := p.OmapList(ctx, o, "", "k", 100, func(k string, _ []byte) { keys = append(keys, k) }); err != nil || len(keys) != 2 {
		t.Fatalf("liet ke omap theo prefix: %v %v", keys, err)
	}
	p.Remove(ctx, o)
}

func TestLock(t *testing.T) {
	ctx := context.Background()
	c := connect(t)
	p, err := c.OpenPool("pack.index", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	o := oid(t, "manifest")
	if err := p.OmapSet(ctx, o, map[string][]byte{"x": nil}); err != nil {
		t.Fatal(err)
	}
	if err := p.LockExclusive(ctx, o, "expiry", "inst-a", "test", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := p.LockExclusive(ctx, o, "expiry", "inst-b", "test", 2*time.Second); !errors.Is(err, ErrBusy) {
		t.Fatalf("instance thu hai phai ErrBusy, got %v", err)
	}
	if err := p.LockExclusive(ctx, o, "expiry", "inst-a", "test", 2*time.Second); err != nil {
		t.Fatalf("gia han boi chinh chu phai thanh cong: %v", err)
	}
	time.Sleep(2500 * time.Millisecond)
	if err := p.LockExclusive(ctx, o, "expiry", "inst-b", "test", 2*time.Second); err != nil {
		t.Fatalf("lock het han thi instance khac tiep quan: %v", err)
	}
	if err := p.Unlock(ctx, o, "expiry", "inst-b"); err != nil {
		t.Fatal(err)
	}
	p.Remove(ctx, o)
}

// OSD chi tra 1024 entry moi request: OmapList phai lap tiep.
func TestOmapListPaging(t *testing.T) {
	c := connect(t)
	p, err := c.OpenPool("pack.index", 1)
	if err != nil {
		t.Fatal(err)
	}
	oid := fmt.Sprintf("it-page-%d", time.Now().UnixNano())
	defer p.Remove(context.Background(), oid)
	kv := map[string][]byte{}
	for i := 0; i < 2500; i++ {
		kv[fmt.Sprintf("k%05d", i)] = nil
	}
	if err := p.OmapSet(context.Background(), oid, kv); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := p.OmapList(context.Background(), oid, "", "", 0, func(string, []byte) { n++ }); err != nil || n != 2500 {
		t.Fatalf("liet ke %d/2500: %v", n, err)
	}
	n = 0
	p.OmapList(context.Background(), oid, "k00100", "", 1500, func(string, []byte) { n++ })
	if n != 1500 {
		t.Fatalf("max 1500 tra %d", n)
	}
}
