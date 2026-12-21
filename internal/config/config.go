// Package config nap cau hinh gateway. Phan buckets nap lai duoc khi file doi, khong can
// khoi dong lai; cac phan khac chi doc luc khoi dong.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"packgw/internal/keyparse"
)

// Config la toan bo cau hinh.
type Config struct {
	Listen       string        `yaml:"listen"`
	InstanceAuto bool          `yaml:"-"`           // true khi instance_id do gateway tu sinh (duy nhat moi lan chay)
	InstanceID   string        `yaml:"instance_id"` // rong (nen de rong): hostname-thoidiem-ngaunhien, moi lan chay mot ID
	Backend      string        `yaml:"backend"`     // "rados" hoac "memory" (chi dev/test)
	Rados        Rados         `yaml:"rados"`
	RGW          RGW           `yaml:"rgw"`
	Limits       Limits        `yaml:"limits"`
	Blob         BlobParams    `yaml:"blob"`
	Expiry       Expiry        `yaml:"expiry"`
	WAL          WAL           `yaml:"wal"`
	ClockSkew    time.Duration `yaml:"clock_skew"`
	Buckets      []Bucket      `yaml:"buckets"`
}

type Rados struct {
	ConfFile  string `yaml:"conf"`
	User      string `yaml:"user"`
	Keyring   string `yaml:"keyring"`
	IndexPool string `yaml:"index_pool"`
	// BalanceReads doc blob tu bat ky ban sao nao tren pool replica (EC luon doc qua primary).
	BalanceReads *bool         `yaml:"balance_reads"`
	MaxOps       int           `yaml:"max_ops"`
	OpTimeout    time.Duration `yaml:"op_timeout"`
	RWContexts   int           `yaml:"rw_contexts"`
	// InflightOpBytes: objecter_inflight_op_bytes cua client librados (0: mac dinh cua Ceph, 100 MiB). Mot nguong dung
	// chung cho moi thao tac cua gateway: lo flush xuong HDD (nhieu MiB, giu nhieu giay) khong duoc chan thao tac nho tren SSD.
	InflightOpBytes int64 `yaml:"inflight_op_bytes"`
}

type RGW struct {
	Endpoint       string `yaml:"endpoint"`
	AdminAccessKey string `yaml:"admin_access_key"`
	// Secret cua tai khoan admin doc tu bien moi truong PACKGW_RGW_ADMIN_SECRET_KEY, khong nam trong file.
	adminSecretKey string
	CacheTTL       time.Duration `yaml:"cache_ttl"`
	NegativeTTL    time.Duration `yaml:"negative_cache_ttl"`
	Timeout        time.Duration `yaml:"timeout"`
}

// AdminSecretKey tra secret cua tai khoan admin (tu bien moi truong).
func (r RGW) AdminSecretKey() string { return r.adminSecretKey }

// BlobParams dieu chinh duong ghi theo lo.
type BlobParams struct {
	BatchWait  time.Duration `yaml:"batch_wait"`
	BatchBytes int           `yaml:"batch_bytes"`
	MaxBlob    uint64        `yaml:"max_blob"`
	Lanes      int           `yaml:"lanes"`
	// LanePolicy: "pack" (mac dinh, don vao lan thap nhat chua day) hoac "spread" (lan it viec nhat, hanh vi cu).
	LanePolicy string `yaml:"lane_policy"`
	// PackSpillBytes: nguong byte cho cua mot lan truoc khi object tran sang lan ke tiep (0: batch_bytes).
	PackSpillBytes int `yaml:"pack_spill_bytes"`
	// ReplicaAlign: can le lo (byte) tren pool replica; 0 = khong dem. Luy thua 2 trong [4096, 1 MiB].
	ReplicaAlign uint64 `yaml:"replica_align"`
	// DedupePeek: (dedupe: check) cho doc index song song toi da khoang nay truoc khi append de bo qua append khi key da ton tai; 0 = khong cho.
	DedupePeek time.Duration `yaml:"dedupe_peek"`
}

