package blob

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Appender ghi them vao object blob (radosx.Pool thoa interface nay).
type Appender interface {
	Append(ctx context.Context, oid string, data []byte) error
}

// Statter (tuy chon) cho biet blob da ton tai chua. Writer khong bao gio append vao blob ma no
// khong tao ra: neu ten blob moi da co (vi du ID instance bi dung lai), writer bo qua seq do.
type Statter interface {
	Exists(ctx context.Context, oid string) (bool, error)
}

// SeqRecorder ghi seq cuoi (kem so byte da ghi) cua (bucket, cua so, instance) vao manifest.
// Seq moi phai duoc ghi truoc lan append dau tien vao blob do.
type SeqRecorder interface {
	RecordSeq(ctx context.Context, bucket, window, instance string, seq uint32, bytes uint64) error
}

// Location la vi tri phan data cua mot ban ghi.
type Location struct {
	Window   string
	Instance string
	Seq      uint32
	Offset   uint64
	Length   uint32
}

// Params dieu chinh duong ghi.
type Params struct {
	BatchWait  time.Duration // gom PUT toi da bao lau (mac dinh 2 ms)
	BatchBytes int           // hoac toi khi lo du bao nhieu byte (mac dinh 1 MiB)
	MaxBlob    uint64        // dong blob khi dat (mac dinh 64 MiB)
	Idle       time.Duration // writer cua cua so da qua dung sau khi ranh bao lau
	OpTimeout  time.Duration // thoi gian cho mot lan append hoac ghi manifest
	// Lanes: so blob mo song song cho moi (bucket, cua so) trong mot instance. Moi lan la mot
	// luong ghi rieng voi ID "<instance>-l<k>" (ten blob va khoa manifest giu nguyen dinh dang).
	// Mot lan append vao EC tren HDD mat ~100 ms, nen 1 lan gioi han thong luong cua instance.
	Lanes int
	// LanePolicy: "pack" (mac dinh) don object vao lan co chi so thap nhat chua day PackSpillBytes;
	// "spread" chon lan it viec nhat bat dau tu vi tri xoay vong (hanh vi cu).
	LanePolicy string
	// PackSpillBytes: lan chi tran sang lan ke tiep khi so byte dang cho >= nguong nay (0: BatchBytes).
	PackSpillBytes int
	// ReplicaAlign > 0: can le lo tren pool khong yeu cau can le (replica); pool EC giu can le cua pool.
	ReplicaAlign uint64
}

const (
	LanePack   = "pack"
	LaneSpread = "spread"
)

func (p *Params) defaults() {
	if p.BatchWait <= 0 {
		p.BatchWait = 2 * time.Millisecond
	}
	if p.BatchBytes <= 0 {
		p.BatchBytes = 1 << 20
	}
	if p.MaxBlob == 0 {
		p.MaxBlob = MaxBlobSize
	}
	if p.Idle <= 0 {
		p.Idle = time.Minute
	}
	if p.OpTimeout <= 0 {
		p.OpTimeout = 30 * time.Second
	}
	if p.Lanes <= 0 {
		p.Lanes = 1
	}
	if p.LanePolicy == "" {
		p.LanePolicy = LanePack
	}
	if p.PackSpillBytes <= 0 {
		p.PackSpillBytes = p.BatchBytes
	}
}

// ErrClosed: writer da dung; Manager tao writer moi va gui lai.
var ErrClosed = errors.New("blob: writer da dung")

// Hook cho phep gay loi co chu dich (failpoint) o diem giua cac buoc; nil khi chay that.
type Hook func(point string)

type writeReq struct {
	rec  *Record
	t0   time.Time // luc goi Write, de do thoi gian cho trong hang lan
	resp chan writeResp
}

type writeResp struct {
	loc Location
	err error
}

