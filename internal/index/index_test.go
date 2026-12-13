package index

import (
	"testing"
	"time"
)

func TestEntryRoundTrip(t *testing.T) {
	e := Entry{Window: "2026121223", Instance: "gw-1797102811", Seq: 7, Offset: 1 << 33, Length: 300000, CRC32C: 0xdeadbeef, MTime: time.UnixMilli(1797100000123).UTC()}
	e.MD5[3] = 9
	b := e.Marshal()
	t.Logf("kich thuoc entry: %d byte", len(b))
	got, err := Unmarshal(b)
	if err != nil || got != e {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Unmarshal(b[:len(b)-1]); err == nil {
		t.Fatal("entry cut ngan phai loi")
	}
	w, i, ok := ParseWindowKey(WindowKey("20261212", "gw-1"))
	if !ok || w != "20261212" || i != "gw-1" {
		t.Fatal(w, i, ok)
	}
}