// WAL cau hinh che do ack: ssd (docs/DESIGN-rep3.md, "Che do ack tren SSD").
type WAL struct {
	// Pool: pool replica 3 tren SSD chua object WAL (vd pack.wal). Rong: khong bucket nao duoc ack: ssd.
	Pool string `yaml:"pool"`
	// FlushBytes / FlushInterval: ghi xuong blob HDD khi du byte hoac du lau, cai nao toi truoc.
	FlushBytes    int           `yaml:"flush_bytes"`
	FlushInterval time.Duration `yaml:"flush_interval"`
	// FlushMaxBytes: moi lan ghi xuong HDD toi da bay nhieu byte (nho thi tra ngan sach deu, mac dinh 32 MiB).
	// FlushParallel: so lan ghi HDD dong thoi toi da moi gateway (0 = khong gioi han).
	FlushMaxBytes int `yaml:"flush_max_bytes"`
	FlushParallel int `yaml:"flush_parallel"`
	// ReleaseSmooth: hang so thoi gian loc viec nha ngan sach khi co PUT cho (0 = nha ngay).
	ReleaseSmooth time.Duration `yaml:"release_smooth"`
	// MaxPendingBytes: tran byte da ack chua flush cua gateway; vuot thi PUT cho.
	MaxPendingBytes int64 `yaml:"max_pending_bytes"`
	// PendingWait: PUT cho toi da bay lau vi ap luc nguoc truoc khi tra 503 SlowDown.
	PendingWait     time.Duration `yaml:"pending_wait"`
	LockTTL         time.Duration `yaml:"lock_ttl"`
	RecoverInterval time.Duration `yaml:"recover_interval"`
}

// Expiry cau hinh job het han.
type Expiry struct {
	Enabled           bool          `yaml:"enabled"`
	Interval          time.Duration `yaml:"interval"` // 0: moi gio (bucket theo gio) / moi ngay (theo ngay)
	LockTTL           time.Duration `yaml:"lock_ttl"`
	DeleteConcurrency int           `yaml:"delete_concurrency"`
}

type Limits struct {
	MaxObjectSize   int64 `yaml:"max_object_size"`
	MaxInflightPuts int   `yaml:"max_inflight_puts"`
	// MaxInflightBytes: tong bo nho dem body PUT (0: max_inflight_puts*max_object_size).
	MaxInflightBytes int64 `yaml:"max_inflight_bytes"`
}

// Bucket la rule cua mot bucket source.
type Bucket struct {
	Name          string `yaml:"bucket"`
	RetentionDays int    `yaml:"retention_days"`
	Window        string `yaml:"window"` // hour | day
	DataPool      string `yaml:"data_pool"`
	KeyPattern    string `yaml:"key_pattern"`
	Dedupe        string `yaml:"dedupe"` // check | trust
	// Ack: hdd (mac dinh) tra loi client sau khi du lieu o blob HDD; ssd: sau khi commit WAL tren SSD (can muc wal).
	Ack string `yaml:"ack"`
	// MaxBlobMiB ghi de blob.max_blob cho bucket nay (0: dung gia tri chung, mac dinh 64 MiB).
	MaxBlobMiB int       `yaml:"max_blob_mib"`
	Cutover    time.Time `yaml:"cutover"`

	Pattern *keyparse.Pattern `yaml:"-"`
}

// Retention tra thoi gian luu N ngay.
func (b *Bucket) Retention() time.Duration { return time.Duration(b.RetentionDays) * 24 * time.Hour }

// BeforeCutover cho biet key co thoi diem truoc moc chuyen doi T (du lieu cu o RGW).
func (b *Bucket) BeforeCutover(t time.Time) bool { return !b.Cutover.IsZero() && t.Before(b.Cutover) }

