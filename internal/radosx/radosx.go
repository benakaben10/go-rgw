// Package radosx boc go-ceph: gioi han so thao tac dong thoi, thoi gian cho va metrics.
// Day la package duy nhat goi go-ceph; phan con lai cua gateway kiem thu duoc khong can cum Ceph.
package radosx

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ceph/go-ceph/rados"
	"github.com/prometheus/client_golang/prometheus"
)

// Config cau hinh ket noi RADOS.
type Config struct {
	ConfFile string // duong dan ceph.conf
	User     string // ten client, vi du "packgw" (khong co tien to "client.")
	Keyring  string // duong dan keyring
	// MaxOps gioi han so thao tac dang cho tren moi instance; moi thao tac chan mot luong OS.
	MaxOps int
	// OpTimeout dat rados_osd_op_timeout va rados_mon_op_timeout: thao tac qua han tra loi thay vi treo.
	OpTimeout time.Duration
	// InflightOpBytes dat objecter_inflight_op_bytes (0: giu mac dinh cua Ceph, 100 MiB).
	InflightOpBytes int64
	// RWContexts la so IOContext rieng cho cac cap doc-roi-ghi can phien ban object.
	RWContexts int
}

var (
	// ErrNotFound: object khong ton tai.
	ErrNotFound = errors.New("radosx: object khong ton tai")
	// ErrConflict: dieu kien phien ban hoac tao doc quyen that bai vi co ghi khac chen vao.
	ErrConflict = errors.New("radosx: xung dot phien ban")
	// ErrBusy: lock dang bi instance khac giu.
	ErrBusy = errors.New("radosx: lock dang bi giu")
	// ErrUnaligned: OSD tu choi vi offset ghi khong can le. Tren pool EC, OSD chi kiem offset
	// (= kich thuoc hien tai cua object), khong kiem do dai: mot lan append lech van thanh cong
	// nhung moi lan append sau do vao object do deu bi tu choi (PrimaryLogPG.cc, Ceph 19.2.7).
	ErrUnaligned = errors.New("radosx: offset khong can le")
)

// lockMayRenew la LIBRADOS_LOCK_FLAG_MAY_RENEW: cho phep chinh chu gia han lock.
var lockMayRenew byte = 1

// Conn la mot ket noi toi cum.
type Conn struct {
	c   *rados.Conn
	sem chan struct{}
	m   *metrics
}

// Connect mo ket noi. reg co the nil.
func Connect(cfg Config, reg prometheus.Registerer) (*Conn, error) {
	if cfg.MaxOps <= 0 {
		cfg.MaxOps = 256
	}
	if cfg.OpTimeout <= 0 {
		cfg.OpTimeout = 30 * time.Second
	}
	c, err := rados.NewConnWithUser(cfg.User)
	if err != nil {
		return nil, fmt.Errorf("radosx: tao ket noi: %w", err)
	}
	if cfg.ConfFile != "" {
		err = c.ReadConfigFile(cfg.ConfFile)
	} else {
		err = c.ReadDefaultConfigFile()
	}
	if err != nil {
		return nil, fmt.Errorf("radosx: doc ceph.conf: %w", err)
	}
	secs := strconv.Itoa(int(cfg.OpTimeout.Seconds()))
	opts := map[string]string{
		"rados_osd_op_timeout": secs,
		"rados_mon_op_timeout": secs,
		"client_mount_timeout": secs,
	}
	if cfg.InflightOpBytes > 0 {
		opts["objecter_inflight_op_bytes"] = strconv.FormatInt(cfg.InflightOpBytes, 10)
	}
	if cfg.Keyring != "" {
		opts["keyring"] = cfg.Keyring
	}
	for k, v := range opts {
		if err := c.SetConfigOption(k, v); err != nil {
			return nil, fmt.Errorf("radosx: dat %s: %w", k, err)
		}
	}
	if err := c.Connect(); err != nil {
		return nil, fmt.Errorf("radosx: ket noi cum: %w", err)
	}
	return &Conn{c: c, sem: make(chan struct{}, cfg.MaxOps), m: newMetrics(reg)}, nil
}

// Close dong ket noi.
func (c *Conn) Close() { c.c.Shutdown() }

