// Package blob dinh nghia dinh dang blob tren RADOS va duong ghi theo lo.
//
// Moi blob la mot object RADOS chi append, do dung mot instance ghi, chua cac ban ghi noi
// tiep cua cung mot bucket va cung mot cua so (gio hoac ngay). Ban ghi gom header 40 byte,
// roi key, roi du lieu. So nguyen viet little-endian.
//
//	magic(4)="BLB1" flags(2) key_len(2) data_len(4) mtime_ms(8) md5(16) crc32c(4) key data
//
// Moi lo bat dau o bien can le cua pool (16 KiB voi EC 4+2); phan dem la byte 0.
package blob

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"strings"
	"time"
)

const (
	HeaderSize = 40
	Magic      = "BLB1"
	// MaxBlobSize: blob duoc dong khi dat 64 MiB.
	MaxBlobSize = 64 << 20
)

// CRCTable la bang Castagnoli dung cho crc32c.
var CRCTable = crc32.MakeTable(crc32.Castagnoli)

// Record la mot ban ghi trong blob.
type Record struct {
	Flags  uint16
	Key    string
	Data   []byte
	MTime  time.Time
	MD5    [16]byte
	CRC32C uint32
}

// EncodedLen tra so byte cua ban ghi khi ghi xuong blob.
func (r *Record) EncodedLen() int { return HeaderSize + len(r.Key) + len(r.Data) }

// Encode noi ban ghi vao dst va tra offset cua phan data tinh tu dau dst.
func Encode(dst []byte, r *Record) ([]byte, int) {
	var h [HeaderSize]byte
	copy(h[0:4], Magic)
	binary.LittleEndian.PutUint16(h[4:6], r.Flags)
	binary.LittleEndian.PutUint16(h[6:8], uint16(len(r.Key)))
	binary.LittleEndian.PutUint32(h[8:12], uint32(len(r.Data)))
	binary.LittleEndian.PutUint64(h[12:20], uint64(r.MTime.UnixMilli()))
	copy(h[20:36], r.MD5[:])
	binary.LittleEndian.PutUint32(h[36:40], r.CRC32C)
	dst = append(dst, h[:]...)
	dst = append(dst, r.Key...)
	dataOff := len(dst)
	return append(dst, r.Data...), dataOff
}

// Header la phan dau co dinh cua mot ban ghi.
type Header struct {
	Flags   uint16
	KeyLen  int
	DataLen int
	MTime   time.Time
	MD5     [16]byte
	CRC32C  uint32
}

var (
	ErrBadMagic = errors.New("blob: sai magic")
	ErrShort    = errors.New("blob: thieu byte")
)

// ParseHeader doc header 40 byte.
func ParseHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize {
		return Header{}, ErrShort
	}
	if string(b[0:4]) != Magic {
		return Header{}, ErrBadMagic
	}
	h := Header{
		Flags:   binary.LittleEndian.Uint16(b[4:6]),
		KeyLen:  int(binary.LittleEndian.Uint16(b[6:8])),
		DataLen: int(binary.LittleEndian.Uint32(b[8:12])),
		MTime:   time.UnixMilli(int64(binary.LittleEndian.Uint64(b[12:20]))).UTC(),
		CRC32C:  binary.LittleEndian.Uint32(b[36:40]),
	}
	copy(h.MD5[:], b[20:36])
	return h, nil
}

// Window tra ten cua so nhom blob cua thoi diem t: yyyymmdd (ngay) hoac yyyymmddhh (gio), UTC.
func Window(t time.Time, hourly bool) string {
	if hourly {
		return t.UTC().Format("2006010215")
	}
	return t.UTC().Format("20060102")
}

// WindowRange tra [dau, cuoi) cua mot cua so.
func WindowRange(w string) (time.Time, time.Time, error) {
	switch len(w) {
	case 8:
		t, err := time.ParseInLocation("20060102", w, time.UTC)
		return t, t.Add(24 * time.Hour), err
	case 10:
		t, err := time.ParseInLocation("2006010215", w, time.UTC)
		return t, t.Add(time.Hour), err
	}
	return time.Time{}, time.Time{}, fmt.Errorf("blob: cua so khong hop le %q", w)
}

// Name tra ten object blob: blob.<bucket_id>.<cua so>.<instance_id>.<seq>.
func Name(bucket, window, instance string, seq uint32) string {
	return fmt.Sprintf("blob.%s.%s.%s.%d", bucket, window, instance, seq)
}

// SanitizeInstance bo dau "." khoi ID instance de ten blob tach duoc theo ".".
func SanitizeInstance(id string) string { return strings.ReplaceAll(id, ".", "-") }

// PaddedLen lam tron n len boi so cua align (align=0: khong can le).
func PaddedLen(n, align uint64) uint64 {
	if align == 0 || n%align == 0 {
		return n
	}
	return n + align - n%align
}

func crcChecksum(b []byte) uint32 { return crc32.Checksum(b, CRCTable) }
