package metainfo

import (
	"context"
	"reflect"
	"strconv"
	"testing"
)

type testForwardParentKey struct{}

func testEntries(count int, mixed bool) []Entry {
	entries := make([]Entry, count)
	for i := range entries {
		entries[i] = Entry{Key: strconv.Itoa(i), Value: "value"}
		if mixed {
			entries[i].Category = uint8(i % 4)
			if i%7 == 0 {
				entries[i].Value = ""
			}
			if i%13 == 0 {
				entries[i].Key = ""
			}
		}
	}
	return entries
}

func TestEntryPartitionAndForward(t *testing.T) {
	parent, cancel := context.WithCancel(context.WithValue(context.WithValue(context.Background(), "method", "older"), testForwardParentKey{}, "carried"))
	defer cancel()
	for _, count := range []int{0, 1, 35, 64, 65, 128, 129} {
		for _, mixed := range []bool{false, true} {
			entries := testEntries(count, mixed)
			var wantNode, gotNode node
			wantOK := fillUnboundedEntryNode(&wantNode, entries)
			gotOK := fillEntryNode(&gotNode, entries)
			if wantOK != gotOK || !reflect.DeepEqual(&wantNode, &gotNode) {
				t.Fatalf("partition count=%d mixed=%t ok=%v/%v", count, mixed, wantOK, gotOK)
			}
			if cap(wantNode.persistent) != cap(gotNode.persistent) ||
				cap(wantNode.transient) != cap(gotNode.transient) ||
				cap(wantNode.stale) != cap(gotNode.stale) {
				t.Fatalf("partition cap count=%d mixed=%t", count, mixed)
			}
			after := SetServerMetaInfoFromEntries(parent, entries)
			if wantOK && !reflect.DeepEqual(&wantNode, getNode(after)) {
				t.Fatalf("server node count=%d mixed=%t", count, mixed)
			}
			if !wantOK && getNode(after) != nil {
				t.Fatalf("unexpected non-nil node count=%d mixed=%t", count, mixed)
			}
			want := TransferForward(context.WithValue(after, "method", "Get"))
			got := TransferForwardWithString(after, "method", "Get")
			if !reflect.DeepEqual(GetAllValues(want), GetAllValues(got)) ||
				!reflect.DeepEqual(GetAllPersistentValues(want), GetAllPersistentValues(got)) ||
				!reflect.DeepEqual(GetAllValues(TransferForward(want)), GetAllValues(TransferForward(got))) ||
				got.Value("method") != "Get" || after.Value("method") != "older" || got.Value(bwCtxKeySend) != after.Value(bwCtxKeySend) {
				t.Fatalf("forward count=%d mixed=%t", count, mixed)
			}
			later := WithValue(got, "modified", "value")
			if v, _ := GetValue(later, "modified"); v != "value" {
				t.Fatal(v)
			}
			if _, ok := GetValue(after, "modified"); ok {
				t.Fatal("parent changed")
			}
		}
	}
	// Edge cases: all-empty entries, duplicate keys, unknown category.
	var emptyUnbounded, emptyBounded node
	if fillUnboundedEntryNode(&emptyUnbounded, make([]Entry, 64)) || fillEntryNode(&emptyBounded, make([]Entry, 64)) {
		t.Fatal("all-empty entries should return false")
	}
	dups := []Entry{
		{Key: "k", Value: "v1", Category: CategoryPersistent},
		{Key: "k", Value: "v2", Category: 255},
		{Key: "t", Value: "t1", Category: CategoryTransient},
		{Key: "t", Value: "t2", Category: CategoryTransient},
		{Key: "s", Value: "s1", Category: CategoryStale},
		{Key: "s", Value: "s2", Category: CategoryStale},
	}
	var dupUnbounded, dupBounded node
	if !fillUnboundedEntryNode(&dupUnbounded, dups) || !fillEntryNode(&dupBounded, dups) ||
		!reflect.DeepEqual(&dupUnbounded, &dupBounded) {
		t.Fatal("duplicate/unknown category mismatch")
	}
	out := TransferForwardWithString(SetServerMetaInfoFromEntries(parent, []Entry{{"key", "value", CategoryTransient}}), "method", "Get")
	if out.Value(testForwardParentKey{}) != "carried" {
		t.Fatal("lost parent value")
	}
	cancel()
	if out.Done() != parent.Done() || out.Err() != context.Canceled {
		t.Fatal("lost cancellation")
	}
}

