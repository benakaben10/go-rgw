package blob

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Cac nguong cua histogram so object moi lo (khong cong don): <=1, <=2, <=4, ... <=64, >64.
var batchBins = [...]int{1, 2, 4, 8, 16, 32, 64}

// Stats la cac bo dem cong don cua duong ghi; chi dung atomic, khong khoa tren duong nong.
type Stats struct {
	Appends   atomic.Uint64 // so lan append thanh cong
	Objects   atomic.Uint64 // so object trong cac lo da append
	DataBytes atomic.Uint64 // tong byte data cua object
	PadBytes  atomic.Uint64 // tong byte dem can le
	Batch     [len(batchBins) + 1]atomic.Uint64

	QueueNanos, QueueCount   atomic.Uint64 // cho trong hang lan: tinh cho tung object
	AppendNanos, AppendCount atomic.Uint64 // thoi gian Append: tinh cho tung lan append (ca lan loi)
	IndexNanos, IndexCount   atomic.Uint64 // thoi gian ghi index cua PUT (do packstore bao)

	IndexGetNanos, IndexGetCount atomic.Uint64 // OmapGet cua dedupe (song song hoac doc lai)
	IndexSetNanos, IndexSetCount atomic.Uint64 // OmapSet / OmapSetIf cua PUT
	IndexConflicts               atomic.Uint64 // so lan OmapSetIf xung dot phai thu lai
	RegisterNanos, RegisterCount atomic.Uint64 // register (camera/ngay) cua PUT

	// Che do ack: ssd.
	WALNanos, WALCount  atomic.Uint64 // thoi gian / so lan ghi WAL
	FlushBytes, Flushes atomic.Uint64 // byte / so lan flush xuong blob HDD thanh cong
	FlushNanos          atomic.Uint64
	FlushErrors         atomic.Uint64 // lan ghi HDD loi (se thu lai)
	WALPending          atomic.Int64  // byte da ack chua flush
	Recovered           atomic.Uint64 // so WAL da khoi phuc
	RecoveredBytes      atomic.Uint64
	WALReads            atomic.Uint64 // GET phai doc tu WAL
	Backpressure        atomic.Uint64 // PUT bi chan vi ap luc nguoc

	oldest func() time.Duration // tuoi du lieu cho flush lau nhat (Manager.Stats dat)

	ActiveLanes atomic.Int64  // so lan dang co lo trong Append
	Spills      atomic.Uint64 // so object phai sang lan khac vi lan 0.. da day (lane_policy=pack)
}

// ObserveIndex ghi nhan mot lan ghi index cua PUT.
func (s *Stats) ObserveIndex(d time.Duration) {
	s.IndexNanos.Add(uint64(d))
	s.IndexCount.Add(1)
}

// ObserveIndexGet ghi nhan mot lan doc index (dedupe).
func (s *Stats) ObserveIndexGet(d time.Duration) {
	s.IndexGetNanos.Add(uint64(d))
	s.IndexGetCount.Add(1)
}

// ObserveIndexSet ghi nhan mot lan ghi index (OmapSet/OmapSetIf).
func (s *Stats) ObserveIndexSet(d time.Duration) {
	s.IndexSetNanos.Add(uint64(d))
	s.IndexSetCount.Add(1)
}

// ObserveRegister ghi nhan mot lan register cua PUT.
func (s *Stats) ObserveRegister(d time.Duration) {
	s.RegisterNanos.Add(uint64(d))
	s.RegisterCount.Add(1)
}

func (s *Stats) observeBatch(objects int) {
	i := 0
	for i < len(batchBins) && objects > batchBins[i] {
		i++
	}
	s.Batch[i].Add(1)
}

func secs(a *atomic.Uint64) func() float64 {
	return func() float64 { return float64(a.Load()) / 1e9 }
}

func count(a *atomic.Uint64) func() float64 { return func() float64 { return float64(a.Load()) } }

