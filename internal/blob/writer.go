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
	// InstanceUnique: ID instance do gateway tu sinh nen duy nhat moi lan chay: o ack: ssd bo han kiem tra
	// "blob da ton tai" tren HDD (mot Stat tren OSD HDD dang ban co the doi 30 s). Sai khi instance_id cau hinh tay.
	InstanceUnique bool
	// WAL: tham so che do ack: ssd (chi dung boi WriteSSD).
	WAL WALParams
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
	p.WAL.defaults()
}

// ErrClosed: writer da dung; Manager tao writer moi va gui lai.
var ErrClosed = errors.New("blob: writer da dung")

// Hook cho phep gay loi co chu dich (failpoint) o diem giua cac buoc; nil khi chay that.
type Hook func(point string)

type writeReq struct {
	rec      *Record
	reserved int64     // byte da giu o gate (ack: ssd); writer tra lai khi lo loi, flusher tra khi da flush
	t0       time.Time // luc goi Write, de do thoi gian cho trong hang lan
	resp     chan writeResp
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
	m                        *Manager
	ssd                      *ssdTarget // nil: ack hdd
	fl                       *flusher   // flusher cua blob dang mo (ack ssd)
	verified                 bool       // da kiem tra "blob da ton tai" mot lan: cac seq sau do chi do chinh writer nay tang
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
	if w.ssd != nil {
		n := int64(rec.EncodedLen())
		tg := time.Now()
		w.st.GateWaiters.Add(1)
		blocked, err := w.m.gate.acquire(ctx, n, w.p.WAL.PendingWait)
		w.st.GateWaiters.Add(-1)
		w.st.GateWait.observe(msBounds, uint64(time.Since(tg)/time.Millisecond))
		if blocked {
			w.st.Backpressure.Add(1)
		}
		if err != nil {
			return Location{}, err
		}
		r.reserved = n
	}
	select {
	case w.ch <- r:
	case <-w.stopped:
		w.m.gate.release(r.reserved)
		return Location{}, ErrClosed
	case <-ctx.Done():
		w.m.gate.release(r.reserved)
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
		w.sealFlusher()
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

func (w *writer) sealFlusher() {
	if w.fl != nil {
		w.fl.seal()
		w.fl = nil
	}
}

func (w *writer) fail(batch []writeReq, err error) {
	for _, r := range batch {
		w.m.gate.release(r.reserved)
		r.resp <- writeResp{err: err}
	}
}

// roll dong blob hien tai; lan append sau vao blob seq+1, sau khi seq moi da vao manifest.
func (w *writer) roll() {
	w.sealFlusher()
	w.seq++
	w.size = 0
	w.registered = false
}

// exists kiem tra blob oid da ton tai chua (ca WAL o ack: ssd).
func (w *writer) exists(ctx context.Context, st Statter, oid string) (bool, error) {
	ex, err := st.Exists(ctx, oid)
	if err == nil && !ex && w.ssd != nil { // WAL con sot lai tu lan chay truoc cung ID: nguoi khoi phuc phai xu ly truoc
		ex, err = w.ssd.wal.Exists(ctx, WALName(oid))
	}
	return ex, err
}

func (w *writer) flush(batch []writeReq, encoded int) {
	buf, class := getBuf(PaddedLen(uint64(encoded), w.align))
	buf0, handed := buf, false
	// buf chi con duoc dung toi khi Append tra ve (go-ceph chep dong bo); ack ssd thi flusher giu toi khi flush.
	defer func() {
		if !handed {
			putBuf(buf0, class)
		}
	}()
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
		var st Statter
		if w.ssd != nil {
			st, _ = w.ssd.hdd.(Statter)
		} else {
			st, _ = w.store.(Statter)
		}
		tRoll := time.Now()
		// Chi kiem tra o blob dau cua writer (bo nho seq co the cu). Sau do seq chi tang boi chinh writer nay,
		// ID instance la duy nhat moi lan chay, nen blob seq+1 khong the ton tai: bo Stat tren HDD dang ban
		// ghi flush (co the vai giay, lam ket ca lan) ra khoi duong gang.
		if st != nil && w.size == 0 && !w.verified {
			for i := 0; ; i++ {
				oid := Name(w.bucket, w.window, w.instance, w.seq)
				ex, err := w.exists(ctx, st, oid)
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
		w.verified = true
		w.dirty = false
		w.st.RollMs.observe(msBounds, uint64(time.Since(tRoll)/time.Millisecond))
	}
	if w.hook != nil {
		w.hook("blob.before_append")
	}
	tAppend := time.Now()
	for _, r := range batch {
		w.st.QueueNanos.Add(uint64(tAppend.Sub(r.t0)))
		w.st.LaneWaitMs.observe(msBounds, uint64(tAppend.Sub(r.t0)/time.Millisecond))
	}
	w.st.QueueCount.Add(uint64(len(batch)))
	var err error
	if w.ssd != nil {
		if w.fl == nil {
			w.fl, err = w.m.newFlusher(ctx, Name(w.bucket, w.window, w.instance, w.seq), w.ssd)
		}
		if err == nil {
			w.st.ActiveLanes.Add(1)
			err = w.ssd.wal.WriteAt(ctx, w.fl.walOid, buf, w.size)
			w.st.ActiveLanes.Add(-1)
			w.st.WALNanos.Add(uint64(time.Since(tAppend)))
			w.st.WALMs.observe(msBounds, uint64(time.Since(tAppend)/time.Millisecond))
			w.st.WALCount.Add(1)
			// Chi ack khi chac khoa con thue: sau khi het han, nguoi khoi phuc co the da doc va xoa WAL.
			if err == nil && !w.fl.lease.valid() {
				err = ErrLeaseLost
			}
			if err == nil {
				var res int64
				for _, r := range batch {
					res += r.reserved
				}
				w.fl.add(buf, class, w.size, res)
				handed = true
				for i := range batch {
					batch[i].reserved = 0 // flusher tra ngan sach
				}
			}
		}
	} else {
		w.st.ActiveLanes.Add(1)
		err = w.store.Append(ctx, Name(w.bucket, w.window, w.instance, w.seq), buf)
		w.st.ActiveLanes.Add(-1)
		w.st.AppendNanos.Add(uint64(time.Since(tAppend)))
		w.st.AppendCount.Add(1)
	}
	if err != nil {
		// Trang thai blob khong chac (co the da ghi mot phan): bo blob nay, sang seq moi,
		// de offset trong bo nho khong bao gio lech voi object that.
		w.roll()
		w.fail(batch, err)
		return
	}
	if w.hook != nil {
		w.hook("blob.after_append")
		if w.ssd != nil {
			w.hook("blob.after_wal")
		}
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

	mu        sync.Mutex
	closed    bool
	quit      chan struct{}
	wg        sync.WaitGroup
	writers   map[string]*writer
	nextSeq   map[string]uint32 // giu seq ke tiep sau khi writer dung, de khong ghi lai blob cu
	statsOnce sync.Once
	gate      *gate
	flushSem  chan struct{} // gioi han so lan ghi HDD dong thoi cua flusher (nil: khong gioi han)
	fmu       sync.Mutex
	flushers  map[*flusher]struct{}
	flushWG   sync.WaitGroup
	rr        atomic.Uint64
	load      sync.Map // bucket -> []laneLoad: tai dang cho tren tung lan
	stats     Stats
}

// Stats tra cac bo dem cua duong ghi.
func (m *Manager) Stats() *Stats {
	m.statsOnce.Do(func() {
		m.stats.oldest = m.PendingAge
		m.stats.gateUsed = func() int64 {
			m.mu.Lock()
			g := m.gate
			m.mu.Unlock()
			if g == nil {
				return 0
			}
			return g.inUse()
		}
	}) // de gauge tuoi du lieu cho flush doc duoc tu Stats.Register
	return &m.stats
}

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
	return m.write(ctx, store, nil, align, bucket, window, windowEnd, rec)
}

// WriteSSD nhu Write nhung cho bucket ack: ssd: lo duoc ghi vao WAL tren wal (tai dung offset trong
// blob), tra ve sau khi WAL commit; flusher ghi xuong hdd sau. Can le toi thieu 4096 (replica_align).
func (m *Manager) WriteSSD(ctx context.Context, hdd OffsetWriter, wal WALStore, align uint64, bucket, window string, windowEnd time.Time, rec *Record) (Location, error) {
	return m.write(ctx, nil, &ssdTarget{hdd: hdd, wal: wal}, align, bucket, window, windowEnd, rec)
}

func (m *Manager) write(ctx context.Context, store Appender, ssd *ssdTarget, align uint64, bucket, window string, windowEnd time.Time, rec *Record) (Location, error) {
	m.mu.Lock()
	m.init()
	lanes := m.Params.Lanes
	if align == 0 && m.Params.ReplicaAlign > 0 {
		align = m.Params.ReplicaAlign // pool replica: lo tiep theo bat dau o bien block
	}
	m.mu.Unlock()
	if ssd != nil && align < 4096 {
		return Location{}, ErrNoWAL
	}
	size := int64(rec.EncodedLen())
	lane, pending := m.pickLane(bucket, lanes, size)
	defer func() { pending.n.Add(-1); pending.bytes.Add(-size) }()
	t0 := time.Now()
	for attempt := 0; attempt < 3; attempt++ {
		w := m.get(store, ssd, align, bucket, window, windowEnd, lane)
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

func (m *Manager) get(store Appender, ssd *ssdTarget, align uint64, bucket, window string, windowEnd time.Time, lane int) *writer {
	k := fmt.Sprintf("%s|%s|%d", bucket, window, lane)
	if ssd != nil {
		k += "|ssd" // doi ack cua bucket khi dang chay: writer cu tu het han, khong lan che do
	}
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
		store: store, ssd: ssd, m: m, man: m.Seqs, hook: m.Hook, st: &m.stats, ch: make(chan writeReq), stopped: make(chan struct{}),
		quit: m.quit, seq: m.nextSeq[k], verified: ssd != nil && p.InstanceUnique,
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
		m.gate = newSmoothGate(m.Params.WAL.MaxPending, m.Params.WAL.ReleaseSmooth)
		if n := m.Params.WAL.FlushParallel; n > 0 {
			m.flushSem = make(chan struct{}, n)
		}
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
	// Moi writer da seal flusher cua no: cho flush het va xoa WAL; qua han thi de lai cho khoi phuc.
	done := make(chan struct{})
	go func() { m.flushWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(m.Params.WAL.CloseTimeout):
		m.fmu.Lock()
		for f := range m.flushers {
			select {
			case <-f.abort:
			default:
				close(f.abort)
			}
		}
		m.fmu.Unlock()
		select {
		case <-done:
		case <-time.After(5 * time.Second): // ghi HDD ket cung: bo, WAL con lai cho khoi phuc
		}
	}
}

// PendingAge tra tuoi cua du lieu da ack lau nhat chua flush (0: khong co).
func (m *Manager) PendingAge() time.Duration {
	m.fmu.Lock()
	defer m.fmu.Unlock()
	var oldest time.Duration
	now := time.Now()
	for f := range m.flushers {
		if a := f.oldestAge(now); a > oldest {
			oldest = a
		}
	}
	return oldest
}

// PendingBytes tra tong byte da ack chua flush xuong HDD.
func (m *Manager) PendingBytes() int64 { return m.stats.WALPending.Load() }
