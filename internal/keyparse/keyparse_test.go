package keyparse

import (
	"errors"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	p, err := Compile("{source}/{yyyymmddhhmmss}/{rest}")
	if err != nil {
		t.Fatal(err)
	}
	k, err := p.Parse("C01AB/20261212103045/obj_7f3a.bin")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 12, 10, 30, 45, 0, time.UTC)
	if k.Source != "C01AB" || !k.Time.Equal(want) || k.Rest != "obj_7f3a.bin" {
		t.Fatalf("ket qua sai: %+v", k)
	}
	if k.Suffix() != "103045/obj_7f3a.bin" {
		t.Fatalf("suffix sai: %s", k.Suffix())
	}
	if k.Day() != "20261212" || k.Hour() != "2026121210" {
		t.Fatalf("day/hour sai: %s %s", k.Day(), k.Hour())
	}
	k, err = p.Parse("C01/20261212103045/a/b/c.jpg")
	if err != nil || k.Rest != "a/b/c.jpg" {
		t.Fatalf("rest nhieu segment: %+v %v", k, err)
	}
}

func TestParseReject(t *testing.T) {
	p, _ := Compile("{source}/{yyyymmddhhmmss}/{rest}")
	for _, key := range []string{
		"", "C01", "C01/20261212103045", "C01/20261212103045/", "/20261212103045/x",
		"C01/2026121210304/x", "C01/20261332103045/x", "C01/2026121210304x/x", "../20261212103045/x",
	} {
		if _, err := p.Parse(key); !errors.Is(err, ErrNoMatch) {
			t.Errorf("key %q phai bi tu choi, err=%v", key, err)
		}
	}
}

func TestCompileErrors(t *testing.T) {
	for _, src := range []string{"", "{source}", "{yyyymmdd}/x", "{rest}/{source}/{yyyymmdd}", "{source}/{bad}", "{source}/{yyyymmdd}/{source}"} {
		if _, err := Compile(src); err == nil {
			t.Errorf("mau %q phai loi", src)
		}
	}
	p, err := Compile("rec/{source}/{yyyy-mm-dd}/{rest}")
	if err != nil {
		t.Fatal(err)
	}
	k, err := p.Parse("rec/src9/2026-01-31/x.bin")
	if err != nil || k.Day() != "20260131" {
		t.Fatalf("literal + yyyy-mm-dd: %+v %v", k, err)
	}
	if _, err := p.Parse("img/src9/2026-01-31/x.bin"); err == nil {
		t.Fatal("literal sai phai bi tu choi")
	}
}