// do chay mot thao tac go-ceph trong semaphore va ghi metrics.
// Thao tac da bat dau thi khong huy duoc; ctx chi tac dung khi dang cho semaphore.
func (c *Conn) do(ctx context.Context, op string, fn func() error) error {
	start := time.Now()
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		c.m.observe(op, "queue_timeout", start)
		return ctx.Err()
	}
	c.m.inflight.Inc()
	err := fn()
	c.m.inflight.Dec()
	<-c.sem
	c.m.observe(op, result(err), start)
	return err
}

func result(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrBusy):
		return "busy"
	}
	return "error"
}

// Ping kiem ket noi toi mon con song; dung cho health check.
func (c *Conn) Ping(ctx context.Context) error {
	return c.do(ctx, "ping", func() error {
		_, err := c.c.GetClusterStats()
		return err
	})
}

// Pool la mot pool da mo.
type Pool struct {
	conn *Conn
	name string
	io   *rados.IOContext
	rw   chan *rados.IOContext
	// balance: doc tu bat ky ban sao nao thay vi chi primary (LIBRADOS_OPERATION_BALANCE_READS).
	// Chi dung cho pool replica: du lieu da xac nhan nam tren moi ban sao.
	balance bool
}

// SetBalancedReads bat/tat doc can bang giua cac ban sao (chi nen bat tren pool replica).
func (p *Pool) SetBalancedReads(on bool) { p.balance = on }

// OpenPool mo pool, kem rwContexts IOContext rieng cho cac cap doc-roi-ghi.
func (c *Conn) OpenPool(name string, rwContexts int) (*Pool, error) {
	if rwContexts <= 0 {
		rwContexts = 16
	}
	io, err := c.c.OpenIOContext(name)
	if err != nil {
		return nil, fmt.Errorf("radosx: mo pool %s: %w", name, err)
	}
	p := &Pool{conn: c, name: name, io: io, rw: make(chan *rados.IOContext, rwContexts)}
	for i := 0; i < rwContexts; i++ {
		x, err := c.c.OpenIOContext(name)
		if err != nil {
			p.Close()
			return nil, fmt.Errorf("radosx: mo pool %s: %w", name, err)
		}
		p.rw <- x
	}
	return p, nil
}

// Name tra ten pool.
func (p *Pool) Name() string { return p.name }

// Close giai phong cac IOContext.
func (p *Pool) Close() {
	p.io.Destroy()
	for {
		select {
		case x := <-p.rw:
			x.Destroy()
		default:
			return
		}
	}
}

// Alignment tra yeu cau can le cua pool (pool EC khong bat overwrite) va do dai can le.
func (p *Pool) Alignment(ctx context.Context) (required bool, align uint64, err error) {
	err = p.conn.do(ctx, "alignment", func() error {
		var e error
		if required, e = p.io.RequiresAlignment(); e != nil || !required {
			return e
		}
		align, e = p.io.Alignment()
		return e
	})
	return required, align, mapErr(err)
}

// Append ghi them vao cuoi object. Tren pool can le, len(data) phai la boi so cua Alignment.
func (p *Pool) Append(ctx context.Context, oid string, data []byte) error {
	return mapErr(p.conn.do(ctx, "append", func() error { return p.io.Append(oid, data) }))
}

// WriteAt ghi data vao object tai offset tuong minh (khong append; object chua co thi duoc tao,
// phan truoc offset la byte 0). Tren pool EC can le thi offset va do dai phai can le; WAL va
// flush ack=ssd chi dung tren pool replica.
func (p *Pool) WriteAt(ctx context.Context, oid string, data []byte, off uint64) error {
	return mapErr(p.conn.do(ctx, "write_at", func() error { return p.io.Write(oid, data, off) }))
}

// Read doc toi da len(buf) byte tu offset.
func (p *Pool) Read(ctx context.Context, oid string, buf []byte, off uint64) (int, error) {
	var n int
	err := p.conn.do(ctx, "read", func() error {
		if !p.balance {
			var e error
			n, e = p.io.Read(oid, buf, off)
			return e
		}
		op := rados.CreateReadOp()
		defer op.Release()
		st := op.Read(off, buf)
		if e := op.Operate(p.io, oid, rados.OperationBalanceReads); e != nil {
			return e
		}
		n = int(st.BytesRead)
		return nil
	})
	return n, mapErr(err)
}

// Stat tra kich thuoc va mtime cua object.
func (p *Pool) Stat(ctx context.Context, oid string) (size uint64, mtime time.Time, err error) {
	err = p.conn.do(ctx, "stat", func() error {
		st, e := p.io.Stat(oid)
		size, mtime = st.Size, st.ModTime
		return e
	})
	return size, mtime, mapErr(err)
}

