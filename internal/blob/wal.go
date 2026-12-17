package blob

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"packgw/internal/radosx"
)

// Che do ack: ssd. Moi lo duoc ghi vao object WAL ("wal.<ten blob>") tren pool SSD replica 3 tai
// DUNG offset ma lo se nam trong blob HDD; sau khi WAL commit thi PUT duoc tra loi. Flusher cua
// tung blob gom cac lo da commit va ghi xuong blob HDD tuan tu, lien tuc, bang mot lan ghi lon.
// Xem docs/DESIGN-rep3.md, "Che do ack tren SSD".

// WALPrefix la tien to ten object WAL.
const WALPrefix = "wal."

// WALName tra ten object WAL cua blob.
func WALName(blobName string) string { return WALPrefix + blobName }

// BlobNameOfWAL tra ten blob tu ten object WAL.
func BlobNameOfWAL(wal string) (string, bool) { return strings.CutPrefix(wal, WALPrefix) }

// ParseName tach ten blob thanh (bucket, cua so, instance, seq). Ten bucket co the chua "."; cac
// truong con lai khong (instance da bo dau ".").
func ParseName(name string) (bucket, window, instance string, seq uint32, ok bool) {
	rest, ok := strings.CutPrefix(name, "blob.")
	if !ok {
		return
	}
	p := strings.Split(rest, ".")
	if len(p) < 4 {
		return "", "", "", 0, false
	}
	n, err := strconv.ParseUint(p[len(p)-1], 10, 32)
	if err != nil {
		return "", "", "", 0, false
	}
	return strings.Join(p[:len(p)-3], "."), p[len(p)-3], p[len(p)-2], uint32(n), true
}

// OffsetWriter ghi theo offset tuong minh (radosx.Pool thoa).
type OffsetWriter interface {
	WriteAt(ctx context.Context, oid string, data []byte, off uint64) error
}

// WALStore la pool WAL (radosx.Pool thoa interface nay).
type WALStore interface {
	OffsetWriter
	Read(ctx context.Context, oid string, buf []byte, off uint64) (int, error)
	Stat(ctx context.Context, oid string) (uint64, time.Time, error)
	Exists(ctx context.Context, oid string) (bool, error)
	Remove(ctx context.Context, oid string) error
	LockExclusive(ctx context.Context, oid, name, cookie, desc string, d time.Duration) error
	Unlock(ctx context.Context, oid, name, cookie string) error
}

// BlobStore la pool du lieu (HDD) phia khoi phuc: ghi theo offset va biet kich thuoc blob.
type BlobStore interface {
	OffsetWriter
	Stat(ctx context.Context, oid string) (uint64, time.Time, error)
}

var (
	// ErrBackpressure: qua nhieu byte da ack chua flush xuong HDD va cho qua lau.
	ErrBackpressure = errors.New("blob: qua nhieu byte WAL cho flush")
	// ErrLeaseLost: khong con chac gateway nay giu khoa WAL cua blob.
	ErrLeaseLost = errors.New("blob: mat khoa WAL")
	// ErrNoWAL: bucket ack: ssd nhung thieu pool WAL hoac can le.
	ErrNoWAL = errors.New("blob: ack ssd can pool WAL va replica_align >= 4096")
)

// WALLockName la ten lock RADOS tren object WAL.
const WALLockName = "packgw.wal"

// WALParams dieu chinh WAL va flusher.
type WALParams struct {
	FlushBytes    int           // flush khi du byte cho (mac dinh 8 MiB)
	FlushInterval time.Duration // hoac khi du lieu cho lau nhat qua nguong nay (mac dinh 1 s)
	MaxPending    int64         // tran byte da ack chua flush (mac dinh 256 MiB)
	PendingWait   time.Duration // PUT cho ap luc nguoc toi da (mac dinh 5 s)
	LockTTL       time.Duration // thoi han khoa WAL (mac dinh 30 s)
	CloseTimeout  time.Duration // Close cho flush toi da (mac dinh 30 s)
	RetryMin      time.Duration // backoff khi ghi HDD loi (mac dinh 100 ms), nhan doi toi RetryMax
	RetryMax      time.Duration // (mac dinh 5 s)
}

