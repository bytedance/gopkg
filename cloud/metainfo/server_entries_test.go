package metainfo

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"unsafe"
)

type testServerEntryParentKey struct{}

func TestServerEntryContext(t *testing.T) {
	parent, cancel := context.WithCancel(context.WithValue(context.Background(), testServerEntryParentKey{}, "carried"))
	defer cancel()
	entries := []Entry{{"p", "v", CategoryPersistent}, {"t", "u", CategoryTransient}, {"s", "w", CategoryStale}}
	for _, base := range []context.Context{parent, WithPersistentValue(parent, "old", "kept"), WithBackwardValuesToSend(parent)} {
		got := SetServerMetaInfoFromEntries(base, entries)
		want := WithBackwardValuesToSend(SetMetaInfoFromEntries(base, entries))
		for _, k := range []string{"p", "old", "t", "s"} {
			gv, gok := GetValue(got, k)
			wv, wok := GetValue(want, k)
			if gv != wv || gok != wok {
				t.Fatal(k)
			}
			gv, gok = GetPersistentValue(got, k)
			wv, wok = GetPersistentValue(want, k)
			if gv != wv || gok != wok {
				t.Fatal(k)
			}
		}
		if old := base.Value(bwCtxKeySend); old != nil && got.Value(bwCtxKeySend) != old {
			t.Fatal("existing collector replaced")
		}
		var wg sync.WaitGroup
		for _, k := range []string{"x", "y", "z"} {
			wg.Add(1)
			go func(k string) {
				defer wg.Done()
				if !SendBackwardValue(got, k, k) {
					t.Error(k)
				}
			}(k)
		}
		wg.Wait()
		bw := got.Value(bwCtxKeySend)
		if !hasBackwardStore(bw) {
			t.Fatalf("missing backward store: %T", bw)
		}
		if values := AllBackwardValuesToSend(got); len(values) != 3 {
			t.Fatal("lost writes")
		}
		if _, ok := GetPersistentValue(base, "p"); ok {
			t.Fatal("mutated parent")
		}
	}
	empty := SetServerMetaInfoFromEntries(parent, []Entry{{Key: "", Value: "ignored"}})
	if getNode(empty) != nil || !SendBackwardValue(empty, "x", "y") {
		t.Fatal("empty entries")
	}
	got := SetServerMetaInfoFromEntries(parent, entries)
	if got.Value(testServerEntryParentKey{}) != "carried" {
		t.Fatal("lost parent value")
	}
	cancel()
	if got.Done() != parent.Done() || got.Err() != context.Canceled {
		t.Fatal("lost cancellation")
	}
}

var serverCtxSink context.Context

func TestPrepareServerMetaSinkMatchesEntryPath(t *testing.T) {
	parent, cancel := context.WithCancel(context.WithValue(context.Background(), testServerEntryParentKey{}, "carried"))
	defer cancel()
	outCtx, sink, ok := PrepareServerMeta(parent, 1, 2, 1)
	if !ok || outCtx == nil {
		t.Fatal("prepare failed")
	}
	sink.SetPersistent(0, "p", "pv")
	sink.SetTransient(0, "t0", "tv0")
	sink.SetTransient(1, "t1", "tv1")
	sink.SetStale(0, "s", "sv")
	want := SetServerMetaInfoFromEntries(parent, []Entry{
		{Key: "p", Value: "pv", Category: CategoryPersistent},
		{Key: "t0", Value: "tv0", Category: CategoryTransient},
		{Key: "t1", Value: "tv1", Category: CategoryTransient},
		{Key: "s", Value: "sv", Category: CategoryStale},
	})
	if !reflect.DeepEqual(GetAllValues(outCtx), GetAllValues(want)) {
		t.Fatalf("all values = %v, want %v", GetAllValues(outCtx), GetAllValues(want))
	}
	if !reflect.DeepEqual(GetAllPersistentValues(outCtx), GetAllPersistentValues(want)) {
		t.Fatalf("persistent values = %v, want %v", GetAllPersistentValues(outCtx), GetAllPersistentValues(want))
	}
	if NodeValue(outCtx) == nil {
		t.Fatal("sink context has no node")
	}
	if !SendBackwardValue(outCtx, "bk", "bv") {
		t.Fatal("backward store missing")
	}
	if v, ok := GetBackwardValueToSend(outCtx, "bk"); !ok || v != "bv" {
		t.Fatalf("backward value = %q, %v", v, ok)
	}
	if outCtx.Value(testServerEntryParentKey{}) != "carried" {
		t.Fatal("lost parent value")
	}
	cancel()
	if outCtx.Done() != parent.Done() || outCtx.Err() != context.Canceled {
		t.Fatal("lost cancellation")
	}
}

