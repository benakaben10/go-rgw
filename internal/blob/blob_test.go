package blob

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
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
	r := rec("obj-1/20261212233507/x.bin", []byte("hello"))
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
			l, err := m.Write(context.Background(), st, 16384, "obj-45d", "20261212", end, rec(fmt.Sprintf("c/20261212000000/%03d", i), datas[i]))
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
		b := st.objs[Name("obj-45d", "20261212", l.Instance, l.Seq)]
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

func newMgr(st *memStore, p Params) *Manager {
	m := &Manager{Instance: "gw1", Seqs: st, Params: p}
	m.mu.Lock()
	m.init()
	m.mu.Unlock()
	return m
}

func TestPickLanePack(t *testing.T) {
	m := newMgr(nil, Params{LanePolicy: LanePack, PackSpillBytes: 1000})
	l0, p0 := m.pickLane("b", 3, 600)
	if l0 != 0 {
		t.Fatalf("lan ranh phai la lan 0, duoc %d", l0)
	}
	l, p := m.pickLane("b", 3, 600) // lan 0 con 600 < 1000: van vao lan 0
	if l != 0 {
		t.Fatalf("lan 0 chua day phai nhan tiep, duoc %d", l)
	}
	if l, _ = m.pickLane("b", 3, 600); l != 1 { // lan 0 da 1200 >= 1000
		t.Fatalf("lan 0 day phai tran sang lan 1, duoc %d", l)
	}
	if m.stats.Spills.Load() != 1 {
		t.Fatalf("spills = %d", m.stats.Spills.Load())
	}
	// Lan 1 day them, lan 2 nhan.
	m.pickLane("b", 3, 600)
	if l, _ = m.pickLane("b", 3, 100); l != 2 {
		t.Fatalf("muon lan 2, duoc %d", l)
	}
	// Moi lan deu day (1200, 1200, 2100): chon lan it byte nhat (hoa thi lan thap hon: lan 0).
	m.pickLane("b", 3, 2000)
	if l, _ = m.pickLane("b", 3, 1); l != 0 {
		t.Fatalf("tat ca day: muon lan it byte nhat (0), duoc %d", l)
	}
	// Lan 0 xong viec thi quay ve lan 0 (khong xoay vong).
	p0.n.Add(-1)
	p0.bytes.Add(-600)
	p.n.Add(-1)
	p.bytes.Add(-600)
	if l, _ = m.pickLane("b", 3, 1); l != 0 {
		t.Fatalf("lan 0 ranh phai duoc chon lai, duoc %d", l)
	}
}

func TestPickLaneDefaultsToPack(t *testing.T) {
	m := newMgr(nil, Params{BatchBytes: 500})
	if m.Params.LanePolicy != LanePack || m.Params.PackSpillBytes != 500 {
		t.Fatalf("mac dinh: %+v", m.Params)
	}
}

func TestPickLaneSpreadLeastBusy(t *testing.T) {
	m := newMgr(nil, Params{LanePolicy: LaneSpread})
	seen := map[int]bool{}
	var held []*laneLoad
	for i := 0; i < 4; i++ { // 4 ban ghi dang cho: moi cai mot lan rieng
		l, p := m.pickLane("b", 4, 10)
		if seen[l] {
			t.Fatalf("lan %d bi chon hai lan khi con lan ranh", l)
		}
		seen[l] = true
		held = append(held, p)
	}
	held[2].n.Add(-1) // mot lan xong viec: ban ghi tiep theo phai vao dung lan do
	_, p := m.pickLane("b", 4, 10)
	if p != held[2] {
		t.Fatal("phai chon lan vua ranh")
	}
	if l, _ := m.pickLane("khac", 4, 10); l < 0 || l > 3 {
		t.Fatal("bucket khac phai co bo dem rieng")
	}
	if m.stats.Spills.Load() != 0 {
		t.Fatal("spread khong dem spill")
	}
}

// Pack: PUT tuan tu chi dung lan 0, lan cao khong bao gio duoc tao; dong gateway va ghi tiep van on.
func TestPackSequentialUsesLane0Only(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}}
	m := newMgr(st, Params{BatchWait: time.Millisecond, Lanes: 4})
	end := time.Now().Add(time.Hour)
	for i := 0; i < 5; i++ {
		l, err := m.Write(context.Background(), st, 0, "b", "20261212", end, rec(fmt.Sprint("k", i), []byte("v")))
		if err != nil || l.Instance != LaneID("gw1", 0) {
			t.Fatalf("%+v %v", l, err)
		}
	}
	m.mu.Lock()
	n := len(m.writers)
	m.mu.Unlock()
	if n != 1 {
		t.Fatalf("chi lan 0 duoc tao, co %d writer", n)
	}
	m.Close()
	if _, err := m.Write(context.Background(), st, 0, "b", "20261212", end, rec("x", nil)); !errors.Is(err, ErrClosed) {
		t.Fatalf("sau Close phai ErrClosed: %v", err)
	}
	s := m.Stats()
	if s.Appends.Load() != 5 || s.Objects.Load() != 5 || s.DataBytes.Load() != 5 || s.QueueCount.Load() != 5 || s.AppendCount.Load() != 5 || s.Batch[0].Load() != 5 || s.ActiveLanes.Load() != 0 {
		t.Fatalf("so do sai: appends=%d objs=%d bytes=%d", s.Appends.Load(), s.Objects.Load(), s.DataBytes.Load())
	}
}