func (p *WALParams) defaults() {
	if p.FlushBytes <= 0 {
		p.FlushBytes = 8 << 20
	}
	if p.FlushInterval <= 0 {
		p.FlushInterval = time.Second
	}
	if p.MaxPending <= 0 {
		p.MaxPending = 256 << 20
	}
	if p.PendingWait <= 0 {
		p.PendingWait = 5 * time.Second
	}
	if p.LockTTL <= 0 {
		p.LockTTL = 30 * time.Second
	}
	if p.CloseTimeout <= 0 {
		p.CloseTimeout = 30 * time.Second
	}
	if p.RetryMin <= 0 {
		p.RetryMin = 100 * time.Millisecond
	}
	if p.RetryMax <= 0 {
		p.RetryMax = 5 * time.Second
	}
}

// maxFlushWrite: moi lan ghi HDD toi da bay nhieu byte (OSD gioi han osd_max_write_size = 90 MiB).
const maxFlushWrite = 32 << 20

// ssdTarget la hai pool cua mot writer ack: ssd.
type ssdTarget struct {
	hdd OffsetWriter
	wal WALStore
}

// ---- ap luc nguoc ----

// gate gioi han tong byte da ack chua flush; acquire cho khi co cho (tru khi gate rong: mot yeu
// cau lon hon tran van duoc qua de khong tu khoa).
type gate struct {
	mu   sync.Mutex
	used int64
	max  int64
	wake chan struct{}
}

func newGate(max int64) *gate { return &gate{max: max, wake: make(chan struct{})} }

// acquire tra (blocked, err): blocked=true neu phai cho it nhat mot lan.
func (g *gate) acquire(ctx context.Context, n int64, wait time.Duration) (bool, error) {
	var timer *time.Timer
	blocked := false
	for {
		g.mu.Lock()
		if g.used == 0 || g.used+n <= g.max {
			g.used += n
			g.mu.Unlock()
			if timer != nil {
				timer.Stop()
			}
			return blocked, nil
		}
		ch := g.wake
		g.mu.Unlock()
		blocked = true
		if timer == nil {
			timer = time.NewTimer(wait)
		}
		select {
		case <-ch:
		case <-ctx.Done():
			timer.Stop()
			return blocked, ctx.Err()
		case <-timer.C:
			return blocked, ErrBackpressure
		}
	}
}

func (g *gate) release(n int64) {
	if n == 0 {
		return
	}
	g.mu.Lock()
	g.used -= n
	close(g.wake)
	g.wake = make(chan struct{})
	g.mu.Unlock()
}

func (g *gate) inUse() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.used
}

// ---- thue khoa WAL ----

var epoch = time.Now()

func nowNanos() int64 { return int64(time.Since(epoch)) + 1 }

// lease giu khoa RADOS cua mot object WAL va gia han dinh ky. valid() chi true khi da biet chac
// khoa con thue (tinh tu luc BAT DAU lan gia han thanh cong, tru du phong), nen mot gateway bi
// treo khong the tiep tuc ack sau khi nguoi khoi phuc co the da lay WAL.
type lease struct {
	wal    WALStore
	oid    string
	cookie string
	ttl    time.Duration
	until  atomic.Int64 // nanos (epoch) toi luc nay thi thue con hieu luc
	lost   chan struct{}
	isLost atomic.Bool
	stop   chan struct{}
	done   chan struct{}
}

func (l *lease) margin() time.Duration { return l.ttl / 5 }

func acquireLease(ctx context.Context, wal WALStore, oid, cookie string, ttl time.Duration) (*lease, error) {
	t0 := nowNanos()
	if err := wal.LockExclusive(ctx, oid, WALLockName, cookie, "packgw wal", ttl); err != nil {
		return nil, err
	}
	l := &lease{wal: wal, oid: oid, cookie: cookie, ttl: ttl, lost: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	l.until.Store(t0 + int64(ttl-l.margin()))
	go l.run()
	return l, nil
}

func (l *lease) valid() bool { return !l.isLost.Load() && nowNanos() < l.until.Load() }

func (l *lease) markLost() {
	if l.isLost.CompareAndSwap(false, true) {
		l.until.Store(0)
		close(l.lost)
	}
}

func (l *lease) run() {
	defer close(l.done)
	tk := time.NewTicker(l.ttl / 3)
	defer tk.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-tk.C:
		}
		t0 := nowNanos()
		ctx, cancel := context.WithTimeout(context.Background(), l.ttl/3)
		err := l.wal.LockExclusive(ctx, l.oid, WALLockName, l.cookie, "packgw wal", l.ttl)
		cancel()
		switch {
		case err == nil:
			// Chi keo dai neu chua mat: sau khi mat khong bao gio hoi sinh.
			if !l.isLost.Load() && nowNanos() < l.until.Load() {
				l.until.Store(t0 + int64(l.ttl-l.margin()))
			}
		case errors.Is(err, radosx.ErrBusy):
			l.markLost()
			return
		}
	}
}

