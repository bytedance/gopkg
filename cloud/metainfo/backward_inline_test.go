package metainfo

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestBackwardInlineSlotsAndSnapshot(t *testing.T) {
	p := &bwInlineCtxValue{}
	ctx := context.WithValue(context.Background(), bwCtxKeySend, p)

	if !SendBackwardValue(ctx, "K_ProcessAtTime", "1") {
		t.Fatal("send failed")
	}
	if !SendBackwardValue(ctx, "uber-trace-id", "abc") {
		t.Fatal("send failed")
	}
	if !SendBackwardValue(ctx, "K_ProcessAtTime", "2") {
		t.Fatal("send failed")
	}
	if v, ok := GetBackwardValueToSend(ctx, "K_ProcessAtTime"); !ok || v != "2" {
		t.Fatalf("overwrite failed: %q %v", v, ok)
	}

	// Overflow the inline slots; the rest must land in the map.
	for i := 0; i < backwardInlineSlots+2; i++ {
		SendBackwardValue(ctx, fmt.Sprintf("k%d", i), fmt.Sprintf("v%d", i))
	}
	if p.n != backwardInlineSlots {
		t.Fatalf("inline slots = %d, want %d", p.n, backwardInlineSlots)
	}
	if len(p.kvs) != 4 {
		t.Fatalf("overflow map = %d, want 4", len(p.kvs))
	}

	snap := SnapshotBackwardValuesToSend(ctx)
	if snap == nil {
		t.Fatal("snapshot is nil")
	}
	got := make(map[string]string, snap.Len())
	snap.Range(func(k, v string) bool {
		got[k] = v
		return true
	})
	all := AllBackwardValuesToSend(ctx)
	if len(got) != len(all) {
		t.Fatalf("snapshot len = %d, all len = %d", len(got), len(all))
	}
	for k, v := range all {
		if got[k] != v {
			t.Fatalf("snapshot[%s] = %q, want %q", k, got[k], v)
		}
	}
	if v := got["K_ProcessAtTime"]; v != "2" {
		t.Fatalf("last value = %q, want 2", v)
	}
}

func TestBackwardSnapshotNilContext(t *testing.T) {
	if snap := SnapshotBackwardValuesToSend(context.Background()); snap != nil {
		t.Fatal("snapshot should be nil without WithBackwardValuesToSend")
	}
}

func TestForkPlainReceiverOverwriteKeepsSingleValue(t *testing.T) {
	parent := WithBackwardValues(context.Background())
	SetBackwardValues(parent, "a", "old", "b", "old", "c", "old", "d", "old", "e", "old", "f", "old")
	child := ForkBackwardValues(parent)
	SetBackwardValue(child, "a", "new")
	if got := RecvAllBackwardValues(child); got["a"] != "new" || len(got) != 6 {
		t.Fatalf("child values = %v, want a=new with 6 keys", got)
	}
	if v, ok := RecvBackwardValue(child, "a"); !ok || v != "new" {
		t.Fatalf("child a = %q/%v, want new", v, ok)
	}
	PublishBackwardValues(child)
	if got := RecvAllBackwardValues(parent); got["a"] != "new" || len(got) != 6 {
		t.Fatalf("parent values = %v, want a=new with 6 keys", got)
	}
}

func TestWithBackwardValuesInlineForkOverwrite(t *testing.T) {
	parent := WithBackwardValuesInline(context.Background())
	SetBackwardValues(parent, "a", "old", "b", "old", "c", "old", "d", "old", "e", "old", "f", "old")
	child := ForkBackwardValues(parent)
	SetBackwardValue(child, "e", "new")
	if v, ok := RecvBackwardValue(child, "e"); !ok || v != "new" {
		t.Fatalf("child e = %q/%v, want new", v, ok)
	}
	if got := RecvAllBackwardValues(child); got["e"] != "new" || len(got) != 6 {
		t.Fatalf("child values = %v, want e=new with 6 keys", got)
	}
	PublishBackwardValues(child)
	if got := RecvAllBackwardValues(parent); got["e"] != "new" || len(got) != 6 {
		t.Fatalf("parent values = %v, want e=new with 6 keys", got)
	}
}

