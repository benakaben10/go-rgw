package config

import "testing"

func TestBlobParamsValidate(t *testing.T) {
	ok := []BlobParams{
		{LanePolicy: "pack"}, {LanePolicy: "spread", PackSpillBytes: 1}, {LanePolicy: "pack", ReplicaAlign: 4096}, {LanePolicy: "pack", ReplicaAlign: 1 << 20},
	}
	bad := []BlobParams{
		{LanePolicy: ""}, {LanePolicy: "x"}, {LanePolicy: "pack", PackSpillBytes: -1},
		{LanePolicy: "pack", ReplicaAlign: 512}, {LanePolicy: "pack", ReplicaAlign: 6000}, {LanePolicy: "pack", ReplicaAlign: 2 << 20},
	}
	for _, b := range ok {
		if err := b.validate(); err != nil {
			t.Errorf("%+v: %v", b, err)
		}
	}
	for _, b := range bad {
		if b.validate() == nil {
			t.Errorf("%+v phai bi tu choi", b)
		}
	}
}
