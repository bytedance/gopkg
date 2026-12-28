package metainfo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"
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

func TestSnapshotForwardSizesDupesAndConcurrentDCL(t *testing.T) {
	for _, n := range []int{0, 1, 128, 129} {
		ctx := context.Background()
		want := map[string]string{}
		for i := 0; i < n; i++ {
			k := fmt.Sprintf("k%d", i)
			v := fmt.Sprintf("v%d", i)
			if i%2 == 0 {
				ctx = WithValue(ctx, k, v)
				if i == 0 {
					ctx = WithValue(ctx, k, v+"-dup")
				}
			} else {
				ctx = WithPersistentValue(ctx, k, v)
				if i == 1 {
					ctx = WithPersistentValue(ctx, k, v+"-dup")
				}
			}
		}
		SaveMetaInfoToMap(ctx, want)
		_, snap := SnapshotForward(ctx)
		if n == 0 {
			if snap != nil {
				t.Fatalf("n=0 snap=%v", snap)
			}
			continue
		}
		if snap == nil || snap.Len() != len(want) {
			t.Fatalf("n=%d snap=%v len=%d want=%d", n, snap, snap.Len(), len(want))
		}
		var wg sync.WaitGroup
		var jsonBuilds, anyBuilds int32
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, s2 := SnapshotForward(ctx)
				if s2 != snap {
					t.Errorf("n=%d snap mismatch", n)
				}
				cm := s2.CachedMap()
				if len(cm) != len(want) {
					t.Errorf("n=%d CachedMap len=%d want=%d", n, len(cm), len(want))
				}
				for k, v := range want {
					if cm[k] != v {
						t.Errorf("n=%d key=%s got=%q want=%q", n, k, cm[k], v)
					}
				}
				j, err := s2.CachedJSONReadOnly(nil, func(m map[string]string) (string, error) {
					atomic.AddInt32(&jsonBuilds, 1)
					return fmt.Sprintf("len=%d", len(m)), nil
				})
				if err != nil || j != fmt.Sprintf("len=%d", len(want)) {
					t.Errorf("n=%d CachedJSONReadOnly = %q, %v", n, j, err)
				}
				av := s2.CachedAny(func() any {
					atomic.AddInt32(&anyBuilds, 1)
					return "cached"
				})
				if av != "cached" {
					t.Errorf("n=%d CachedAny = %v", n, av)
				}
			}()
		}
		wg.Wait()
		if atomic.LoadInt32(&jsonBuilds) == 0 || atomic.LoadInt32(&anyBuilds) == 0 {
			t.Fatalf("n=%d builds json=%d any=%d", n, jsonBuilds, anyBuilds)
		}
	}
}

func TestTransferForwardWithStringAndBoxString(t *testing.T) {
	longVal := strings.Repeat("x", 129)
	ctx := TransferForwardWithString(context.Background(), "tk", "tv")
	if v := ctx.Value("tk"); v != "tv" {
		t.Fatalf("n==nil value = %v", v)
	}
	ctx2 := WithValue(context.Background(), "a", "b")
	ctx2 = TransferForwardWithString(ctx2, "tk2", "")
	if v := ctx2.Value("tk2"); v != "" {
		t.Fatalf("empty value = %v", v)
	}
	ctx3 := TransferForwardWithString(ctx2, "long", longVal)
	if v := ctx3.Value("long"); v != longVal {
		t.Fatalf("long value mismatch")
	}
	// Verify boxString clones short slices instead of retaining a backing slab.
	slab := strings.Repeat("a", 32768)
	short := slab[10:20]
	boxed := boxString(short).(string)
	if boxed != short {
		t.Fatalf("boxed mismatch: %q vs %q", boxed, short)
	}
	slabHdr := (*reflect.StringHeader)(unsafe.Pointer(&slab))
	boxedHdr := (*reflect.StringHeader)(unsafe.Pointer(&boxed))
	if boxedHdr.Data >= slabHdr.Data && boxedHdr.Data < slabHdr.Data+uintptr(slabHdr.Len) {
		t.Fatalf("boxed string still aliases slab backing array: boxed=0x%x slab=[0x%x,0x%x)",
			boxedHdr.Data, slabHdr.Data, slabHdr.Data+uintptr(slabHdr.Len))
	}
}

func TestSnapshotForwardDirectNodeDuplicates(t *testing.T) {
	for _, total := range []int{4, 130} {
		n := &node{}
		n.transient = append(n.transient, kv{key: "dup", val: "v1"}, kv{key: "dup", val: "v2"})
		n.persistent = append(n.persistent, kv{key: "pdup", val: "p1"}, kv{key: "pdup", val: "p2"})
		for i := 0; i < total-4; i++ {
			n.transient = append(n.transient, kv{key: fmt.Sprintf("k%d", i), val: "x"})
		}
		ctx := context.WithValue(context.Background(), ctxKey, n)
		_, snap := SnapshotForward(ctx)
		if snap == nil {
			t.Fatalf("total=%d nil snap", total)
		}
		got := snap.Map()
		if got[PrefixTransient+"dup"] != "v2" || got[PrefixPersistent+"pdup"] != "p2" {
			t.Fatalf("total=%d dedupe mismatch: dup=%q pdup=%q",
				total, got[PrefixTransient+"dup"], got[PrefixPersistent+"pdup"])
		}
		if snap.Len() != total-2 {
			t.Fatalf("total=%d len=%d want=%d", total, snap.Len(), total-2)
		}
	}
}

func TestBackwardInlineReserveMapSpillBoundary(t *testing.T) {
	ctx := WithBackwardValuesToSendInline(context.Background())
	for _, total := range []int{4, 5, 10, 11, 20} {
		c := WithBackwardValuesToSendInline(context.Background())
		m := make(map[string]string, total)
		for i := 0; i < total; i++ {
			m[fmt.Sprintf("k%d", i)] = fmt.Sprintf("v%d", i)
		}
		SendBackwardValuesFromMap(c, m)
		got := AllBackwardValuesToSend(c)
		if len(got) != total {
			t.Fatalf("total=%d got len=%d", total, len(got))
		}
		for k, v := range m {
			if got[k] != v {
				t.Fatalf("total=%d key=%s got=%q want=%q", total, k, got[k], v)
			}
		}
	}
	_ = ctx
}