// stopRenew dung goroutine gia han (khoa tu het han sau TTL neu khong ai nha).
func (l *lease) stopRenew() {
	select {
	case <-l.stop:
	default:
		close(l.stop)
	}
	<-l.done
}

// unlock nha khoa neu van la cua minh.
func (l *lease) unlock() {
	if l.isLost.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	l.wal.Unlock(ctx, l.oid, WALLockName, l.cookie)
	cancel()
}

// release dung gia han; unlock=true thi nha khoa.
func (l *lease) release(unlock bool) {
	l.stopRenew()
	if unlock {
		l.unlock()
	}
}

// ---- flusher ----

type chunk struct {
	buf      []byte // da can le, bat dau o offset off cua blob
	class    int
	off      uint64
	reserved int64
	at       time.Time
}

// flusher ghi du lieu da commit WAL cua mot blob xuong blob HDD.
type flusher struct {
	m       *Manager
	blobOid string
	walOid  string
	hdd     OffsetWriter
	wal     WALStore
	lease   *lease

	mu         sync.Mutex
	chunks     []chunk
	pending    int // byte trong chunks
	inflightAt time.Time
	flushed    uint64 // = kich thuoc blob HDD (khi khong co loi dang cho)
	sealed     bool
	finished   bool
	dropped    bool // flusher da bo (mat khoa / abort): lo giao them thi tra ngan sach ngay

	wake  chan struct{}
	abort chan struct{}
	done  chan struct{}
}

func (m *Manager) newFlusher(ctx context.Context, blobOid string, t *ssdTarget) (*flusher, error) {
	walOid := WALName(blobOid)
	l, err := acquireLease(ctx, t.wal, walOid, m.Instance, m.Params.WAL.LockTTL)
	if err != nil {
		return nil, err
	}
	f := &flusher{m: m, blobOid: blobOid, walOid: walOid, hdd: t.hdd, wal: t.wal, lease: l,
		wake: make(chan struct{}, 1), abort: make(chan struct{}), done: make(chan struct{})}
	m.fmu.Lock()
	if m.flushers == nil {
		m.flushers = map[*flusher]struct{}{}
	}
	m.flushers[f] = struct{}{}
	m.fmu.Unlock()
	m.flushWG.Add(1)
	go f.run()
	return f, nil
}

// add giao mot lo da commit WAL cho flusher (flusher so huu buf tu day).
func (f *flusher) add(buf []byte, class int, off uint64, reserved int64) {
	f.mu.Lock()
	if f.dropped {
		f.mu.Unlock()
		// Du lieu da o trong WAL (da ack); nguoi khoi phuc xu ly.
		putBuf(buf, class)
		f.m.gate.release(reserved)
		return
	}
	f.chunks = append(f.chunks, chunk{buf: buf, class: class, off: off, reserved: reserved, at: time.Now()})
	f.pending += len(buf)
	f.mu.Unlock()
	f.m.stats.WALPending.Add(int64(len(buf)))
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// seal bao blob da dong (khong con lo moi): flush het roi xoa WAL.
func (f *flusher) seal() {
	f.mu.Lock()
	f.sealed = true
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *flusher) oldestAge(now time.Time) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var t time.Time
	if !f.inflightAt.IsZero() {
		t = f.inflightAt
	} else if len(f.chunks) > 0 {
		t = f.chunks[0].at
	}
	if t.IsZero() {
		return 0
	}
	return now.Sub(t)
}

func (f *flusher) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-f.abort:
		return false
	case <-f.lease.lost:
		return false
	}
}

