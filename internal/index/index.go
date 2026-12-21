// Package index dinh nghia ten va gia tri cua cac object omap trong pool index:
// object index theo (source, ngay), manifest theo bucket va danh sach source theo ngay.
package index

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ObjectName: idx.<bucket_id>.<yyyymmdd>.<source_id>, mot object cho moi source moi ngay.
func ObjectName(bucket, day, source string) string {
	return fmt.Sprintf("idx.%s.%s.%s", bucket, day, source)
}

// SourcesName: sources.<bucket_id>.<yyyymmdd>, khoa omap la ID source co du lieu trong ngay.
func SourcesName(bucket, day string) string { return fmt.Sprintf("sources.%s.%s", bucket, day) }

// ManifestName: manifest.<bucket_id>.
func ManifestName(bucket string) string { return "manifest." + bucket }

// Khoa trong manifest. Thiet ke goc dung "<cua so>/<instance_id>"; PoC them tien to "w/" va
// them khoa "d/<yyyymmdd>" cho moi ngay co object index, de job het han biet ngay nao can xoa
// ma khong phai liet ke ca pool.
const (
	WindowPrefix = "w/"
	DayPrefix    = "d/"
)

func WindowKey(window, instance string) string { return WindowPrefix + window + "/" + instance }
func DayKey(day string) string                 { return DayPrefix + day }

// ParseWindowKey tach "w/<cua so>/<instance>".
func ParseWindowKey(k string) (window, instance string, ok bool) {
	rest, found := strings.CutPrefix(k, WindowPrefix)
	if !found {
		return "", "", false
	}
	return strings.Cut(rest, "/")
}

// SeqValue la gia tri cua khoa cua so trong manifest: seq blob cuoi va so byte data da ghi.
type SeqValue struct {
	Seq   uint32
	Bytes uint64
}

func (v SeqValue) Marshal() []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint32(b[0:4], v.Seq)
	binary.LittleEndian.PutUint64(b[4:12], v.Bytes)
	return b
}

func UnmarshalSeq(b []byte) (SeqValue, error) {
	if len(b) != 12 {
		return SeqValue{}, fmt.Errorf("index: gia tri manifest dai %d", len(b))
	}
	return SeqValue{Seq: binary.LittleEndian.Uint32(b[0:4]), Bytes: binary.LittleEndian.Uint64(b[4:12])}, nil
}

// Entry la gia tri cua mot khoa trong object index.
type Entry struct {
	Window   string
	Instance string
	Seq      uint32
	Offset   uint64 // offset phan data trong blob
	Length   uint32
	CRC32C   uint32
	MD5      [16]byte
	MTime    time.Time // thoi diem ghi, mili giay
}

const entryVersion = 1

// Marshal: ver(1) mtime_ms(8) md5(16) crc32c(4) seq(4) offset(8) length(4) wlen(1) window ilen(1) instance.
func (e *Entry) Marshal() []byte {
	b := make([]byte, 0, 47+len(e.Window)+len(e.Instance))
	b = append(b, entryVersion)
	b = binary.LittleEndian.AppendUint64(b, uint64(e.MTime.UnixMilli()))
	b = append(b, e.MD5[:]...)
	b = binary.LittleEndian.AppendUint32(b, e.CRC32C)
	b = binary.LittleEndian.AppendUint32(b, e.Seq)
	b = binary.LittleEndian.AppendUint64(b, e.Offset)
	b = binary.LittleEndian.AppendUint32(b, e.Length)
	b = append(b, byte(len(e.Window)))
	b = append(b, e.Window...)
	b = append(b, byte(len(e.Instance)))
	return append(b, e.Instance...)
}

var errEntry = errors.New("index: entry hong")

func Unmarshal(b []byte) (Entry, error) {
	if len(b) < 47 || b[0] != entryVersion {
		return Entry{}, errEntry
	}
	var e Entry
	e.MTime = time.UnixMilli(int64(binary.LittleEndian.Uint64(b[1:9]))).UTC()
	copy(e.MD5[:], b[9:25])
	e.CRC32C = binary.LittleEndian.Uint32(b[25:29])
	e.Seq = binary.LittleEndian.Uint32(b[29:33])
	e.Offset = binary.LittleEndian.Uint64(b[33:41])
	e.Length = binary.LittleEndian.Uint32(b[41:45])
	p := 45
	wl := int(b[p])
	p++
	if len(b) < p+wl+1 {
		return Entry{}, errEntry
	}
	e.Window = string(b[p : p+wl])
	p += wl
	il := int(b[p])
	p++
	if len(b) != p+il {
		return Entry{}, errEntry
	}
	e.Instance = string(b[p:])
	return e, nil
}