// Register dang ky cac bo dem len reg (ten packgw_blob_*). Goi toi da mot lan cho moi reg.
func (s *Stats) Register(reg prometheus.Registerer) {
	cf := func(name, help string, f func() float64, lbl prometheus.Labels) {
		reg.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{Name: name, Help: help, ConstLabels: lbl}, f))
	}
	cf("packgw_blob_appends_total", "So lan append lo vao blob.", count(&s.Appends), nil)
	cf("packgw_blob_objects_total", "So object da append.", count(&s.Objects), nil)
	cf("packgw_blob_data_bytes_total", "Tong byte data object da append.", count(&s.DataBytes), nil)
	cf("packgw_blob_pad_bytes_total", "Tong byte dem can le.", count(&s.PadBytes), nil)
	cf("packgw_blob_lane_spills_total", "So object tran sang lan sau (lane_policy=pack).", count(&s.Spills), nil)
	for i := range s.Batch {
		le := "+Inf"
		if i < len(batchBins) {
			le = itoa(batchBins[i])
		}
		a := &s.Batch[i]
		cf("packgw_blob_batch_objects_total", "So lan append theo so object moi lo (khong cong don; upto = can tren cua khoang).", count(a), prometheus.Labels{"upto": le})
	}
	cf("packgw_blob_queue_wait_seconds_total", "Tong thoi gian object cho trong hang lan (tu Write toi luc lo bat dau append).", secs(&s.QueueNanos), nil)
	cf("packgw_blob_queue_wait_count_total", "So object da do thoi gian cho trong hang lan.", count(&s.QueueCount), nil)
	cf("packgw_blob_append_seconds_total", "Tong thoi gian Append.", secs(&s.AppendNanos), nil)
	cf("packgw_blob_append_count_total", "So lan Append da do (ca loi).", count(&s.AppendCount), nil)
	cf("packgw_blob_index_seconds_total", "Tong thoi gian ghi index cua PUT.", secs(&s.IndexNanos), nil)
	cf("packgw_blob_index_count_total", "So lan ghi index da do.", count(&s.IndexCount), nil)
	cf("packgw_blob_index_get_seconds_total", "Tong thoi gian doc index (dedupe) cua PUT.", secs(&s.IndexGetNanos), nil)
	cf("packgw_blob_index_get_count_total", "So lan doc index da do.", count(&s.IndexGetCount), nil)
	cf("packgw_blob_index_set_seconds_total", "Tong thoi gian ghi index (OmapSet/OmapSetIf) cua PUT.", secs(&s.IndexSetNanos), nil)
	cf("packgw_blob_index_set_count_total", "So lan ghi index da do.", count(&s.IndexSetCount), nil)
	cf("packgw_blob_index_conflicts_total", "So lan OmapSetIf xung dot phien ban phai thu lai.", count(&s.IndexConflicts), nil)
	cf("packgw_put_register_seconds_total", "Tong thoi gian register camera/ngay cua PUT.", secs(&s.RegisterNanos), nil)
	cf("packgw_put_register_count_total", "So lan register da do.", count(&s.RegisterCount), nil)
	cf("packgw_wal_write_seconds_total", "Tong thoi gian ghi WAL (ack: ssd), gom ca lay khoa lan dau.", secs(&s.WALNanos), nil)
	cf("packgw_wal_write_count_total", "So lan ghi WAL.", count(&s.WALCount), nil)
	cf("packgw_wal_flush_bytes_total", "Byte da flush tu WAL xuong blob HDD.", count(&s.FlushBytes), nil)
	cf("packgw_wal_flush_count_total", "So lan flush xuong blob HDD.", count(&s.Flushes), nil)
	cf("packgw_wal_flush_seconds_total", "Tong thoi gian ghi HDD cua flush.", secs(&s.FlushNanos), nil)
	cf("packgw_wal_flush_errors_total", "So lan ghi HDD cua flush bi loi (thu lai).", count(&s.FlushErrors), nil)
	cf("packgw_wal_recovered_total", "So WAL da khoi phuc.", count(&s.Recovered), nil)
	cf("packgw_wal_recovered_bytes_total", "Byte da khoi phuc tu WAL.", count(&s.RecoveredBytes), nil)
	cf("packgw_wal_reads_total", "So GET phai doc tu WAL.", count(&s.WALReads), nil)
	cf("packgw_wal_backpressure_total", "So PUT bi chan vi ap luc nguoc (qua max_pending_bytes).", count(&s.Backpressure), nil)
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "packgw_wal_pending_bytes", Help: "Byte da ack chua flush xuong HDD."},
		func() float64 { return float64(s.WALPending.Load()) }))
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "packgw_wal_oldest_pending_seconds", Help: "Tuoi cua du lieu da ack chua flush lau nhat."},
		func() float64 {
			if s.oldest == nil {
				return 0
			}
			return s.oldest().Seconds()
		}))
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "packgw_blob_lanes_active", Help: "So lan dang co lo trong Append."},
		func() float64 { return float64(s.ActiveLanes.Load()) }))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}

// Bo dem lo: cap theo lop kich thuoc (luy thua 2 tu 64 KiB toi 64 MiB); lon hon thi cap rieng.
const (
	minBufClass = 16 // 1<<16
	maxBufClass = 26 // 1<<26
)

var bufPools [maxBufClass - minBufClass + 1]sync.Pool

// getBuf tra bo dem rong (len 0) co cap >= n va lop cua no (-1: ngoai pool).
func getBuf(n uint64) ([]byte, int) {
	c := minBufClass
	for c <= maxBufClass && uint64(1)<<c < n {
		c++
	}
	if c > maxBufClass {
		return make([]byte, 0, n), -1
	}
	if p, ok := bufPools[c-minBufClass].Get().(*[]byte); ok {
		return (*p)[:0], c
	}
	return make([]byte, 0, 1<<c), c
}

// putBuf tra bo dem ve pool; chi goi khi khong con ai giu tham chieu (sau khi Append tra ve).
func putBuf(b []byte, class int) {
	if class < 0 {
		return
	}
	b = b[:0]
	bufPools[class-minBufClass].Put(&b)
}