func (f *flusher) run() {
	defer f.m.flushWG.Done()
	defer close(f.done)
	defer func() {
		f.m.fmu.Lock()
		delete(f.m.flushers, f)
		f.m.fmu.Unlock()
	}()
	p := f.m.Params.WAL
	for {
		f.mu.Lock()
		var take []chunk
		total := 0
		wait := p.FlushInterval
		switch {
		case len(f.chunks) > 0 && (f.pending >= p.FlushBytes || f.sealed || time.Since(f.chunks[0].at) >= p.FlushInterval):
			for len(f.chunks) > 0 && (len(take) == 0 || total+len(f.chunks[0].buf) <= maxFlushWrite) {
				take = append(take, f.chunks[0])
				total += len(f.chunks[0].buf)
				f.chunks = f.chunks[1:]
			}
			f.pending -= total
			f.inflightAt = take[0].at
		case len(f.chunks) > 0:
			wait = p.FlushInterval - time.Since(f.chunks[0].at)
		case f.sealed:
			f.finished = true
		}
		fin := f.finished
		f.mu.Unlock()

		if fin {
			f.finish()
			return
		}
		if take != nil {
			if !f.flushWrite(take, total) {
				f.dropAll(take)
				return
			}
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-f.wake:
		case <-t.C:
		case <-f.abort:
			t.Stop()
			f.dropAll(nil)
			return
		case <-f.lease.lost:
			t.Stop()
			f.dropAll(nil)
			return
		}
		t.Stop()
	}
}

// flushWrite ghi take (lien tuc tu f.flushed) xuong HDD, thu lai co backoff toi khi duoc.
// false: bi huy (abort) hoac mat khoa; du lieu van con trong WAL.
func (f *flusher) flushWrite(take []chunk, total int) bool {
	data := take[0].buf
	var assembled []byte
	var aclass int
	if len(take) > 1 {
		assembled, aclass = getBuf(uint64(total))
		for _, c := range take {
			assembled = append(assembled, c.buf...)
		}
		data = assembled
	}
	if take[0].off != f.flushed {
		// Khong the xay ra: lo duoc giao theo thu tu va lien tuc (loi lap trinh). Khong ghi lech cho:
		// bo flusher nay, du lieu van o WAL cho nguoi khoi phuc.
		f.m.stats.FlushErrors.Add(1)
		if assembled != nil {
			putBuf(assembled, aclass)
		}
		return false
	}
	p := f.m.Params.WAL
	backoff := p.RetryMin
	for {
		select {
		case <-f.abort:
			return false
		case <-f.lease.lost:
			return false
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), f.m.Params.OpTimeout)
		t0 := time.Now()
		err := f.hdd.WriteAt(ctx, f.blobOid, data, f.flushed)
		cancel()
		if err == nil {
			f.m.stats.FlushNanos.Add(uint64(time.Since(t0)))
			break
		}
		f.m.stats.FlushErrors.Add(1)
		if !f.sleep(backoff) {
			return false
		}
		if backoff *= 2; backoff > p.RetryMax {
			backoff = p.RetryMax
		}
	}
	var res int64
	for _, c := range take {
		res += c.reserved
		putBuf(c.buf, c.class)
	}
	if assembled != nil {
		putBuf(assembled, aclass)
	}
	f.mu.Lock()
	f.flushed += uint64(total)
	f.inflightAt = time.Time{}
	f.mu.Unlock()
	f.m.stats.FlushBytes.Add(uint64(total))
	f.m.stats.Flushes.Add(1)
	f.m.stats.WALPending.Add(-int64(total))
	f.m.gate.release(res)
	return true
}

// finish: blob da flush het, xoa WAL (thu lai toi khi duoc hoac bi huy; con WAL thi khoi phuc xu ly).
// Dung gia han truoc khi xoa: gia han sau khi xoa se tao lai object WAL rong.
func (f *flusher) finish() {
	f.lease.stopRenew()
	backoff := f.m.Params.WAL.RetryMin
	for {
		ctx, cancel := context.WithTimeout(context.Background(), f.m.Params.OpTimeout)
		err := f.wal.Remove(ctx, f.walOid)
		cancel()
		if err == nil || errors.Is(err, radosx.ErrNotFound) {
			return // object da xoa keo theo khoa
		}
		if !f.sleep(backoff) {
			f.lease.unlock()
			return
		}
		if backoff *= 2; backoff > f.m.Params.WAL.RetryMax {
			backoff = f.m.Params.WAL.RetryMax
		}
	}
}

// dropAll bo du lieu con trong bo nho (da o trong WAL, nguoi khoi phuc se ghi) va tra ngan sach.
func (f *flusher) dropAll(taken []chunk) {
	f.mu.Lock()
	f.dropped = true
	rest := f.chunks
	f.chunks, f.pending = nil, 0
	f.inflightAt = time.Time{}
	f.mu.Unlock()
	var res, bytes int64
	for _, cs := range [][]chunk{taken, rest} {
		for _, c := range cs {
			res += c.reserved
			bytes += int64(len(c.buf))
			putBuf(c.buf, c.class)
		}
	}
	f.m.stats.WALPending.Add(-bytes)
	f.m.gate.release(res)
	// Mat khoa thi khong nha (khong phai cua minh); abort luc Close thi nha de nguoi khac khoi phuc ngay.
	f.lease.release(true)
}