func TestUnwrapFrameworkAndBackwardSendHelpers(t *testing.T) {
	parent := context.WithValue(context.Background(), testForwardParentKey{}, "root")

	// TransferForwardWithString without transient/stale entries returns *stringValueContext.
	sv := TransferForwardWithString(parent, "method", "Get")
	if _, ok := sv.(*stringValueContext); !ok {
		t.Fatalf("expected *stringValueContext, got %T", sv)
	}
	if sv.Value("method") != "Get" || sv.Value(testForwardParentKey{}) != "root" {
		t.Fatalf("stringValueContext lookup mismatch: method=%v parent=%v", sv.Value("method"), sv.Value(testForwardParentKey{}))
	}
	if next, ok := UnwrapFrameworkContext(sv, "other"); ok || next != sv {
		t.Fatalf("expected mismatch key not to unwrap *stringValueContext")
	}
	if next, ok := UnwrapFrameworkContext(sv, "method"); !ok || next != parent {
		t.Fatalf("expected match key to unwrap *stringValueContext: ok=%v next=%v", ok, next)
	}

	// Persistent-only node also uses *stringValueContext.
	persistCtx := SetServerMetaInfoFromEntries(parent, []Entry{{Key: "p", Value: "pv", Category: CategoryPersistent}})
	svPersist := TransferForwardWithString(persistCtx, "method", "Set")
	if _, ok := svPersist.(*stringValueContext); !ok {
		t.Fatalf("expected *stringValueContext for persistent-only node, got %T", svPersist)
	}
	if next, ok := UnwrapFrameworkContext(svPersist, "method"); !ok || next != persistCtx {
		t.Fatalf("expected match key to unwrap persistent *stringValueContext")
	}

	// serverEntryContext unwraps unconditionally.
	if next, ok := UnwrapFrameworkContext(persistCtx, "anything"); !ok || next != parent {
		t.Fatalf("expected *serverEntryContext to unwrap: ok=%v next=%v", ok, next)
	}

	// forwardStringContext unwraps only on expected key match.
	transCtx := SetServerMetaInfoFromEntries(parent, []Entry{{Key: "t", Value: "tv", Category: CategoryTransient}})
	fv := TransferForwardWithString(transCtx, "method", "Fwd")
	if _, ok := fv.(*forwardStringContext); !ok {
		t.Fatalf("expected *forwardStringContext, got %T", fv)
	}
	if next, ok := UnwrapFrameworkContext(fv, "other"); ok || next != fv {
		t.Fatalf("expected mismatch key not to unwrap *forwardStringContext")
	}
	if next, ok := UnwrapFrameworkContext(fv, "method"); !ok || next != transCtx {
		t.Fatalf("expected match key to unwrap *forwardStringContext: ok=%v next=%v", ok, next)
	}

	// BackwardSend helpers.
	if !IsBackwardSendContextKey(bwCtxKeySend) {
		t.Fatal("IsBackwardSendContextKey(bwCtxKeySend) = false, want true")
	}
	if IsBackwardSendContextKey(bwCtxKeyRecv) || IsBackwardSendContextKey(ctxKey) {
		t.Fatal("IsBackwardSendContextKey returned true for non-send key")
	}
	if v := BackwardSendValue(context.Background()); v != nil {
		t.Fatalf("BackwardSendValue(Background) = %#v, want nil", v)
	}
	if v := BackwardSendValue(nil); v != nil {
		t.Fatalf("BackwardSendValue(nil) = %#v, want nil", v)
	}
	if v := BackwardSendValue(persistCtx); v == nil {
		t.Fatal("BackwardSendValue(serverEntryContext) = nil, want non-nil store")
	}
	bwCtx := WithBackwardValuesToSend(context.Background())
	if v := BackwardSendValue(bwCtx); v == nil {
		t.Fatal("BackwardSendValue(WithBackwardValuesToSend) = nil, want non-nil store")
	}
}

func BenchmarkEntryPartition(b *testing.B) {
	for _, mixed := range []bool{false, true} {
		entries := testEntries(35, mixed)
		for _, mode := range []string{"unbounded", "bounded"} {
			b.Run("mixed="+strconv.FormatBool(mixed)+"/mode="+mode, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					var out node
					if mode == "unbounded" {
						fillUnboundedEntryNode(&out, entries)
					} else {
						fillBoundedEntryNode(&out, entries)
					}
				}
			})
		}
	}
}