// Remove xoa object.
func (p *Pool) Remove(ctx context.Context, oid string) error {
	return mapErr(p.conn.do(ctx, "remove", func() error { return p.io.Delete(oid) }))
}

// Versioned la ket qua doc omap kem phien ban object, dung cho ghi co dieu kien.
type Versioned struct {
	Values  map[string][]byte
	Exists  bool   // object index da ton tai
	Version uint64 // phien ban object luc doc; 0 neu chua ton tai
}

// OmapGet doc cac khoa omap va phien ban object trong mot read op. Phien ban lay qua
// GetLastVersion, von gan voi IOContext, nen dung mot IOContext rieng cho ca hai buoc.
func (p *Pool) OmapGet(ctx context.Context, oid string, keys []string) (Versioned, error) {
	var out Versioned
	select {
	case x := <-p.rw:
		defer func() { p.rw <- x }()
		err := p.conn.do(ctx, "omap_get", func() error {
			op := rados.CreateReadOp()
			defer op.Release()
			step := op.GetOmapValuesByKeys(keys)
			if e := op.Operate(x, oid, rados.OperationNoFlag); e != nil {
				return e
			}
			out.Values = map[string][]byte{}
			for {
				kv, e := step.Next()
				if e != nil {
					return e
				}
				if kv == nil {
					break
				}
				out.Values[kv.Key] = append([]byte(nil), kv.Value...)
			}
			v, e := x.GetLastVersion()
			out.Exists, out.Version = true, v
			return e
		})
		err = mapErr(err)
		if errors.Is(err, ErrNotFound) {
			return Versioned{Values: map[string][]byte{}}, nil
		}
		return out, err
	case <-ctx.Done():
		return out, ctx.Err()
	}
}

// OmapSetIf ghi cac cap khoa omap neu object van o phien ban da doc: AssertVersion khi
// object da ton tai, tao doc quyen khi chua. Co ghi khac chen vao thi tra ErrConflict.
func (p *Pool) OmapSetIf(ctx context.Context, oid string, base Versioned, pairs map[string][]byte) error {
	return mapErr(p.conn.do(ctx, "omap_set_if", func() error {
		op := rados.CreateWriteOp()
		defer op.Release()
		if base.Exists {
			op.AssertVersion(base.Version)
		} else {
			op.Create(rados.CreateExclusive)
		}
		op.SetOmap(pairs)
		return op.Operate(p.io, oid, rados.OperationNoFlag)
	}))
}

// OmapSet ghi khong dieu kien (che do dedupe=trust va manifest).
func (p *Pool) OmapSet(ctx context.Context, oid string, pairs map[string][]byte) error {
	return mapErr(p.conn.do(ctx, "omap_set", func() error {
		op := rados.CreateWriteOp()
		defer op.Release()
		op.SetOmap(pairs)
		return op.Operate(p.io, oid, rados.OperationNoFlag)
	}))
}

// OmapRemove xoa cac khoa omap.
func (p *Pool) OmapRemove(ctx context.Context, oid string, keys []string) error {
	return mapErr(p.conn.do(ctx, "omap_remove", func() error {
		op := rados.CreateWriteOp()
		defer op.Release()
		op.RmOmapKeys(keys)
		return op.Operate(p.io, oid, rados.OperationNoFlag)
	}))
}

// OmapList doc omap theo khoang: khoa lon hon startAfter, co tien to prefix, toi da max.
func (p *Pool) OmapList(ctx context.Context, oid, startAfter, prefix string, max int64, fn func(key string, val []byte)) error {
	// OSD tra toi da osd_max_omap_entries_per_request (1024) entry moi lan va bao co con hay khong;
	// lap tiep tu khoa cuoi toi khi het hoac du max (max <= 0: khong gioi han).
	const page = 1000
	var got int64
	for {
		want := int64(page)
		if max > 0 && max-got < want {
			want = max - got
		}
		var n int64
		more := false
		err := mapErr(p.conn.do(ctx, "omap_list", func() error {
			op := rados.CreateReadOp()
			defer op.Release()
			step := op.GetOmapValues(startAfter, prefix, uint64(want))
			if err := op.Operate(p.io, oid, rados.OperationNoFlag); err != nil {
				return err
			}
			for {
				kv, err := step.Next()
				if err != nil {
					return err
				}
				if kv == nil {
					break
				}
				fn(kv.Key, kv.Value)
				startAfter = kv.Key
				n++
			}
			more = step.More()
			return nil
		}))
		if err != nil {
			return err
		}
		got += n
		if !more || n == 0 || (max > 0 && got >= max) {
			return nil
		}
	}
}

