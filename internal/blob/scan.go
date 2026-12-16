package blob

import (
	"errors"
	"fmt"
)

// ScannedRecord la mot ban ghi tim thay khi quet blob.
type ScannedRecord struct {
	Header
	Key        string
	DataOffset uint64
	DataOK     bool // crc32c cua data khop header
}

// ReaderAt doc blob theo khoang.
type ReaderAt func(off uint64, buf []byte) (int, error)

// Scan quet tuan tu mot blob kich thuoc size. Gap vung byte 0 (phan dem) hoac rac thi nhay
// toi bien align ke tiep de tim magic. verify=true thi doc ca data de kiem crc32c.
func Scan(read ReaderAt, size, align uint64, verify bool, fn func(ScannedRecord) error) (skipped int, err error) {
	const chunk = 4 << 20
	buf := make([]byte, 0, chunk)
	var base uint64 // offset blob cua buf[0]
	fill := func(off uint64, need int) ([]byte, error) {
		if off >= base && off+uint64(need) <= base+uint64(len(buf)) {
			return buf[off-base : off-base+uint64(need)], nil
		}
		n := chunk
		if need > n {
			n = need
		}
		if rem := size - off; uint64(n) > rem {
			n = int(rem)
		}
		if n < need {
			return nil, ErrShort
		}
		buf = buf[:cap(buf)]
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		got := 0
		for got < n {
			m, e := read(off+uint64(got), buf[got:])
			if e != nil {
				return nil, e
			}
			if m == 0 {
				return nil, ErrShort
			}
			got += m
		}
		base = off
		return buf[:need], nil
	}
	next := func(off uint64) uint64 {
		g := align
		if g == 0 {
			// Pool replica khong bat can le, nhung blob co the co vung dem 0 (blob.replica_align,
			// luy thua 2 >= 4096) giua cac lo: do tim magic theo luoi 4096 la du.
			g = 4096
		}
		return (off/g + 1) * g
	}
	off := uint64(0)
	for off+HeaderSize <= size {
		hb, e := fill(off, HeaderSize)
		if e != nil {
			return skipped, e
		}
		h, e := ParseHeader(hb)
		if e != nil {
			nb := next(off)
			// Phan dem ngan hon 40 byte: header doc lan sang dau lo ke tiep, khong phai rac.
			if !allZero(hb[:min(uint64(HeaderSize), nb-off)]) {
				skipped++
			}
			off = nb
			continue
		}
		total := uint64(HeaderSize + h.KeyLen + h.DataLen)
		if off+total > size {
			skipped++
			off = next(off)
			continue
		}
		kb, e := fill(off+HeaderSize, h.KeyLen)
		if e != nil {
			return skipped, e
		}
		rec := ScannedRecord{Header: h, Key: string(kb), DataOffset: off + HeaderSize + uint64(h.KeyLen)}
		if verify {
			db, e := fill(rec.DataOffset, h.DataLen)
			if e != nil {
				return skipped, e
			}
			rec.DataOK = crc32cOf(db) == h.CRC32C
		}
		if e := fn(rec); e != nil {
			return skipped, e
		}
		off += total
		if align > 0 && off < size && off%align != 0 {
			// Ban ghi tiep theo trong cung lo nam ngay sau; neu sau do la phan dem thi vong
			// lap se gap byte 0 va nhay toi bien can le.
		}
	}
	return skipped, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

func crc32cOf(b []byte) uint32 { return crcChecksum(b) }

// ErrCorrupt dung khi rebuild gap ban ghi hong.
var ErrCorrupt = errors.New("blob: ban ghi hong")

func (r ScannedRecord) String() string {
	return fmt.Sprintf("%s@%d+%d", r.Key, r.DataOffset, r.DataLen)
}
