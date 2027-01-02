// Copyright 2026 ByteDance Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package metainfo

import (
	"context"
	"sync/atomic"
	"unsafe"
)

type boxedString struct {
	s string
	v any
}

var (
	emptyBoxedString  any = ""
	boxedStringTable  [256]unsafe.Pointer
)

// boxString caches low-cardinality short strings (<= 128B) in a bounded
// write-once table so TransferForwardWithString avoids repeated convTstring
// allocations. Strings are cloned before insertion so a slice into a large wire
// buffer or slab can never be pinned.
func boxString(s string) any {
	if len(s) == 0 {
		return emptyBoxedString
	}
	if len(s) > 128 {
		return s
	}
	idx := uint32(pairHash(s)) & uint32(len(boxedStringTable)-1)
	if p := (*boxedString)(atomic.LoadPointer(&boxedStringTable[idx])); p != nil {
		if p.s == s {
			return p.v
		}
		return s
	}
	cloned := string([]byte(s))
	entry := &boxedString{s: cloned, v: cloned}
	if atomic.CompareAndSwapPointer(&boxedStringTable[idx], nil, unsafe.Pointer(entry)) {
		return entry.v
	}
	if p := (*boxedString)(atomic.LoadPointer(&boxedStringTable[idx])); p != nil && p.s == s {
		return p.v
	}
	return s
}

// RangeForward calls f for each metainfo kv that is forwarded to the next
// service, with the same keys and order as SaveMetaInfoToMap: transient values
// under PrefixTransient, then persistent values under PrefixPersistent.
// Transient-upstream values are dropped, matching TransferForward. It lets the
// caller build the transport header batch without an intermediate map.
func RangeForward(ctx context.Context, f func(k, v string) bool) {
	if ctx == nil || f == nil {
		return
	}
	n := getNode(ctx)
	if n == nil {
		return
	}
	for _, kv := range n.transient {
		if !f(PrefixTransient+kv.key, kv.val) {
			return
		}
	}
	for _, kv := range n.persistent {
		if !f(PrefixPersistent+kv.key, kv.val) {
			return
		}
	}
}

// TransferForwardWithString sets a framework value at the same boundary that
// publishes the forwarded metadata. Incoming contexts keep their original node.
func TransferForwardWithString(ctx context.Context, key, value string) context.Context {
	if ctx == nil {
		panic("cannot create context from nil parent")
	}
	n := getNode(ctx)
	if n == nil || (len(n.transient) == 0 && len(n.stale) == 0) {
		return &stringValueContext{
			Context: ctx,
			key:     key,
			value:   boxString(value),
		}
	}
	return &forwardStringContext{
		Context: ctx,
		key:     key,
		value:   boxString(value),
		forward: node{persistent: n.persistent, stale: n.transient, cache: dedupedCachePtr(n.isPersistentDeduped())},
	}
}

type stringValueContext struct {
	context.Context
	key   string
	value interface{}
}

func (c *stringValueContext) Value(key interface{}) interface{} {
	if k, ok := key.(string); ok && k == c.key {
		return c.value
	}
	return c.Context.Value(key)
}

type forwardStringContext struct {
	context.Context
	key     string
	value   interface{}
	forward node
}

func (c *forwardStringContext) Value(key interface{}) interface{} {
	if key == ctxKey {
		return &c.forward
	}
	if k, ok := key.(string); ok && k == c.key {
		return c.value
	}
	return c.Context.Value(key)
}

// IsMetaInfoContextKey reports whether key is the context key used by
// withNode. Aggregate request contexts use it to resolve the cached node
// without walking the parent chain on every GetValue.
func IsMetaInfoContextKey(key any) bool {
	_, ok := key.(ctxKeyType)
	return ok
}

// NodeValue exposes the request-scoped metainfo node to the aggregate request
// context. The node type stays private: the value is only handed back through
// getNode, which type-asserts it.
func NodeValue(ctx context.Context) any {
	if n := getNode(ctx); n != nil {
		return n
	}
	return nil
}

// IsBackwardSendContextKey reports whether key is the context key used for
// the server's send-side backward metadata store.
func IsBackwardSendContextKey(key any) bool {
	return key == bwCtxKeySend
}

// BackwardSendValue exposes the send-side backward metadata store to the
// aggregate request context without exposing private store types.
func BackwardSendValue(ctx context.Context) any {
	if ctx == nil {
		return nil
	}
	if v := ctx.Value(bwCtxKeySend); v != nil {
		return v
	}
	return nil
}

// UnwrapFrameworkContext strips one metainfo server/forward context layer
// whose values are already snapshotted by an aggregate request context.
// forwardStringContext and stringValueContext are unwrapped only when their
// attached string key equals expectedForwardKey.
func UnwrapFrameworkContext(ctx context.Context, expectedForwardKey string) (context.Context, bool) {
	switch c := ctx.(type) {
	case *serverEntryContext:
		return c.Context, true
	case *forwardStringContext:
		if c.key == expectedForwardKey {
			return c.Context, true
		}
	case *stringValueContext:
		if c.key == expectedForwardKey {
			return c.Context, true
		}
	}
	return ctx, false
}
