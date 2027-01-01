package metainfo

import (
	"context"
	"testing"
)

func TestForwardSnapshotChangedOverlay(t *testing.T) {
	ctx := WithPersistentValue(context.Background(), "key", "base")
	_, s := SnapshotForward(ctx)
	builds := 0
	build := func(m map[string]string) (string, error) {
		builds++
		return m[PrefixPersistent+"key"] + m["a"] + m["c"], nil
	}
	// These two overlays had identical additive hashes.
	m := map[string]string{"a": "0", "c": "1"}
	check := func(m map[string]string, want string) {
		t.Helper()
		if got, err := s.CachedJSONReadOnly(m, build); err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
	check(nil, "base")
	check(m, "base01")
	m["a"], m["c"] = "1", "0"
	check(m, "base10")
	check(map[string]string{PrefixPersistent + "key": "override"}, "override")
	check(nil, "base")
	if builds != 4 {
		t.Fatalf("builds=%d", builds)
	}
}
