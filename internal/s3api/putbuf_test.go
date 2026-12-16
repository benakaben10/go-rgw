package s3api

import "testing"

func TestPutBuffersClasses(t *testing.T) {
	var b putBuffers
	b.init(8<<20, 1<<20)
	if b.budget != 8<<20 {
		t.Fatalf("budget phai nang len MaxObjectSize, got %d", b.budget)
	}
	b = putBuffers{}
	b.init(8<<20, 16<<20)
	for _, c := range []struct{ size, want int64 }{
		{0, 64 << 10}, {200 << 10, 256 << 10}, {256 << 10, 256 << 10}, {600 << 10, 1 << 20}, {3 << 20, 4 << 20}, {8 << 20, 8 << 20},
	} {
		buf, class, ok := b.get(c.size)
		if !ok || int64(cap(*buf)) != c.want {
			t.Fatalf("size %d: ok=%v cap=%d want %d", c.size, ok, cap(*buf), c.want)
		}
		b.put(buf, class)
	}
	if b.used.Load() != 0 {
		t.Fatalf("used phai ve 0, got %d", b.used.Load())
	}
	// 16 MiB: hai object 8 MiB vua du, cai thu ba bi tu choi; clip nho cung bi tu choi khi het ngan sach.
	x, cx, _ := b.get(8 << 20)
	y, cy, _ := b.get(8 << 20)
	if _, _, ok := b.get(100 << 10); ok {
		t.Fatal("phai tu choi khi het ngan sach")
	}
	b.put(x, cx)
	n := 0
	for {
		if _, _, ok := b.get(200 << 10); !ok {
			break
		}
		n++
	}
	if n != 32 { // 8 MiB / 256 KiB
		t.Fatalf("muon 32 clip 256 KiB trong 8 MiB, got %d", n)
	}
	b.put(y, cy)
}

func TestPutBuffersOddMax(t *testing.T) {
	var b putBuffers
	b.init(5<<20, 0)
	if last := b.sizes[len(b.sizes)-1]; last != 5<<20 {
		t.Fatalf("lop cuoi phai la MaxObjectSize, got %d", last)
	}
	buf, c, ok := b.get(5 << 20)
	if !ok || cap(*buf) != 5<<20 {
		t.Fatal("khong cap duoc object lon nhat")
	}
	b.put(buf, c)
}