// Load doc va kiem tra file cau hinh.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{
		Listen: ":8080", Backend: "rados", ClockSkew: 15 * time.Minute,
		Rados:  Rados{User: "packgw", IndexPool: "pack.index", MaxOps: 256, OpTimeout: 30 * time.Second, RWContexts: 16, InflightOpBytes: 1 << 30},
		Blob:   BlobParams{BatchWait: 2 * time.Millisecond, BatchBytes: 1 << 20, MaxBlob: 64 << 20, Lanes: 4, LanePolicy: "pack"},
		Expiry: Expiry{Enabled: true, LockTTL: 2 * time.Minute, DeleteConcurrency: 32},
		WAL: WAL{FlushBytes: 8 << 20, FlushMaxBytes: 32 << 20, FlushInterval: time.Second, MaxPendingBytes: 256 << 20, PendingWait: 5 * time.Second,
			LockTTL: 30 * time.Second, RecoverInterval: 30 * time.Second},
		RGW:    RGW{CacheTTL: 60 * time.Second, NegativeTTL: 10 * time.Second, Timeout: 5 * time.Second},
		Limits: Limits{MaxObjectSize: 4 << 20, MaxInflightPuts: 256},
	}
	dec := yaml.NewDecoder(bytesReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	c.RGW.adminSecretKey = os.Getenv("PACKGW_RGW_ADMIN_SECRET_KEY")
	if v := os.Getenv("PACKGW_RGW_ADMIN_ACCESS_KEY"); v != "" {
		c.RGW.AdminAccessKey = v
	}
	if c.InstanceID == "" {
		c.InstanceAuto = true
		h, _ := os.Hostname()
		// Moi lan chay mot ID moi: hai tien trinh (ke ca khoi dong lai ngay sau khi chet) khong
		// bao gio dung chung ten blob hay khoa manifest.
		c.InstanceID = fmt.Sprintf("%s-%x-%04x", h, time.Now().UnixNano(), rand.Uint32()&0xffff)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

func (c *Config) validate() error {
	if c.Backend != "rados" && c.Backend != "memory" {
		return fmt.Errorf("backend %q khong hop le", c.Backend)
	}
	if c.RGW.Endpoint == "" || c.RGW.AdminAccessKey == "" || c.RGW.adminSecretKey == "" {
		return errors.New("thieu rgw.endpoint, rgw.admin_access_key hoac bien PACKGW_RGW_ADMIN_SECRET_KEY")
	}
	if c.Limits.MaxObjectSize <= 0 || c.Limits.MaxInflightPuts <= 0 || c.Limits.MaxInflightBytes < 0 {
		return errors.New("limits phai duong")
	}
	if err := c.Blob.validate(); err != nil {
		return err
	}
	if err := c.WAL.validate(); err != nil {
		return err
	}
	return validateBuckets(c.Buckets, c.SSDPrereq())
}

func (w WAL) validate() error {
	if w.ReleaseSmooth < 0 {
		return errors.New("wal: release_smooth khong am")
	}
	if w.FlushMaxBytes < 0 || w.FlushParallel < 0 {
		return errors.New("wal: flush_max_bytes, flush_parallel khong am")
	}
	if w.FlushBytes <= 0 || w.FlushInterval <= 0 || w.MaxPendingBytes <= 0 || w.PendingWait <= 0 || w.LockTTL < time.Second || w.RecoverInterval <= 0 {
		return errors.New("wal: flush_bytes, flush_interval, max_pending_bytes, pending_wait, recover_interval phai duong; lock_ttl >= 1s")
	}
	return nil
}

// SSDPrereq tra loi neu cau hinh chung khong cho phep bucket ack: ssd (nil: cho phep).
func (c *Config) SSDPrereq() error {
	switch {
	case c.WAL.Pool == "":
		return errors.New("can wal.pool")
	case c.Blob.ReplicaAlign < 4096:
		return errors.New("can blob.replica_align >= 4096")
	}
	return nil
}

func (b BlobParams) validate() error {
	if b.LanePolicy != "pack" && b.LanePolicy != "spread" {
		return fmt.Errorf("blob.lane_policy %q khong hop le (pack hoac spread)", b.LanePolicy)
	}
	if b.PackSpillBytes < 0 {
		return errors.New("blob.pack_spill_bytes khong duoc am")
	}
	if a := b.ReplicaAlign; a != 0 && (a < 4096 || a > 1<<20 || a&(a-1) != 0) {
		return fmt.Errorf("blob.replica_align %d: phai la 0 hoac luy thua 2 trong [4096, 1 MiB]", a)
	}
	return nil
}

// validateBuckets kiem tra rule bucket; ssdErr khac nil nghia la ack: ssd khong duoc phep (xem Config.SSDPrereq).
// Khong the kiem "pool EC" o day (khong biet loai pool): Store.Put tu choi luc chay.
func validateBuckets(bs []Bucket, ssdErr error) error {
	seen := map[string]bool{}
	for i := range bs {
		b := &bs[i]
		switch {
		case b.Name == "":
			return fmt.Errorf("bucket #%d thieu ten", i)
		case seen[b.Name]:
			return fmt.Errorf("bucket %s khai bao hai lan", b.Name)
		case b.RetentionDays <= 0:
			return fmt.Errorf("bucket %s: retention_days phai > 0", b.Name)
		case b.Window != "hour" && b.Window != "day":
			return fmt.Errorf("bucket %s: window phai la hour hoac day", b.Name)
		case b.DataPool == "":
			return fmt.Errorf("bucket %s: thieu data_pool", b.Name)
		}
		if b.Dedupe == "" {
			b.Dedupe = "check"
		}
		if b.Dedupe != "check" && b.Dedupe != "trust" {
			return fmt.Errorf("bucket %s: dedupe phai la check hoac trust", b.Name)
		}
		if b.Ack == "" {
			b.Ack = "hdd"
		}
		if b.Ack != "hdd" && b.Ack != "ssd" {
			return fmt.Errorf("bucket %s: ack phai la hdd hoac ssd", b.Name)
		}
		if b.Ack == "ssd" && ssdErr != nil {
			return fmt.Errorf("bucket %s: ack: ssd %w", b.Name, ssdErr)
		}
		p, err := keyparse.Compile(b.KeyPattern)
		if err != nil {
			return fmt.Errorf("bucket %s: %w", b.Name, err)
		}
		b.Pattern = p
		seen[b.Name] = true
	}
	return nil
}

// Buckets la tap rule bucket hien hanh, thay the nguyen khoi khi nap lai.
type Buckets struct {
	cur    atomic.Pointer[map[string]*Bucket]
	ssdErr error // khac nil: ack: ssd bi source (dat qua SetSSDPrereq truoc Watch)
}

// SetSSDPrereq dat dieu kien kiem ack: ssd khi nap lai rule (Config.SSDPrereq). Goi truoc Watch.
func (b *Buckets) SetSSDPrereq(err error) { b.ssdErr = err }

func NewBuckets(bs []Bucket) *Buckets {
	b := &Buckets{}
	b.set(bs)
	return b
}

func (b *Buckets) set(bs []Bucket) {
	m := make(map[string]*Bucket, len(bs))
	for i := range bs {
		m[bs[i].Name] = &bs[i]
	}
	b.cur.Store(&m)
}

// Get tra rule cua bucket, nil neu bucket khong do gateway phuc vu.
func (b *Buckets) Get(name string) *Bucket { return (*b.cur.Load())[name] }

// All tra danh sach rule hien hanh.
func (b *Buckets) All() []*Bucket {
	m := *b.cur.Load()
	out := make([]*Bucket, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// Watch kiem file moi chu ky; khi file doi va hop le thi thay rule bucket. File loi thi giu rule cu.
func (b *Buckets) Watch(path string, every time.Duration, log *slog.Logger, stop <-chan struct{}) {
	var last time.Time
	if st, err := os.Stat(path); err == nil {
		last = st.ModTime()
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		st, err := os.Stat(path)
		if err != nil || !st.ModTime().After(last) {
			continue
		}
		last = st.ModTime()
		raw, err := os.ReadFile(path)
		if err != nil {
			log.Error("doc lai cau hinh that bai", "err", err)
			continue
		}
		var c struct {
			Buckets []Bucket `yaml:"buckets"`
		}
		if err := yaml.Unmarshal(raw, &c); err == nil {
			err = validateBuckets(c.Buckets, b.ssdErr)
		}
		if err != nil {
			log.Error("cau hinh bucket moi khong hop le, giu rule cu", "err", err)
			continue
		}
		b.set(c.Buckets)
		log.Info("da nap lai rule bucket", "so_bucket", len(c.Buckets))
	}
}