// writer la luong ghi duy nhat cua mot (bucket, cua so) trong instance nay.
type writer struct {
	bucket, window, instance string
	align                    uint64
	p                        Params
	store                    Appender
	man                      SeqRecorder
	hook                     Hook
	st                       *Stats

	ch      chan writeReq // khong dem: gui thanh cong nghia la run loop da nhan
	stopped chan struct{}
	quit    <-chan struct{}

	seq        uint32
	size       uint64
	bytes      uint64
	registered bool
	dirty      bool
}

func (w *writer) write(ctx context.Context, rec *Record, t0 time.Time) (Location, error) {
	r := writeReq{rec: rec, t0: t0, resp: make(chan writeResp, 1)}
	select {
	case w.ch <- r:
	case <-w.stopped:
		return Location{}, ErrClosed
	case <-ctx.Done():
		return Location{}, ctx.Err()
	}
	select {
	case x := <-r.resp:
		return x.loc, x.err
	case <-ctx.Done():
		// Lo co the van duoc ghi; khong co entry index thi byte do la rac, mat khi blob het han.
		return Location{}, ctx.Err()
	}
}

func (w *writer) run(windowEnd time.Time, onExit func(nextSeq uint32)) {
	defer func() {
		w.flushManifest()
		close(w.stopped)
		next := w.seq
		if w.registered || w.size > 0 {
			next++
		}
		onExit(next)
	}()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	idle := time.NewTimer(w.p.Idle)
	defer idle.Stop()
	for {
		select {
		case r := <-w.ch:
			batch := []writeReq{r}
			n := r.rec.EncodedLen()
			wait := time.NewTimer(w.p.BatchWait)
		gather:
			for n < w.p.BatchBytes {
				select {
				case r2 := <-w.ch:
					batch = append(batch, r2)
					n += r2.rec.EncodedLen()
				case <-wait.C:
					break gather
				}
			}
			wait.Stop()
			w.flush(batch, n)
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(w.p.Idle)
		case <-w.quit:
			return
		case <-tick.C:
			if w.dirty {
				w.flushManifest()
			}
		case <-idle.C:
			if time.Now().After(windowEnd) { // chi dung writer cua cua so da qua
				return
			}
			idle.Reset(w.p.Idle)
		}
	}
}

func (w *writer) fail(batch []writeReq, err error) {
	for _, r := range batch {
		r.resp <- writeResp{err: err}
	}
}

// roll dong blob hien tai; lan append sau vao blob seq+1, sau khi seq moi da vao manifest.
func (w *writer) roll() {
	w.seq++
	w.size = 0
	w.registered = false
}

func (w *writer) flush(batch []writeReq, encoded int) {
	buf, class := getBuf(PaddedLen(uint64(encoded), w.align))
	defer putBuf(buf, class) // buf chi con duoc dung toi khi Append tra ve (go-ceph chep dong bo)
	offs := make([]int, len(batch))
	var dataBytes uint64
	for i, r := range batch {
		buf, offs[i] = Encode(buf, r.rec)
		dataBytes += uint64(len(r.rec.Data))
	}
	encLen := uint64(len(buf))
	padded := PaddedLen(encLen, w.align)
	buf = buf[:padded]
	clear(buf[encLen:]) // bo dem tai dung khong sach: phan dem phai la byte 0
	if w.size > 0 && w.size+padded > w.p.MaxBlob {
		w.roll()
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.p.OpTimeout)
	defer cancel()
	if !w.registered {
		if st, ok := w.store.(Statter); ok && w.size == 0 {
			for i := 0; ; i++ {
				ex, err := st.Exists(ctx, Name(w.bucket, w.window, w.instance, w.seq))
				if err != nil {
					w.fail(batch, err)
					return
				}
				if !ex {
					break
				}
				if i == 1000 {
					w.fail(batch, errors.New("blob: qua nhieu blob da ton tai voi cung ID instance"))
					return
				}
				w.seq++
			}
		}
		if err := w.man.RecordSeq(ctx, w.bucket, w.window, w.instance, w.seq, w.bytes); err != nil {
			w.fail(batch, err)
			return
		}
		w.registered = true
		w.dirty = false
	}
	if w.hook != nil {
		w.hook("blob.before_append")
	}
	tAppend := time.Now()
	for _, r := range batch {
		w.st.QueueNanos.Add(uint64(tAppend.Sub(r.t0)))
	}
	w.st.QueueCount.Add(uint64(len(batch)))
	w.st.ActiveLanes.Add(1)
	err := w.store.Append(ctx, Name(w.bucket, w.window, w.instance, w.seq), buf)
	w.st.ActiveLanes.Add(-1)
	w.st.AppendNanos.Add(uint64(time.Since(tAppend)))
	w.st.AppendCount.Add(1)
	if err != nil {
		// Trang thai blob khong chac (co the da ghi mot phan): bo blob nay, sang seq moi,
		// de offset trong bo nho khong bao gio lech voi object that.
		w.roll()
		w.fail(batch, err)
		return
	}
	if w.hook != nil {
		w.hook("blob.after_append")
	}
	w.st.Appends.Add(1)
	w.st.Objects.Add(uint64(len(batch)))
	w.st.DataBytes.Add(dataBytes)
	w.st.PadBytes.Add(padded - encLen)
	w.st.observeBatch(len(batch))
	base := w.size
	w.size += padded
	w.bytes += dataBytes
	w.dirty = true
	for i, r := range batch {
		r.resp <- writeResp{loc: Location{
			Window: w.window, Instance: w.instance, Seq: w.seq,
			Offset: base + uint64(offs[i]), Length: uint32(len(r.rec.Data)),
		}}
	}
	if w.size >= w.p.MaxBlob {
		w.roll()
	}
}

