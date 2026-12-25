package metainfo

import (
	"context"
	"testing"
)

func TestSnapshotForwardMatchesSaveMetaInfoToMap(t *testing.T) {
	ctx := context.Background()
	ctx = WithValue(ctx, "k1", "v1")
	ctx = WithValue(ctx, "k1", "v2")
	ctx = WithPersistentValue(ctx, "p1", "pv1")
	ctx = WithPersistentValue(ctx, "p1", "pv2")
	want := map[string]string{}
	SaveMetaInfoToMap(ctx, want)
	_, snap := SnapshotForward(ctx)
	if snap == nil {
		t.Fatal("nil snapshot")
	}
	got := snap.Map()
	if len(got) != len(want) {
		t.Fatalf("len got=%d want=%d", len(got), len(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: got %q want %q", k, got[k], v)
		}
	}
}

func TestSnapshotForwardCachesPerNode(t *testing.T) {
	ctx := context.Background()
	ctx = WithValue(ctx, "k", "v")
	ctx2, snap := SnapshotForward(ctx)
	if snap == nil || snap.Len() != 1 {
		t.Fatalf("snap=%v len=%d", snap, snap.Len())
	}
	_, snap2 := SnapshotForward(ctx2)
	if snap2 != snap {
		t.Fatal("snapshot not reused for the same node")
	}
	ctx3 := WithValue(ctx2, "k", "v2")
	_, snap3 := SnapshotForward(ctx3)
	if snap3 == snap {
		t.Fatal("snapshot reused after metainfo change")
	}
	if got := snap3.Map()[PrefixTransient+"k"]; got != "v2" {
		t.Fatalf("got %q want v2", got)
	}
}
