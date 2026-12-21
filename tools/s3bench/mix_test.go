package main

import (
	"math/rand/v2"
	"testing"
	"time"
)

func TestParseGetKeys(t *testing.T) {
	ks := parseGetKeys([]string{"obj-1/a.bin", "", " b1\tobj-2/b.bin ", "obj-3/c.bin"}, "def")
	want := []getKey{{"def", "obj-1/a.bin"}, {"b1", "obj-2/b.bin"}, {"def", "obj-3/c.bin"}}
	if len(ks) != len(want) {
		t.Fatalf("so key %d, muon %d", len(ks), len(want))
	}
	for i := range want {
		if ks[i] != want[i] {
			t.Errorf("key %d: %v, muon %v", i, ks[i], want[i])
		}
	}
}

func TestIsGetRatio(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, frac := range []float64{0, 0.1, 0.5, 1} {
		n, g := 200000, 0
		for i := 0; i < n; i++ {
			if isGet(r, frac) {
				g++
			}
		}
		got := float64(g) / float64(n)
		if d := got - frac; d > 0.005 || d < -0.005 {
			t.Errorf("frac %v: ti le thuc %v", frac, got)
		}
	}
}

func TestPickGetKeyUniform(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	ks := []getKey{{"b", "0"}, {"b", "1"}, {"b", "2"}, {"b", "3"}}
	cnt := map[string]int{}
	for i := 0; i < 40000; i++ {
		cnt[pickGetKey(r, ks).key]++
	}
	for _, k := range ks {
		if c := cnt[k.key]; c < 9000 || c > 11000 {
			t.Errorf("key %s chon %d lan, muon ~10000", k.key, c)
		}
	}
}

// Nhieu endpoint (RGW) va nhieu lop (WMIX): GET khong duoc lam summarize bi tran chi so ep/cls.
func TestSummarizeWithGetsMultiEndpoint(t *testing.T) {
	cls := []class{{"a", 1, 2, 15}, {"b", 3, 4, 6}, {"c", 5, 6, 1}}
	rs := []rec{
		{d: 10_000_000, cls: 2, ep: 2, bytes: 5},
		{d: 20_000_000, cls: 1, ep: 1, bytes: 3, get: true},
		{d: 30_000_000, cls: 2, ep: 2, bytes: 6, get: true},
	}
	res := summarize(rs, 1, cls, 3)
	if res.OK != 1 || res.Get == nil || res.Get.OK != 2 {
		t.Fatalf("put ok=%d get=%+v", res.OK, res.Get)
	}
	if len(res.EndpointOps) != 3 || res.EndpointOps[2] != 1 {
		t.Fatalf("endpoint_ops=%v", res.EndpointOps)
	}
}

func TestAfterWarmup(t *testing.T) {
	ms := time.Millisecond
	rs := []rec{
		{off: 0, d: 100 * ms},                // xong luc 0,1 s: bo
		{off: 900 * ms, d: 200 * ms},         // xong luc 1,1 s: giu
		{off: 500 * ms, d: 500 * ms},         // xong dung 1 s: giu
		{off: 2 * time.Second, d: 10 * ms},   // giu
		{off: 100 * ms, d: 300 * ms, err: 1}, // bo (ca loi)
	}
	if got := afterWarmup(rs, time.Second); len(got) != 3 {
		t.Fatalf("warmup 1s: giu %d, muon 3", len(got))
	}
	if got := afterWarmup(rs, 0); len(got) != len(rs) {
		t.Fatalf("warmup 0 phai giu het, duoc %d", len(got))
	}
	s := summarizeOps(afterWarmup(rs, time.Second), 1, []class{{"b", 1, 1, 1}}, 1)
	if s.OK != 3 || s.Errors != 0 {
		t.Fatalf("thong ke sau warmup: ok=%d err=%d", s.OK, s.Errors)
	}
}