func TestForkEmptyInlineReceiverZeroMapAlloc(t *testing.T) {
	parent := WithBackwardValuesInline(context.Background())
	child := ForkBackwardValues(parent)
	SetBackwardValues(child, "k1", "v1", "k2", "v2")
	if v, ok := RecvBackwardValue(child, "k1"); !ok || v != "v1" {
		t.Fatalf("child k1 = %q/%v, want v1", v, ok)
	}
	PublishBackwardValues(child)
	if got := RecvAllBackwardValues(parent); len(got) != 2 || got["k1"] != "v1" || got["k2"] != "v2" {
		t.Fatalf("parent values = %v, want k1=v1,k2=v2", got)
	}

	plainParent := WithBackwardValues(context.Background())
	plainChild := ForkBackwardValues(plainParent)
	SetBackwardValues(plainChild, "p1", "v1")
	PublishBackwardValues(plainChild)
	if v, ok := RecvBackwardValue(plainParent, "p1"); !ok || v != "v1" {
		t.Fatalf("plainParent p1 = %q/%v, want v1", v, ok)
	}

	base := WithBackwardValuesInline(context.Background())
	allocs := testing.AllocsPerRun(200, func() {
		c := ForkBackwardValues(base)
		SetBackwardValue(c, "k1", "v1")
		PublishBackwardValues(c)
	})
	if allocs > 1 {
		t.Fatalf("empty inline fork+set+publish allocs = %v, want <= 1", allocs)
	}
}

func TestNodeContextWrappedAndKeySafety(t *testing.T) {
	nc := WithPersistentValue(WithValue(context.Background(), "k1", "v1"), "p1", "pv1")
	wrapped := context.WithValue(nc, struct{}{}, "other")
	cancellable, cancel := context.WithCancel(wrapped)
	defer cancel()

	if v, ok := GetValue(cancellable, "k1"); !ok || v != "v1" {
		t.Fatalf("GetValue(k1) = %q/%v, want v1", v, ok)
	}
	if v, ok := GetPersistentValue(cancellable, "p1"); !ok || v != "pv1" {
		t.Fatalf("GetPersistentValue(p1) = %q/%v, want pv1", v, ok)
	}
	if got := cancellable.Value(nil); got != nil {
		t.Fatalf("Value(nil) = %v, want nil", got)
	}
	if got := cancellable.Value([]int{1}); got != nil {
		t.Fatalf("Value(uncomparable) = %v, want nil", got)
	}
	if got := nc.Value(struct{}{}); got != nil {
		t.Fatalf("nc.Value(unknown) = %v, want nil", got)
	}
	if !IsMetaInfoContextKey(ctxKey) || IsMetaInfoContextKey(nil) || IsMetaInfoContextKey([]int{1}) {
		t.Fatal("IsMetaInfoContextKey edge check failed")
	}
}

func BenchmarkWithBackwardValues(b *testing.B) {
	for _, keys := range []int{0, 1, 4, 8} {
		b.Run(fmt.Sprintf("keys=%d", keys), func(b *testing.B) {
			b.ReportAllocs()
			base := context.Background()
			for i := 0; i < b.N; i++ {
				ctx := WithBackwardValues(base)
				for j := 0; j < keys; j++ {
					SetBackwardValue(ctx, fmt.Sprintf("k%d", j), "v")
				}
				_ = ctx
			}
		})
	}
}

func TestMetainfoUsesStdlibValueCtx(t *testing.T) {
	if got := reflect.TypeOf(WithValue(context.Background(), "k", "v")).String(); got != "*context.valueCtx" {
		t.Fatalf("WithValue wrapper type = %s, want *context.valueCtx", got)
	}
	if got := reflect.TypeOf(WithBackwardValuesInline(context.Background())).String(); got != "*context.valueCtx" {
		t.Fatalf("WithBackwardValuesInline wrapper type = %s, want *context.valueCtx", got)
	}
	if got := reflect.TypeOf(WithBackwardValuesToSendInline(context.Background())).String(); got != "*context.valueCtx" {
		t.Fatalf("WithBackwardValuesToSendInline wrapper type = %s, want *context.valueCtx", got)
	}
}