func TestPrepareServerMetaRejectsInvalidAndFallbackPaths(t *testing.T) {
	parent := context.Background()
	for _, tc := range []struct{ np, nt, ns int }{
		{0, 0, 0},
		{-1, 2, 0},
		{1, -1, 1},
		{0, 0, -1},
	} {
		if ctx, _, ok := PrepareServerMeta(parent, tc.np, tc.nt, tc.ns); ok || ctx != nil {
			t.Fatalf("PrepareServerMeta(%d,%d,%d) = %v, %v", tc.np, tc.nt, tc.ns, ctx, ok)
		}
	}
	if ctx, _, ok := PrepareServerMeta(nil, 1, 0, 0); ok || ctx != nil {
		t.Fatal("nil ctx accepted")
	}
	if _, _, ok := PrepareServerMeta(WithPersistentValue(parent, "old", "v"), 1, 0, 0); ok {
		t.Fatal("existing node accepted")
	}
	if _, _, ok := PrepareServerMeta(WithBackwardValuesToSend(parent), 1, 0, 0); ok {
		t.Fatal("existing backward store accepted")
	}
}

func TestSendBackwardValueIfEnabledSkipsFormatting(t *testing.T) {
	called := 0
	if ok := SendBackwardValueIfEnabled(context.Background(), "k", func() string {
		called++
		return "v"
	}); ok || called != 0 {
		t.Fatalf("disabled store: ok=%v called=%d", ok, called)
	}
	ctx := WithBackwardValuesToSend(context.Background())
	if ok := SendBackwardValueIfEnabled(ctx, "k", func() string {
		called++
		return "v"
	}); !ok || called != 1 {
		t.Fatalf("enabled store: ok=%v called=%d", ok, called)
	}
	if v, ok := GetBackwardValueToSend(ctx, "k"); !ok || v != "v" {
		t.Fatalf("backward value = %q, %v", v, ok)
	}
}

func BenchmarkServerEntryContext(b *testing.B) {
	entries := []Entry{{"p", "v", CategoryPersistent}, {"t", "u", CategoryTransient}, {"s", "w", CategoryStale}}
	for _, mode := range []string{"separate", "grouped"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			ctx := context.Background()
			for i := 0; i < b.N; i++ {
				if mode == "separate" {
					serverCtxSink = WithBackwardValuesToSend(SetMetaInfoFromEntries(ctx, entries))
				} else {
					serverCtxSink = SetServerMetaInfoFromEntries(ctx, entries)
				}
				if _, ok := GetValue(serverCtxSink, "t"); !ok {
					b.Fatal("missing value")
				}
			}
		})
	}
}