// Can le replica: pool khong yeu cau can le (align=0) nhung replica_align dem moi lo toi bien 4 KiB.
func TestReplicaAlign(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}}
	m := newMgr(st, Params{BatchWait: time.Millisecond, Lanes: 1, ReplicaAlign: 4096, MaxBlob: 1 << 20})
	defer m.Close()
	end := time.Now().Add(time.Hour)
	var locs []Location
	var datas [][]byte
	for i := 0; i < 20; i++ {
		d := bytes.Repeat([]byte{byte(i + 1)}, 500+i*300)
		l, err := m.Write(context.Background(), st, 0, "b", "20261212", end, rec(fmt.Sprintf("k%02d", i), d))
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 && locs[i-1].Seq == l.Seq && (l.Offset-uint64(HeaderSize+3))%4096 != 0 {
			t.Fatalf("lo %d khong bat dau o bien block: offset %d", i, l.Offset)
		}
		locs, datas = append(locs, l), append(datas, d)
	}
	for oid, b := range st.objs {
		if len(b)%4096 != 0 {
			t.Fatalf("blob %s dai %d khong can le", oid, len(b))
		}
	}
	for i, l := range locs {
		b := st.objs[Name("b", "20261212", l.Instance, l.Seq)]
		got := b[l.Offset : l.Offset+uint64(l.Length)]
		if !bytes.Equal(got, datas[i]) || crc32.Checksum(got, CRCTable) != crc32.Checksum(datas[i], CRCTable) {
			t.Fatalf("object %d doc lai sai", i)
		}
	}
	// Scan voi align=0 nhu tools/rebuild tren pool replica: phai thay du 20 ban ghi, khong bo sot sau vung dem.
	found := 0
	for _, b := range st.objs {
		bb := b
		sk, err := Scan(func(off uint64, buf []byte) (int, error) { return copy(buf, bb[off:]), nil }, uint64(len(bb)), 0, true, func(r ScannedRecord) error {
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
	if found != 20 {
		t.Fatalf("quet thay %d ban ghi, muon 20", found)
	}
	if m.Stats().PadBytes.Load() == 0 {
		t.Fatal("PadBytes phai > 0")
	}
}

// Pool EC giu can le cua pool du replica_align duoc dat.
func TestReplicaAlignIgnoredOnEC(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}, align: 16384}
	m := newMgr(st, Params{BatchWait: time.Millisecond, Lanes: 1, ReplicaAlign: 4096})
	defer m.Close()
	_, err := m.Write(context.Background(), st, 16384, "b", "20261212", time.Now().Add(time.Hour), rec("k", []byte("v")))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range st.objs {
		if len(b) != 16384 {
			t.Fatalf("dai %d, muon 16384", len(b))
		}
	}
}

// Bo dem tai dung khong de lo du lieu lo cu vao vung dem.
func TestBufferReuseZeroPadding(t *testing.T) {
	st := &memStore{objs: map[string][]byte{}}
	m := newMgr(st, Params{BatchWait: time.Millisecond, Lanes: 1, ReplicaAlign: 4096, MaxBlob: 1 << 30})
	defer m.Close()
	end := time.Now().Add(time.Hour)
	// Lo dau lon va day 0xFF lam ban bo dem; lo sau nho: phan dem phai la 0.
	big := bytes.Repeat([]byte{0xFF}, 3000)
	for i := 0; i < 30; i++ {
		d := big
		if i%2 == 1 {
			d = []byte("x")
		}
		if _, err := m.Write(context.Background(), st, 0, "b", "20261212", end, rec(fmt.Sprint("k", i), d)); err != nil {
			t.Fatal(err)
		}
	}
	b := st.objs[Name("b", "20261212", LaneID("gw1", 0), 0)]
	if len(b) != 30*4096 {
		t.Fatalf("dai %d", len(b))
	}
	for i := 1; i < 30; i += 2 {
		lo := i*4096 + HeaderSize + len("k")*1 + len(fmt.Sprint(i)) + 1
		for j, c := range b[lo : (i+1)*4096] {
			if c != 0 {
				t.Fatalf("lo %d: byte dem %d = %#x", i, j, c)
			}
		}
	}
}

func TestBatchHistogramBins(t *testing.T) {
	var s Stats
	for _, n := range []int{1, 2, 3, 4, 64, 65} {
		s.observeBatch(n)
	}
	want := []uint64{1, 1, 2, 0, 0, 0, 1, 1}
	for i, w := range want {
		if s.Batch[i].Load() != w {
			t.Fatalf("bin %d = %d, muon %d", i, s.Batch[i].Load(), w)
		}
	}
}