func TestWithBackwardValuesToSendInline(t *testing.T) {
	base := context.Background()
	ctx := WithBackwardValuesToSendInline(base)
	if same := WithBackwardValuesToSendInline(ctx); same != ctx {
		t.Fatal("WithBackwardValuesToSendInline did not preserve existing send store")
	}
	SendBackwardValues(ctx, "a", "1", "b", "2", "c", "3", "d", "4")
	for _, k := range []string{"a", "b", "c", "d"} {
		if v, ok := GetBackwardValueToSend(ctx, k); !ok || v == "" {
			t.Fatalf("missing inline key %q: ok=%v v=%q", k, ok, v)
		}
	}
	// 5th key spills to map cleanly alongside the 4 inline entries.
	SendBackwardValue(ctx, "e", "5")
	got := make(map[string]string)
	if !RangeBackwardValuesToSend(ctx, func(k, v string) bool {
		got[k] = v
		return true
	}) {
		t.Fatal("RangeBackwardValuesToSend returned false")
	}
	if len(got) != 5 || got["a"] != "1" || got["e"] != "5" {
		t.Fatalf("ranged = %v", got)
	}
	all := AllBackwardValuesToSend(ctx)
	if len(all) != 5 || all["a"] != "1" || all["e"] != "5" {
		t.Fatalf("all = %v", all)
	}

	inlineAllocs := testing.AllocsPerRun(200, func() {
		c := WithBackwardValuesToSendInline(base)
		SendBackwardValues(c, "a", "1", "b", "2", "c", "3", "d", "4")
		_ = c
	})
	plainAllocs := testing.AllocsPerRun(200, func() {
		c := WithBackwardValuesToSend(base)
		SendBackwardValues(c, "a", "1", "b", "2", "c", "3", "d", "4")
		_ = c
	})
	if inlineAllocs > 2 {
		t.Fatalf("WithBackwardValuesToSendInline(4 keys) allocs = %v, want <= 2", inlineAllocs)
	}
	if plainAllocs <= inlineAllocs {
		t.Fatalf("expected inline (%v) < plain (%v) allocs", inlineAllocs, plainAllocs)
	}
}

func TestRangeBackwardValuesToSend(t *testing.T) {
	if RangeBackwardValuesToSend(context.Background(), func(string, string) bool { return true }) {
		t.Fatal("range without send store should return false")
	}
	ctx := WithBackwardValuesToSend(context.Background())
	SendBackwardValues(ctx, "a", "1", "b", "2", "c", "3")
	got := make(map[string]string)
	if !RangeBackwardValuesToSend(ctx, func(k, v string) bool {
		got[k] = v
		return true
	}) {
		t.Fatal("range should return true")
	}
	if len(got) != 3 || got["a"] != "1" || got["b"] != "2" || got["c"] != "3" {
		t.Fatalf("range values = %v", got)
	}
	count := 0
	if !RangeBackwardValuesToSend(ctx, func(string, string) bool {
		count++
		return false
	}) || count != 1 {
		t.Fatalf("early stop count = %d", count)
	}
}