func (w *writer) flushManifest() {
	if !w.dirty || !w.registered {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.p.OpTimeout)
	defer cancel()
	if w.man.RecordSeq(ctx, w.bucket, w.window, w.instance, w.seq, w.bytes) == nil {
		w.dirty = false
	}
}

// Manager giu mot writer cho moi (bucket, cua so) cua instance.
type Manager struct {
	Instance string
	Params   Params
	Seqs     SeqRecorder
	Hook     Hook
	// BucketMaxBlob ghi de Params.MaxBlob cho tung bucket (0 hoac khong co: dung Params.MaxBlob).
	BucketMaxBlob map[string]uint64

	mu      sync.Mutex
	closed  bool
	quit    chan struct{}
	wg      sync.WaitGroup
	writers map[string]*writer
	nextSeq map[string]uint32 // giu seq ke tiep sau khi writer dung, de khong ghi lai blob cu
	rr      atomic.Uint64
	load    sync.Map // bucket -> []laneLoad: tai dang cho tren tung lan
	stats   Stats
}

// Stats tra cac bo dem cua duong ghi.
func (m *Manager) Stats() *Stats { return &m.stats }

// laneLoad: tai dang cho cua mot lan (da goi Write nhung lo chua append xong).
type laneLoad struct {
	n     atomic.Int64 // so ban ghi
	bytes atomic.Int64 // so byte ma hoa
}

// pickLane chon lan cho mot ban ghi size byte va cong tai cua lan do len; nguoi goi tru lai khi xong.
// spread: lan it ban ghi nhat, bat dau tu vi tri xoay vong. Tai nhe: moi PUT vao mot lan ranh nen
// khong phai cho lan append truoc; tai nang: ban ghi don vao lo cua lan ngan nhat.
// pack: lan dau tien (theo chi so, khong xoay vong) co byte cho < PackSpillBytes; neu moi lan deu
// day thi lan co it byte cho nhat. Lan 0 ranh thi ghi ngay; dang append thi xep hang vao lo ke tiep.
// Can m.init() da chay (Params da co mac dinh).
func (m *Manager) pickLane(bucket string, lanes int, size int64) (int, *laneLoad) {
	v, ok := m.load.Load(bucket)
	if !ok {
		v, _ = m.load.LoadOrStore(bucket, make([]laneLoad, lanes))
	}
	ld := v.([]laneLoad)
	if len(ld) != lanes { // Params.Lanes khong doi sau khi chay; phong ve
		lanes = len(ld)
	}
	best := 0
	if m.Params.LanePolicy == LaneSpread {
		start := int(m.rr.Add(1) % uint64(lanes))
		best = start
		bestN := ld[start].n.Load()
		for i := 1; i < lanes && bestN > 0; i++ {
			k := (start + i) % lanes
			if n := ld[k].n.Load(); n < bestN {
				best, bestN = k, n
			}
		}
	} else {
		spill := int64(m.Params.PackSpillBytes)
		best = -1
		minB := int64(-1)
		minK := 0
		for k := 0; k < lanes; k++ {
			b := ld[k].bytes.Load()
			if b < spill {
				best = k
				break
			}
			if minB < 0 || b < minB {
				minB, minK = b, k
			}
		}
		if best < 0 {
			best = minK
		}
		if best > 0 {
			m.stats.Spills.Add(1)
		}
	}
	ld[best].n.Add(1)
	ld[best].bytes.Add(size)
	return best, &ld[best]
}

