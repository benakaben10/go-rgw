package s3api

import (
	"sync"
	"sync/atomic"
)

// putBuffers cap bo dem body PUT theo lop kich thuoc (luy thua 2 tu 64 KiB toi MaxObjectSize)
// va gioi han tong so byte dang giu. Clip 200 KB chi chiem 256 KiB thay vi MaxObjectSize.
type putBuffers struct {
	sizes  []int64
	pools  []sync.Pool
	budget int64
	used   atomic.Int64
}

const minPutClass = 64 << 10

func (b *putBuffers) init(maxObject, budget int64) {
	for c := int64(minPutClass); ; c *= 2 {
		if c >= maxObject {
			c = maxObject
		}
		b.sizes = append(b.sizes, c)
		if c == maxObject {
			break
		}
	}
	b.pools = make([]sync.Pool, len(b.sizes))
	for i := range b.pools {
		n := b.sizes[i]
		b.pools[i].New = func() any { x := make([]byte, 0, n); return &x }
	}
	if budget < maxObject {
		budget = maxObject // luon nhan duoc it nhat mot object lon nhat
	}
	b.budget = budget
}

// get tra bo dem du chua size byte; ok=false khi vuot ngan sach bo nho.
func (b *putBuffers) get(size int64) (buf *[]byte, class int, ok bool) {
	for class < len(b.sizes)-1 && b.sizes[class] < size {
		class++
	}
	n := b.sizes[class]
	if b.used.Add(n) > b.budget {
		b.used.Add(-n)
		return nil, 0, false
	}
	return b.pools[class].Get().(*[]byte), class, true
}

func (b *putBuffers) put(buf *[]byte, class int) {
	b.pools[class].Put(buf)
	b.used.Add(-b.sizes[class])
}