func TestBackwardInlineBatchFillsSlotsBeforeSpill(t *testing.T) {
	for _, total := range []int{5, 10, 17} {
		pairs := make([]string, 0, total*2)
		for i := 0; i < total; i++ {
			pairs = append(pairs, fmt.Sprintf("k-%02d", i), fmt.Sprintf("v-%02d", i))
		}

		recvStore := &bwInlineCtxValue{}
		recvCtx := context.WithValue(context.Background(), bwCtxKeyRecv, recvStore)
		if !SetBackwardValues(recvCtx, pairs...) {
			t.Fatalf("total=%d SetBackwardValues returned false", total)
		}
		if recvStore.n != backwardInlineSlots {
			t.Fatalf("total=%d recvStore.n = %d, want %d", total, recvStore.n, backwardInlineSlots)
		}
		if len(recvStore.kvs) != total-backwardInlineSlots {
			t.Fatalf("total=%d len(recvStore.kvs) = %d, want %d", total, len(recvStore.kvs), total-backwardInlineSlots)
		}
		for i := 0; i < total; i++ {
			k, want := fmt.Sprintf("k-%02d", i), fmt.Sprintf("v-%02d", i)
			if got, ok := RecvBackwardValue(recvCtx, k); !ok || got != want {
				t.Fatalf("total=%d RecvBackwardValue(%s) = %q/%v, want %q", total, k, got, ok, want)
			}
		}
		if all := RecvAllBackwardValues(recvCtx); len(all) != total {
			t.Fatalf("total=%d len(RecvAllBackwardValues) = %d, want %d", total, len(all), total)
		}

		sendStore := &bwInlineCtxValue{}
		sendCtx := context.WithValue(context.Background(), bwCtxKeySend, sendStore)
		if !SendBackwardValues(sendCtx, pairs...) {
			t.Fatalf("total=%d SendBackwardValues returned false", total)
		}
		if sendStore.n != backwardInlineSlots {
			t.Fatalf("total=%d sendStore.n = %d, want %d", total, sendStore.n, backwardInlineSlots)
		}
		if len(sendStore.kvs) != total-backwardInlineSlots {
			t.Fatalf("total=%d len(sendStore.kvs) = %d, want %d", total, len(sendStore.kvs), total-backwardInlineSlots)
		}
	}

	mapStore := &bwInlineCtxValue{}
	mapCtx := context.WithValue(context.Background(), bwCtxKeyRecv, mapStore)
	if !SetBackwardValuesFromMap(mapCtx, map[string]string{
		"m0": "v0", "m1": "v1", "m2": "v2", "m3": "v3", "m4": "v4", "m5": "v5",
	}) {
		t.Fatal("SetBackwardValuesFromMap returned false")
	}
	if mapStore.n != backwardInlineSlots || len(mapStore.kvs) != 2 {
		t.Fatalf("mapStore n=%d len(kvs)=%d, want 4/2", mapStore.n, len(mapStore.kvs))
	}

	dupStore := &bwInlineCtxValue{}
	dupCtx := context.WithValue(context.Background(), bwCtxKeyRecv, dupStore)
	if !SetBackwardValues(dupCtx, "a", "1", "b", "2", "a", "3", "c", "4", "d", "5", "e", "6") {
		t.Fatal("SetBackwardValues(dup) returned false")
	}
	if dupStore.n != backwardInlineSlots || len(dupStore.kvs) != 1 {
		t.Fatalf("dupStore n=%d len(kvs)=%d, want 4/1", dupStore.n, len(dupStore.kvs))
	}
	if v, ok := RecvBackwardValue(dupCtx, "a"); !ok || v != "3" {
		t.Fatalf("dupStore a = %q/%v, want 3", v, ok)
	}
	if _, inMap := dupStore.kvs["a"]; inMap {
		t.Fatalf("duplicate inline key %q spilled into overflow map: %v", "a", dupStore.kvs)
	}

	// Overflow-only fork invariant: n == 0 with non-empty kvs must not use inline slots.
	overflowOnly := &bwInlineCtxValue{kvs: map[string]string{"a": "old"}}
	overflowOnly.set("a", "new")
	overflowOnly.set("b", "v")
	if overflowOnly.n != 0 || len(overflowOnly.kvs) != 2 || overflowOnly.kvs["a"] != "new" || overflowOnly.kvs["b"] != "v" {
		t.Fatalf("overflow-only invariant broken: n=%d kvs=%v", overflowOnly.n, overflowOnly.kvs)
	}
}