func TestPrepareServerMetaBoxBuckets(t *testing.T) {
	parent := context.Background()
	for _, total := range []int{1, 8, 9, 16, 17, 24, 25, 32, 33, 40, 41, 48, 49, 56, 57, 64, 65, 76, 77, 88, 89, 100, 101, 128} {
		np := total / 3
		nt := total / 3
		ns := total - np - nt
		outCtx, sink, ok := PrepareServerMeta(parent, np, nt, ns)
		if !ok || outCtx == nil {
			t.Fatalf("PrepareServerMeta(%d,%d,%d) failed", np, nt, ns)
		}
		if _, isBox := outCtx.(*serverEntryContext); !isBox {
			t.Fatalf("total=%d got %T, want *serverEntryContext", total, outCtx)
		}
		entries := make([]Entry, 0, total)
		for i := 0; i < np; i++ {
			k, v := fmt.Sprintf("pk%d", i), fmt.Sprintf("pv%d", i)
			sink.SetPersistent(i, k, v)
			entries = append(entries, Entry{Key: k, Value: v, Category: CategoryPersistent})
		}
		for i := 0; i < nt; i++ {
			k, v := fmt.Sprintf("tk%d", i), fmt.Sprintf("tv%d", i)
			sink.SetTransient(i, k, v)
			entries = append(entries, Entry{Key: k, Value: v, Category: CategoryTransient})
		}
		for i := 0; i < ns; i++ {
			k, v := fmt.Sprintf("sk%d", i), fmt.Sprintf("sv%d", i)
			sink.SetStale(i, k, v)
			entries = append(entries, Entry{Key: k, Value: v, Category: CategoryStale})
		}
		want := SetServerMetaInfoFromEntries(parent, entries)
		if !reflect.DeepEqual(GetAllValues(outCtx), GetAllValues(want)) {
			t.Fatalf("total=%d all values mismatch", total)
		}
		if !reflect.DeepEqual(GetAllPersistentValues(outCtx), GetAllPersistentValues(want)) {
			t.Fatalf("total=%d persistent values mismatch", total)
		}
		if NodeValue(outCtx) == nil {
			t.Fatalf("total=%d NodeValue nil", total)
		}
		if !SendBackwardValue(outCtx, "bk", "bv") {
			t.Fatalf("total=%d backward store missing", total)
		}
		if v, ok := GetBackwardValueToSend(outCtx, "bk"); !ok || v != "bv" {
			t.Fatalf("total=%d backward value = %q, %v", total, v, ok)
		}
		wantAllocs := float64(1)
		if total > 100 {
			wantAllocs = 2
		}
		gotAllocs := testing.AllocsPerRun(20, func() {
			ctx, _, prepOK := PrepareServerMeta(parent, np, nt, ns)
			if !prepOK {
				t.Fatal("prepare failed")
			}
			serverCtxSink = ctx
		})
		if gotAllocs != wantAllocs {
			t.Fatalf("total=%d allocs = %v, want %v", total, gotAllocs, wantAllocs)
		}
	}
}

func TestPrepareServerMetaBoxSizeClasses(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size class bounds assume 64-bit pointers")
	}
	cases := []struct {
		name      string
		size      uintptr
		sizeClass uintptr
	}{
		{"box8", unsafe.Sizeof(serverEntryBox8{}), 512},
		{"box16", unsafe.Sizeof(serverEntryBox16{}), 768},
		{"box24", unsafe.Sizeof(serverEntryBox24{}), 1024},
		{"box32", unsafe.Sizeof(serverEntryBox32{}), 1280},
		{"box40", unsafe.Sizeof(serverEntryBox40{}), 1536},
		{"box48", unsafe.Sizeof(serverEntryBox48{}), 1792},
		{"box56", unsafe.Sizeof(serverEntryBox56{}), 2048},
		{"box64", unsafe.Sizeof(serverEntryBox64{}), 2304},
		{"box76", unsafe.Sizeof(serverEntryBox76{}), 2688},
		{"box88", unsafe.Sizeof(serverEntryBox88{}), 3072},
		{"box100", unsafe.Sizeof(serverEntryBox100{}), 3456},
	}
	for _, tc := range cases {
		if tc.size > tc.sizeClass {
			t.Fatalf("%s size = %d > Go size class %d", tc.name, tc.size, tc.sizeClass)
		}
	}
}

func BenchmarkPrepareServerMeta_80(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		outCtx, sink, ok := PrepareServerMeta(parent, 30, 30, 20)
		if !ok {
			b.Fatal("prepare failed")
		}
		sink.SetPersistent(0, "k", "v")
		sink.SetTransient(0, "t", "u")
		sink.SetStale(0, "s", "w")
		serverCtxSink = outCtx
	}
}