// LockExclusive lay hoac gia han (cung cookie) lock doc quyen co thoi han; lock dang bi
// instance khac giu tra ErrBusy. Lock tren object chua ton tai se tao object rong. Luu y: gia han
// khi lock da het han va chua ai lay se lay lai lock mot cach im lang; nguoi goi (WAL) tu theo
// doi thoi han thue de khong tin lock sau khi no co the da het han.
func (p *Pool) LockExclusive(ctx context.Context, oid, name, cookie, desc string, d time.Duration) error {
	return mapErr(p.conn.do(ctx, "lock", func() error {
		flags := lockMayRenew
		rc, e := p.io.LockExclusive(oid, name, cookie, desc, d, &flags)
		if e != nil {
			return e
		}
		switch rc {
		case 0:
			return nil
		case -int(syscall.EBUSY):
			return ErrBusy
		}
		return fmt.Errorf("radosx: lock tra ma %d", rc)
	}))
}

// Unlock nha lock.
func (p *Pool) Unlock(ctx context.Context, oid, name, cookie string) error {
	return mapErr(p.conn.do(ctx, "unlock", func() error {
		rc, e := p.io.Unlock(oid, name, cookie)
		if e != nil {
			return e
		}
		if rc != 0 && rc != -int(syscall.ENOENT) {
			return fmt.Errorf("radosx: unlock tra ma %d", rc)
		}
		return nil
	}))
}

// mapErr doi loi go-ceph sang loi cua package.
func mapErr(err error) error {
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) || errors.Is(err, ErrBusy) || errors.Is(err, ErrUnaligned) {
		return err
	}
	if errors.Is(err, rados.ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	var ec interface{ ErrorCode() int }
	if errors.As(err, &ec) {
		switch -ec.ErrorCode() {
		case int(syscall.ENOENT):
			return fmt.Errorf("%w: %v", ErrNotFound, err)
		case int(syscall.EEXIST), int(syscall.ERANGE), int(syscall.EOVERFLOW):
			// EEXIST: tao doc quyen that bai; ERANGE/EOVERFLOW: AssertVersion lech.
			return fmt.Errorf("%w: %v", ErrConflict, err)
		case int(syscall.EOPNOTSUPP):
			return fmt.Errorf("%w: %v", ErrUnaligned, err)
		}
	}
	return err
}

type metrics struct {
	lat      *prometheus.HistogramVec
	inflight prometheus.Gauge
}

func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		lat: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "packgw_rados_op_seconds",
			Help:    "Thoi gian thao tac RADOS, tinh ca thoi gian cho semaphore.",
			Buckets: prometheus.ExponentialBuckets(0.0005, 2, 16),
		}, []string{"op", "result"}),
		inflight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "packgw_rados_inflight_ops", Help: "So thao tac RADOS dang chay.",
		}),
	}
	if reg != nil {
		reg.MustRegister(m.lat, m.inflight)
	}
	return m
}

func (m *metrics) observe(op, res string, start time.Time) {
	m.lat.WithLabelValues(op, res).Observe(time.Since(start).Seconds())
}

// CountPrefix dem object co ten bat dau bang prefix (quet ca pool; chi dung cho do dac/kiem thu).
func (p *Pool) CountPrefix(prefix string) (int, error) {
	it, err := p.io.Iter()
	if err != nil {
		return 0, err
	}
	defer it.Close()
	n := 0
	for it.Next() {
		if strings.HasPrefix(it.Value(), prefix) {
			n++
		}
	}
	return n, it.Err()
}

// ListPrefix tra ten moi object trong pool bat dau bang prefix.
func (p *Pool) ListPrefix(prefix string) ([]string, error) {
	it, err := p.io.Iter()
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []string
	for it.Next() {
		if strings.HasPrefix(it.Value(), prefix) {
			out = append(out, it.Value())
		}
	}
	return out, it.Err()
}

// Exists cho biet object co ton tai khong (blob.Statter).
func (p *Pool) Exists(ctx context.Context, oid string) (bool, error) {
	_, _, err := p.Stat(ctx, oid)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
