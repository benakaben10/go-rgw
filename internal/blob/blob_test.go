package blob

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memStore struct {
	mu      sync.Mutex
	objs    map[string][]byte
	align   uint64
	failOn  int // append thu may thi loi (1-based), 0: khong
	appends int
	log     []string
}

func (s *memStore) Append(_ context.Context, oid string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appends++
	if s.failOn == s.appends {
		return errors.New("loi gia lap")
	}
	cur := s.objs[oid]
	if s.align > 0 && uint64(len(cur))%s.align != 0 {
		return errors.New("offset khong can le") // giong OSD tren pool EC
	}
	s.objs[oid] = append(cur, data...)
	s.log = append(s.log, "append "+oid)
	return nil
}

func (s *memStore) RecordSeq(_ context.Context, bucket, window, inst string, seq uint32, b uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, fmt.Sprintf("seq %s %d", Name(bucket, window, inst, seq), b))
	return nil
}

func rec(key string, data []byte) *Record {
	return &Record{Key: key, Data: data, MTime: time.UnixMilli(1797100000123).UTC(), MD5: md5.Sum(data), CRC32C: crc32.Checksum(data, CRCTable)}
}

func TestEncodeParse(t *testing.T) {
	r := rec("cam-1/20261212233507/x.ts", []byte("hello"))
	b, off := Encode(nil, r)
	if len(b) != HeaderSize+len(r.Key)+5 || off != HeaderSize+len(r.Key) {
		t.Fatalf("do dai sai: %d off=%d", len(b), off)
	}
	h, err := ParseHeader(b)
	if err != nil || h.KeyLen != len(r.Key) || h.DataLen != 5 || h.MD5 != r.MD5 || h.CRC32C != r.CRC32C || !h.MTime.Equal(r.MTime) {
		t.Fatalf("header sai: %+v %v", h, err)
	}
}

func TestBatchedWritesAlignedAndScannable(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}, align: 16384}
	m := &Manager{Instance: "gw1", Seqs: st, Params: Params{BatchWait: 20 * time.Millisecond, BatchBytes: 64 << 10, MaxBlob: 256 << 10}}
	var wg sync.WaitGroup
	locs := make([]Location, 200)
	datas := make([][]byte, 200)
	end := time.Now().Add(time.Hour)
	for i := range locs {
		datas[i] = bytes.Repeat([]byte{byte(i)}, 1000+i*37)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l, err := m.Write(context.Background(), st, 16384, "cam-45d", "20261212", end, rec(fmt.Sprintf("c/20261212000000/%03d", i), datas[i]))
			if err != nil {
				t.Error(err)
			}
			locs[i] = l
		}(i)
	}
	wg.Wait()
	if st.appends >= 200 {
		t.Fatalf("PUT dong thoi phai duoc gom lo, so lan append = %d", st.appends)
	}
	for oid, b := range st.objs {
		if uint64(len(b))%16384 != 0 {
			t.Fatalf("blob %s dai %d khong can le", oid, len(b))
		}
		if len(b) > 256<<10+(1<<20)+16384 {
			t.Fatalf("blob %s qua lon %d", oid, len(b))
		}
	}
	if len(st.objs) < 2 {
		t.Fatalf("blob phai duoc dong khi dat MaxBlob, chi co %d blob", len(st.objs))
	}
	// Doc lai dung theo vi tri.
	for i, l := range locs {
		b := st.objs[Name("cam-45d", "20261212", l.Instance, l.Seq)]
		if !bytes.Equal(b[l.Offset:l.Offset+uint64(l.Length)], datas[i]) {
			t.Fatalf("object %d doc lai sai", i)
		}
	}
	// Quet lai tung blob tim du 200 ban ghi, bo qua phan dem.
	found := 0
	for _, b := range st.objs {
		bb := b
		sk, err := Scan(func(off uint64, buf []byte) (int, error) { return copy(buf, bb[off:]), nil }, uint64(len(bb)), 16384, true, func(r ScannedRecord) error {
			if !r.DataOK {
				t.Errorf("crc sai %s", r.Key)
			}
			found++
			return nil
		})
		if err != nil || sk != 0 {
			t.Fatalf("scan: skipped=%d err=%v", sk, err)
		}
	}
	if found != 200 {
		t.Fatalf("quet thay %d ban ghi, muon 200", found)
	}
	// Moi blob: seq vao manifest truoc lan append dau tien.
	seen := map[string]bool{}
	for _, l := range st.log {
		var kind, oid string
		fmt.Sscan(l, &kind, &oid)
		if kind == "seq" {
			seen[oid] = true
		} else if !seen[oid] {
			t.Fatalf("append vao %s truoc khi seq vao manifest", oid)
		}
	}
}

func TestAppendFailureRollsBlob(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}, align: 16384, failOn: 2}
	m := &Manager{Instance: "gw1", Seqs: st, Params: Params{BatchWait: time.Millisecond}}
	end := time.Now().Add(time.Hour)
	w := func(k string) (Location, error) {
		return m.Write(context.Background(), st, 16384, "b", "20261212", end, rec(k, []byte(k)))
	}
	l1, err := w("a")
	if err != nil || l1.Seq != 0 {
		t.Fatal(l1, err)
	}
	if _, err := w("b"); err == nil {
		t.Fatal("append loi phai tra loi cho PUT")
	}
	l3, err := w("c")
	if err != nil || l3.Seq != 1 || l3.Offset != HeaderSize+1 {
		t.Fatalf("sau loi phai sang blob moi: %+v %v", l3, err)
	}
}

func (s *memStore) Exists(_ context.Context, oid string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.objs[oid]
	return ok, nil
}

func TestNeverAppendToForeignBlob(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}, align: 16384}
	// Blob seq 0 va 1 cua cung ID da co tu mot tien trinh truoc.
	st.objs[Name("b", "20261212", LaneID("gw1", 0), 0)] = make([]byte, 16384)
	st.objs[Name("b", "20261212", LaneID("gw1", 0), 1)] = make([]byte, 16384)
	m := &Manager{Instance: "gw1", Seqs: st, Params: Params{BatchWait: time.Millisecond}}
	defer m.Close()
	l, err := m.Write(context.Background(), st, 16384, "b", "20261212", time.Now().Add(time.Hour), rec("k", []byte("v")))
	if err != nil || l.Seq != 2 || l.Offset != HeaderSize+1 {
		t.Fatalf("phai sang blob seq 2 tu offset 0: %+v %v", l, err)
	}
}

func TestPickLaneLeastBusy(t *testing.T) {
	m := &Manager{}
	seen := map[int]bool{}
	var held []*atomic.Int64
	for i := 0; i < 4; i++ { // 4 ban ghi dang cho: moi cai mot lan rieng
		l, p := m.pickLane("b", 4)
		if seen[l] {
			t.Fatalf("lan %d bi chon hai lan khi con lan ranh", l)
		}
		seen[l] = true
		held = append(held, p)
	}
	held[2].Add(-1) // mot lan xong viec: ban ghi tiep theo phai vao dung lan do
	_, p := m.pickLane("b", 4)
	if p != held[2] {
		t.Fatal("phai chon lan vua ranh")
	}
	if l, _ := m.pickLane("khac", 4); l < 0 || l > 3 {
		t.Fatal("bucket khac phai co bo dem rieng")
	}
}
