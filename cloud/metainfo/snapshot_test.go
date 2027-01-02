package metainfo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestSnapshotForwardDedupedServerNodeZeroAlloc(t *testing.T) {
	ctx, sink, ok := PrepareServerMeta(context.Background(), 2, 0, 0)
	if !ok {
		t.Fatal("PrepareServerMeta failed")
	}
	sink.SetPersistent(0, "p1", "v1")
	sink.SetPersistent(1, "p2", "v2")
	sink.MarkPersistentDeduped()

	// Warm the node cache once; repeated SnapshotForward calls on the same
	// request context must do 0 allocations and expose raw persistent entries.
	_, snap := SnapshotForward(ctx)
	if allocs := testing.AllocsPerRun(50, func() {
		_, snap = SnapshotForward(ctx)
	}); allocs != 0 {
		t.Fatalf("SnapshotForward deduped server node allocated %.2f, want 0", allocs)
	}
	if snap.Len() != 2 {
		t.Fatalf("snap.Len() = %d, want 2", snap.Len())
	}
	raw := snap.RawPersistent()
	if len(raw) != 2 || raw[0].Key != "p1" || raw[0].Value != "v1" || raw[1].Key != "p2" || raw[1].Value != "v2" {
		t.Fatalf("unexpected raw persistent: %+v", raw)
	}
	m := snap.Map()
	if m[PrefixPersistent+"p1"] != "v1" || m[PrefixPersistent+"p2"] != "v2" || len(m) != 2 {
		t.Fatalf("unexpected Map() on raw persistent snapshot: %+v", m)
	}
	j, err := snap.CachedJSONReadOnly(nil, func(kv map[string]string) (string, error) {
		if kv[PrefixPersistent+"p1"] != "v1" || kv[PrefixPersistent+"p2"] != "v2" || len(kv) != 2 {
			return "", fmt.Errorf("unexpected json map: %+v", kv)
		}
		return "ok", nil
	})
	if err != nil || j != "ok" {
		t.Fatalf("CachedJSONReadOnly failed: j=%q err=%v", j, err)
	}
	entries := snap.Entries()
	if len(entries) != 2 || entries[0].Key != PrefixPersistent+"p1" || entries[1].Key != PrefixPersistent+"p2" {
		t.Fatalf("unexpected lazy entries: %+v", entries)
	}
	// Derived node with persistent mutation must NOT reuse raw fastSnap.
	derived := WithPersistentValue(ctx, "p3", "v3")
	_, dsnap := SnapshotForward(derived)
	if dsnap == snap || dsnap.Len() != 3 {
		t.Fatalf("derived snapshot mismatch: same=%v len=%d", dsnap == snap, dsnap.Len())
	}
	// Concurrent Entries() materialization under -race.
	ctx2, sink2, ok := PrepareServerMeta(context.Background(), 2, 0, 0)
	if !ok {
		t.Fatal("PrepareServerMeta failed")
	}
	sink2.SetPersistent(0, "a", "1")
	sink2.SetPersistent(1, "b", "2")
	sink2.MarkPersistentDeduped()
	_, snap2 := SnapshotForward(ctx2)
	done := make(chan struct{}, 8)
	for i := 0; i < 8; i++ {
		go func() {
			e := snap2.Entries()
			if len(e) != 2 || e[0].Key != PrefixPersistent+"a" {
				t.Errorf("concurrent Entries mismatch: %+v", e)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}

	// PrepareServerMeta with BOTH persistent and transient entries must keep
	// RawPersistent() alive across TransferForwardWithString and TransferForward.
	ctx3, sink3, ok := PrepareServerMeta(context.Background(), 2, 1, 0)
	if !ok {
		t.Fatal("PrepareServerMeta (2,1,0) failed")
	}
	sink3.SetPersistent(0, "p1", "v1")
	sink3.SetPersistent(1, "p2", "v2")
	sink3.SetTransient(0, "t1", "tv1")
	sink3.MarkPersistentDeduped()

	fwdCtx := TransferForwardWithString(ctx3, "method", "QueryData")
	_, fsnap := SnapshotForward(fwdCtx)
	if allocs := testing.AllocsPerRun(50, func() {
		_, fsnap = SnapshotForward(fwdCtx)
	}); allocs != 0 {
		t.Fatalf("SnapshotForward after TransferForwardWithString allocated %.2f, want 0", allocs)
	}
	if raw := fsnap.RawPersistent(); len(raw) != 2 || raw[0].Key != "p1" || raw[1].Key != "p2" {
		t.Fatalf("unexpected raw persistent after TransferForwardWithString: %+v", raw)
	}

	tfCtx := TransferForward(ctx3)
	_, tfsnap := SnapshotForward(tfCtx)
	if raw := tfsnap.RawPersistent(); len(raw) != 2 {
		t.Fatalf("unexpected raw persistent after TransferForward: %+v", raw)
	}

	// WithPersistentValue on a deduped node updates in place or appends uniquely.
	updCtx := WithPersistentValue(fwdCtx, "p1", "v1-new")
	_, usnap := SnapshotForward(updCtx)
	if raw := usnap.RawPersistent(); len(raw) != 2 || raw[0].Value != "v1-new" || raw[1].Key != "p2" {
		t.Fatalf("unexpected raw persistent after WithPersistentValue: %+v", raw)
	}
	// WithPersistentValues on empty ctx sets persistentDeduped.
	freshCtx := WithPersistentValues(context.Background(), "k1", "v1", "k1", "v2", "k2", "v3")
	_, freshSnap := SnapshotForward(freshCtx)
	if raw := freshSnap.RawPersistent(); len(raw) != 2 || raw[0].Key != "k1" || raw[0].Value != "v2" || raw[1].Key != "k2" {
		t.Fatalf("unexpected raw persistent from WithPersistentValues: %+v", raw)
	}
	// WithValue -> WithPersistentValue -> TransferForward preserves deduped RawPersistent.
	tvCtx := WithValue(context.Background(), "t", "1")
	tvpCtx := WithPersistentValue(tvCtx, "p", "2")
	tvpFwd := TransferForward(tvpCtx)
	_, tvpSnap := SnapshotForward(tvpFwd)
	if raw := tvpSnap.RawPersistent(); len(raw) != 1 || raw[0].Key != "p" || raw[0].Value != "2" {
		t.Fatalf("unexpected raw persistent after WithValue->WithPersistentValue->TransferForward: %+v", raw)
	}
	wantTVP := map[string]string{}
	SaveMetaInfoToMap(tvpFwd, wantTVP)
	if got := tvpSnap.Map(); !reflect.DeepEqual(got, wantTVP) {
		t.Fatalf("tvp Map mismatch: got=%+v want=%+v", got, wantTVP)
	}
	// WithValue -> WithPersistentValues -> TransferForward preserves deduped RawPersistent.
	tvpsCtx := WithPersistentValues(tvCtx, "p1", "1", "p2", "2", "p1", "3")
	tvpsFwd := TransferForward(tvpsCtx)
	_, tvpsSnap := SnapshotForward(tvpsFwd)
	if raw := tvpsSnap.RawPersistent(); len(raw) != 2 || raw[0].Key != "p1" || raw[0].Value != "3" || raw[1].Key != "p2" || raw[1].Value != "2" {
		t.Fatalf("unexpected raw persistent after WithValue->WithPersistentValues->TransferForward: %+v", raw)
	}
	wantTVPS := map[string]string{}
	SaveMetaInfoToMap(tvpsFwd, wantTVPS)
	if got := tvpsSnap.Map(); !reflect.DeepEqual(got, wantTVPS) {
		t.Fatalf("tvps Map mismatch: got=%+v want=%+v", got, wantTVPS)
	}
	if entries := tvpsSnap.Entries(); len(entries) != 2 || entries[0].Key != PrefixPersistent+"p1" || entries[0].Value != "3" || entries[1].Key != PrefixPersistent+"p2" || entries[1].Value != "2" {
		t.Fatalf("tvps Entries mismatch: %+v", entries)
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

func TestSidecarAuditMetainfoFixes(t *testing.T) {
	if got := unsafe.Sizeof(node{}); got > 80 {
		t.Fatalf("node size %d exceeds 80 bytes", got)
	}
	if got := SetServerMetaInfoFromEntries(nil, []Entry{{Key: "k", Value: "v"}}); got != nil {
		t.Fatalf("expected nil for nil ctx, got %v", got)
	}
	base := WithValue(context.Background(), "base", "1")
	pctx := SetMetaInfoFromPairs(base, []string{
		PrefixPersistent + "k", "v1",
		PrefixPersistent + "k", "",
	})
	if v, ok := GetPersistentValue(pctx, "k"); !ok || v != "v1" {
		t.Fatalf("pairs empty value clobbered key: v=%q ok=%v", v, ok)
	}
	ectx := SetMetaInfoFromEntries(base, []Entry{
		{Key: "k", Value: "v1", Category: CategoryPersistent},
		{Key: "k", Value: "", Category: CategoryPersistent},
		{Key: "UPSTREAM_x", Value: "v", Category: CategoryTransient},
	})
	if v, ok := GetPersistentValue(ectx, "k"); !ok || v != "v1" {
		t.Fatalf("entries empty value clobbered key: v=%q ok=%v", v, ok)
	}
	if v, ok := GetValue(ectx, "UPSTREAM_x"); !ok || v != "v" {
		t.Fatalf("entries misclassified transient UPSTREAM_ key: v=%q ok=%v", v, ok)
	}
	dedupCtx := WithPersistentValue(context.Background(), "p", "1")
	_, s1 := SnapshotForward(dedupCtx)
	if len(s1.RawPersistent()) != 1 {
		t.Fatalf("expected RawPersistent on deduped node")
	}
	fwdCtx := TransferForward(dedupCtx)
	_, s2 := SnapshotForward(fwdCtx)
	if raw := s2.RawPersistent(); len(raw) != 1 || raw[0].Key != "p" || raw[0].Value != "1" {
		t.Fatalf("expected RawPersistent after SnapshotForward->TransferForward, got %+v", raw)
	}
	parent := WithBackwardValues(context.Background())
	SetBackwardValue(parent, "seed", "1")
	attempt := ForkBackwardValues(parent)
	SetBackwardValue(attempt, "k", "v1")
	PublishBackwardValues(attempt)
	SetBackwardValue(parent, "k", "v2")
	PublishBackwardValues(attempt)
	if v, ok := RecvBackwardValue(parent, "k"); !ok || v != "v2" {
		t.Fatalf("second PublishBackwardValues overwrote parent: v=%q ok=%v", v, ok)
	}
}

func TestSnapshotForwardConcurrentMarkDedupedNoPanic(t *testing.T) {
	for i := 0; i < 200; i++ {
		nd := &node{persistent: []kv{{key: "p", val: "1"}}}
		ctx := withNode(context.Background(), nd)
		start := make(chan struct{})
		done := make(chan struct{}, 2)
		go func() {
			<-start
			nd.markPersistentDeduped()
			done <- struct{}{}
		}()
		go func() {
			<-start
			_, s := SnapshotForward(ctx)
			if s == nil || s.Len() != 1 {
				t.Errorf("unexpected snapshot: %+v", s)
			}
			done <- struct{}{}
		}()
		close(start)
		<-done
		<-done
	}
}

func TestForwardMetaSnapshotNestedCallbacksNoDeadlock(t *testing.T) {
	ctx := WithPersistentValue(WithValue(context.Background(), "t1", "v1"), "p1", "pv1")
	_, snap := SnapshotForward(ctx)
	if snap == nil {
		t.Fatal("nil snapshot")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		got := snap.CachedAny(func() any {
			cm := snap.CachedMap()
			j, err := snap.CachedJSON(nil, func(m map[string]string) (string, error) {
				if len(m) != len(cm) {
					return "", fmt.Errorf("map len mismatch: %d vs %d", len(m), len(cm))
				}
				return fmt.Sprintf("any-json=%d", len(m)), nil
			})
			if err != nil {
				t.Errorf("nested CachedJSON err: %v", err)
			}
			return j
		})
		if got != "any-json=2" {
			t.Errorf("CachedAny = %v, want any-json=2", got)
		}
	}()
	<-done

	ctx2 := WithPersistentValue(WithValue(context.Background(), "t2", "v2"), "p2", "pv2")
	_, snap2 := SnapshotForward(ctx2)
	j2, err := snap2.CachedJSONReadOnly(nil, func(m map[string]string) (string, error) {
		av := snap2.CachedAny(func() any {
			return fmt.Sprintf("ro=%d", len(snap2.CachedMap()))
		})
		return av.(string), nil
	})
	if err != nil || j2 != "ro=2" {
		t.Fatalf("nested CachedJSONReadOnly = %q, %v", j2, err)
	}
}

func TestNodeCacheSizeWithin160Bytes(t *testing.T) {
	if got := unsafe.Sizeof(nodeCache{}); got > 160 {
		t.Fatalf("sizeof(nodeCache) = %d, want <= 160", got)
	}
}

func TestForwardMetaSnapshotConcurrentSingleBuild(t *testing.T) {
	const workers = 8

	ctx := WithPersistentValue(WithValue(context.Background(), "t1", "v1"), "p1", "pv1")
	_, snap := SnapshotForward(ctx)
	if snap == nil {
		t.Fatal("nil snapshot")
	}

	var jsonCalls atomic.Int32
	var jsonROCalls atomic.Int32
	var anyCalls atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			cm := snap.CachedMap()
			if len(cm) != 2 {
				t.Errorf("CachedMap len = %d, want 2", len(cm))
			}
			j, err := snap.CachedJSON(nil, func(m map[string]string) (string, error) {
				jsonCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return fmt.Sprintf("json=%d", len(m)), nil
			})
			if err != nil || j != "json=2" {
				t.Errorf("CachedJSON = %q, %v", j, err)
			}
			av := snap.CachedAny(func() any {
				anyCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return "any-ok"
			})
			if av != "any-ok" {
				t.Errorf("CachedAny = %v, want any-ok", av)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := jsonCalls.Load(); got != 1 {
		t.Fatalf("CachedJSON build calls = %d, want 1", got)
	}
	if got := anyCalls.Load(); got != 1 {
		t.Fatalf("CachedAny build calls = %d, want 1", got)
	}

	ctxRO := WithPersistentValue(context.Background(), "p1", "pv1")
	_, snapRO := SnapshotForward(ctxRO)
	startRO := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startRO
			j, err := snapRO.CachedJSONReadOnly(nil, func(m map[string]string) (string, error) {
				jsonROCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return fmt.Sprintf("ro=%d", len(m)), nil
			})
			if err != nil || j != "ro=1" {
				t.Errorf("CachedJSONReadOnly = %q, %v", j, err)
			}
		}()
	}
	close(startRO)
	wg.Wait()
	if got := jsonROCalls.Load(); got != 1 {
		t.Fatalf("CachedJSONReadOnly build calls = %d, want 1", got)
	}
}

func TestForwardMetaSnapshotBuildPanicReleasesLock(t *testing.T) {
	ctx := WithPersistentValue(context.Background(), "k", "v")
	_, snap := SnapshotForward(ctx)

	func() {
		defer func() { _ = recover() }()
		snap.CachedAny(func() any { panic("boom-any") })
	}()
	if got := snap.CachedAny(func() any { return "recovered-any" }); got != "recovered-any" {
		t.Fatalf("CachedAny after panic = %v, want recovered-any", got)
	}

	func() {
		defer func() { _ = recover() }()
		_, _ = snap.CachedJSON(nil, func(map[string]string) (string, error) { panic("boom-json") })
	}()
	if got, err := snap.CachedJSON(nil, func(m map[string]string) (string, error) {
		return fmt.Sprintf("recovered=%d", len(m)), nil
	}); err != nil || got != "recovered=1" {
		t.Fatalf("CachedJSON after panic = %q, %v", got, err)
	}
}
