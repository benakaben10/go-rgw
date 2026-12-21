package blob

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Cac yeu cau cho duoc cap dung thu tu den (FIFO), ke ca khi yeu cau sau nho hon va vua cho trong.
func TestGateFIFO(t *testing.T) {
	g := newGate(100)
	if _, err := g.acquire(context.Background(), 90, time.Second); err != nil {
		t.Fatal(err)
	}
	got := make(chan int, 4)
	sizes := []int64{60, 5, 60, 60}
	for i, n := range sizes {
		go func() {
			if _, err := g.acquire(context.Background(), n, 5*time.Second); err != nil {
				t.Error(err)
			}
			got <- i
		}()
		time.Sleep(20 * time.Millisecond) // xep hang theo thu tu i
	}
	// Con 10 byte: yeu cau 5 byte (i=1) vua nhung khong duoc vuot yeu cau 60 byte dang dung dau hang.
	select {
	case i := <-got:
		t.Fatalf("yeu cau %d vuot hang", i)
	case <-time.After(50 * time.Millisecond):
	}
	g.release(90)        // 60 + 5 vua (65), 60 tiep theo khong
	a, b := <-got, <-got // hai yeu cau duoc cap cung luc: thu tu goroutine tuy y
	if a+b != 1 {
		t.Fatalf("cap yeu cau %d va %d, muon 0 va 1", a, b)
	}
	g.release(60)
	if v := <-got; v != 2 {
		t.Fatalf("cap yeu cau %d, muon 2", v)
	}
	g.release(5)
	g.release(60)
	if v := <-got; v != 3 {
		t.Fatalf("cap yeu cau %d, muon 3", v)
	}
}

// Gate rong: yeu cau lon hon tran van qua; yeu cau tiep theo phai cho.
func TestGateOversize(t *testing.T) {
	g := newGate(10)
	if _, err := g.acquire(context.Background(), 50, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := g.acquire(context.Background(), 1, 30*time.Millisecond); !errors.Is(err, ErrBackpressure) {
		t.Fatalf("muon ErrBackpressure, duoc %v", err)
	}
	if g.inUse() != 50 {
		t.Fatalf("inUse = %d", g.inUse())
	}
}

// Yeu cau o dau hang het han / bi huy thi roi hang doi va mo duong cho yeu cau sau.
func TestGateHeadLeavesUnblocksNext(t *testing.T) {
	g := newGate(100)
	if _, err := g.acquire(context.Background(), 80, time.Second); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	headErr := make(chan error, 1)
	go func() { _, err := g.acquire(ctx, 60, 5*time.Second); headErr <- err }()
	time.Sleep(20 * time.Millisecond)
	nextErr := make(chan error, 1)
	go func() { _, err := g.acquire(context.Background(), 10, 5*time.Second); nextErr <- err }()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-nextErr:
		t.Fatal("yeu cau sau khong duoc qua truoc dau hang")
	default:
	}
	cancel()
	if err := <-headErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("dau hang: %v", err)
	}
	select {
	case err := <-nextErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("yeu cau sau khong duoc mo duong")
	}
	if g.inUse() != 90 {
		t.Fatalf("inUse = %d, muon 90", g.inUse())
	}
}

// Dua tranh het han / duoc cap / huy: ngan sach luon can bang.
func TestGateRaceBalance(t *testing.T) {
	g := newGate(1000)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(j%5)*time.Millisecond)
				_, err := g.acquire(ctx, int64(100+j%7*50), time.Duration(1+j%3)*time.Millisecond)
				cancel()
				if err == nil {
					time.Sleep(time.Duration(j%3) * 100 * time.Microsecond)
					g.release(int64(100 + j%7*50))
				}
			}
		}()
	}
	wg.Wait()
	if g.inUse() != 0 || len(g.queue) != 0 {
		t.Fatalf("inUse=%d queue=%d", g.inUse(), len(g.queue))
	}
}

// Loc nha ngan sach: khong co ai cho thi nha ngay; co nguoi cho thi danh thuc dan, het cung tra du.
func TestGateSmoothImmediateWithoutWaiters(t *testing.T) {
	g := newSmoothGate(100, 200*time.Millisecond)
	if _, err := g.acquire(context.Background(), 60, time.Second); err != nil {
		t.Fatal(err)
	}
	g.release(60)
	if g.inUse() != 0 {
		t.Fatalf("khong co ai cho ma van giu %d", g.inUse())
	}
}

func TestGateSmoothSpreadsWakeups(t *testing.T) {
	g := newSmoothGate(100<<20, 100*time.Millisecond)
	if _, err := g.acquire(context.Background(), 100<<20, time.Second); err != nil {
		t.Fatal(err)
	}
	const waiters = 10
	var mu sync.Mutex
	var at []time.Duration
	t0 := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.acquire(context.Background(), 10<<20, 5*time.Second); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			at = append(at, time.Since(t0))
			mu.Unlock()
		}()
		time.Sleep(2 * time.Millisecond) // giu thu tu vao hang
	}
	time.Sleep(20 * time.Millisecond)
	g.release(100 << 20) // mot lan nha lon: khong loc thi ca 10 qua ngay
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(at) != waiters {
		t.Fatalf("%d/%d duoc cap", len(at), waiters)
	}
	first, last := at[0], at[0]
	for _, d := range at {
		first, last = min(first, d), max(last, d)
	}
	if last-first < 30*time.Millisecond {
		t.Fatalf("danh thuc don cuc: khoang %v", last-first)
	}
	// tra het: moi PUT nha ngan sach cua minh, gate ve 0
	for i := 0; i < waiters; i++ {
		g.release(10 << 20)
	}
	time.Sleep(50 * time.Millisecond)
	if g.inUse() != 0 {
		t.Fatalf("con giu %d", g.inUse())
	}
}

// Nguoi cho het han khi dang loc: ngan sach khong bi ke ho (khong am, ve 0 khi tra het).
func TestGateSmoothTimeoutKeepsBalance(t *testing.T) {
	g := newSmoothGate(100, 50*time.Millisecond)
	g.acquire(context.Background(), 100, time.Second)
	done := make(chan error, 1)
	go func() { _, err := g.acquire(context.Background(), 50, 30*time.Millisecond); done <- err }()
	if err := <-done; err != ErrBackpressure {
		t.Fatalf("err=%v", err)
	}
	g.release(100)
	time.Sleep(50 * time.Millisecond)
	if g.inUse() != 0 {
		t.Fatalf("con giu %d", g.inUse())
	}
}