// ---- khoi phuc ----

// RecoverResult la ket qua khoi phuc mot WAL.
type RecoverResult int

const (
	RecoverBusy      RecoverResult = iota // chu so huu con song (khoa dang bi giu)
	RecoverGone                           // WAL da bien mat
	RecoverRecovered                      // da ghi xuong HDD (hoac HDD da du) va xoa WAL
	RecoverDiscarded                      // Discard: da xoa WAL khong ghi
)

// RecoverOpts la tham so khoi phuc.
type RecoverOpts struct {
	Cookie  string        // dinh danh nguoi khoi phuc (khac chu so huu)
	TTL     time.Duration // thoi han khoa trong luc khoi phuc
	Chunk   int           // doc/ghi tung doan (mac dinh 8 MiB)
	Discard bool          // chi xoa WAL (blob da het han)
	Hook    func(point string)
}

// RecoverWAL ghi phan WAL tu kich thuoc hien tai cua blob HDD toi het WAL xuong blob (dung
// offset, idempotent) roi xoa WAL. Chi lam khi lay duoc khoa WAL (chu cu da chet hoac het han).
func RecoverWAL(ctx context.Context, wal WALStore, hdd BlobStore, walOid string, o RecoverOpts) (RecoverResult, uint64, error) {
	blobOid, ok := BlobNameOfWAL(walOid)
	if !ok {
		return RecoverGone, 0, fmt.Errorf("blob: %q khong phai ten WAL", walOid)
	}
	if o.TTL <= 0 {
		o.TTL = 30 * time.Second
	}
	if o.Chunk <= 0 {
		o.Chunk = 8 << 20
	}
	// Khoa tren object chua co se tao object rong: kiem truoc de khong de lai object rac.
	if ex, err := wal.Exists(ctx, walOid); err != nil {
		return RecoverBusy, 0, err
	} else if !ex {
		return RecoverGone, 0, nil
	}
	l, err := acquireLease(ctx, wal, walOid, o.Cookie, o.TTL)
	if err != nil {
		if errors.Is(err, radosx.ErrBusy) {
			return RecoverBusy, 0, nil
		}
		return RecoverBusy, 0, err
	}
	// Khoa chi giu trong luc khoi phuc. Mat khoa giua chung: dung (chu cu co the da tro lai).
	defer l.release(true)
	if o.Discard {
		err := wal.Remove(ctx, walOid)
		if err != nil && !errors.Is(err, radosx.ErrNotFound) {
			return RecoverBusy, 0, err
		}
		return RecoverDiscarded, 0, nil
	}
	wsize, _, err := wal.Stat(ctx, walOid)
	if err != nil {
		if errors.Is(err, radosx.ErrNotFound) {
			return RecoverGone, 0, nil
		}
		return RecoverBusy, 0, err
	}
	hsize, _, err := hdd.Stat(ctx, blobOid)
	if err != nil {
		if !errors.Is(err, radosx.ErrNotFound) {
			return RecoverBusy, 0, err
		}
		hsize = 0
	}
	var wrote uint64
	buf := make([]byte, 0)
	for off := hsize; off < wsize; {
		n := min(uint64(o.Chunk), wsize-off)
		if uint64(cap(buf)) < n {
			buf = make([]byte, n)
		}
		b := buf[:n]
		got := 0
		for got < len(b) {
			m, err := wal.Read(ctx, walOid, b[got:], off+uint64(got))
			if err != nil {
				return RecoverBusy, wrote, err
			}
			if m == 0 {
				return RecoverBusy, wrote, fmt.Errorf("blob: WAL %s ngan hon kich thuoc da stat", walOid)
			}
			got += m
		}
		select {
		case <-l.lost:
			return RecoverBusy, wrote, ErrLeaseLost
		default:
		}
		if err := hdd.WriteAt(ctx, blobOid, b, off); err != nil {
			return RecoverBusy, wrote, err
		}
		wrote += n
		off += n
		if o.Hook != nil {
			o.Hook("recover.after_chunk")
		}
	}
	if !l.valid() {
		return RecoverBusy, wrote, ErrLeaseLost
	}
	if err := wal.Remove(ctx, walOid); err != nil && !errors.Is(err, radosx.ErrNotFound) {
		return RecoverBusy, wrote, err
	}
	return RecoverRecovered, wrote, nil
}