// LaneID tra ID dung trong ten blob va manifest cua lan k.
func LaneID(instance string, lane int) string { return fmt.Sprintf("%s-l%d", instance, lane) }

// Write ghi rec vao blob dang mo cua (bucket, cua so) tren pool store voi can le align.
func (m *Manager) Write(ctx context.Context, store Appender, align uint64, bucket, window string, windowEnd time.Time, rec *Record) (Location, error) {
	m.mu.Lock()
	m.init()
	lanes := m.Params.Lanes
	if align == 0 && m.Params.ReplicaAlign > 0 {
		align = m.Params.ReplicaAlign // pool replica: lo tiep theo bat dau o bien block
	}
	m.mu.Unlock()
	size := int64(rec.EncodedLen())
	lane, pending := m.pickLane(bucket, lanes, size)
	defer func() { pending.n.Add(-1); pending.bytes.Add(-size) }()
	t0 := time.Now()
	for attempt := 0; attempt < 3; attempt++ {
		w := m.get(store, align, bucket, window, windowEnd, lane)
		if w == nil {
			return Location{}, ErrClosed
		}
		loc, err := w.write(ctx, rec, t0)
		if errors.Is(err, ErrClosed) {
			continue
		}
		return loc, err
	}
	return Location{}, ErrClosed
}

func (m *Manager) get(store Appender, align uint64, bucket, window string, windowEnd time.Time, lane int) *writer {
	k := fmt.Sprintf("%s|%s|%d", bucket, window, lane)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if w, ok := m.writers[k]; ok {
		return w
	}
	if m.closed {
		return nil
	}
	p := m.Params
	if v := m.BucketMaxBlob[bucket]; v > 0 {
		p.MaxBlob = v
	}
	w := &writer{
		bucket: bucket, window: window, instance: LaneID(m.Instance, lane), align: align, p: p,
		store: store, man: m.Seqs, hook: m.Hook, st: &m.stats, ch: make(chan writeReq), stopped: make(chan struct{}),
		quit: m.quit, seq: m.nextSeq[k],
	}
	m.writers[k] = w
	m.wg.Add(1)
	go w.run(windowEnd, func(next uint32) {
		defer m.wg.Done()
		m.mu.Lock()
		if m.writers[k] == w {
			delete(m.writers, k)
		}
		m.nextSeq[k] = next
		m.mu.Unlock()
	})
	return w
}

func (m *Manager) init() {
	if m.writers == nil {
		m.writers, m.nextSeq = map[string]*writer{}, map[string]uint32{}
		m.quit = make(chan struct{})
		m.Params.defaults()
	}
}

// Close dung moi writer (ghi seq va so byte cuoi vao manifest) va cho chung thoat. Goi truoc
// khi dong ket noi RADOS. Write sau Close tra ErrClosed.
func (m *Manager) Close() {
	m.mu.Lock()
	m.init()
	if !m.closed {
		m.closed = true
		close(m.quit)
	}
	m.mu.Unlock()
	m.wg.Wait()
}
