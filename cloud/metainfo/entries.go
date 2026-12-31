// Copyright 2021 ByteDance Inc.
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
)

// Entry is one classified metainfo pair. Key is already stripped of the
// category prefix. The caller must guarantee that (Category, Key) does not
// repeat; the shared TTHeader block coalesces duplicate keys during decode.
type Entry struct {
	Key      string
	Value    string
	Category uint8
}

const (
	CategoryPersistent uint8 = iota
	CategoryTransient
	CategoryStale
)

// SetMetaInfoFromEntries builds the node from classified entries in one pass.
// It skips the prefix classification and duplicate scan of the pair path while
// preserving the same category layout and merge semantics. Keys and values are
// owned by the caller and must stay valid for the node's lifetime.
func SetMetaInfoFromEntries(ctx context.Context, entries []Entry) context.Context {
	if ctx == nil || len(entries) == 0 {
		return ctx
	}
	if nd := getNode(ctx); nd != nil && nd.size() > 0 {
		mapSize := len(entries)
		persistent := newKVStore(mapSize)
		transient := newKVStore(mapSize)
		stale := newKVStore(mapSize)
		sliceToMap(nd.persistent, persistent)
		sliceToMap(nd.transient, transient)
		sliceToMap(nd.stale, stale)
		for _, e := range entries {
			if len(e.Key) == 0 || len(e.Value) == 0 {
				continue
			}
			switch e.Category {
			case CategoryTransient:
				transient[e.Key] = e.Value
			case CategoryStale:
				stale[e.Key] = e.Value
			default:
				persistent[e.Key] = e.Value
			}
		}
		res := ctx
		if persistent.size()+transient.size()+stale.size() > 0 {
			res = withNode(ctx, newNodeFromMaps(persistent, transient, stale))
		}
		persistent.recycle()
		transient.recycle()
		stale.recycle()
		return res
	}
	nd := new(node)
	if !fillEntryNode(nd, entries) {
		return ctx
	}
	return withNode(ctx, nd)
}

// SetServerMetaInfoFromEntries publishes the incoming forward metadata and
// its outgoing backward collector at the same server ReadMeta boundary.
func SetServerMetaInfoFromEntries(ctx context.Context, entries []Entry) context.Context {
	if ctx == nil {
		return nil
	}
	if old := getNode(ctx); len(entries) == 0 || (old != nil && old.size() > 0) {
		return WithBackwardValuesToSend(SetMetaInfoFromEntries(ctx, entries))
	}
	if hasBackwardStore(ctx.Value(bwCtxKeySend)) {
		return SetMetaInfoFromEntries(ctx, entries)
	}
	r := &serverEntryContext{Context: ctx}
	if !fillEntryNode(&r.forward, entries) {
		return WithBackwardValuesToSend(ctx)
	}
	return r
}

// ServerMetaSink writes classified metainfo entries straight into the
// preallocated server entry node. It is returned by value from
// PrepareServerMeta and is only valid for that request.
type ServerMetaSink struct {
	kvs    []kv
	np, nt int
	node   *node
}

// MarkPersistentDeduped marks the server entry node's persistent slice as
// already deduplicated so SnapshotForward can skip hashing and key prefixing
// when no transient entries are present.
func (w *ServerMetaSink) MarkPersistentDeduped() {
	if w == nil || w.node == nil || w.np == 0 {
		return
	}
	w.node.markPersistentDeduped()
}

func (w *ServerMetaSink) SetPersistent(i int, key, val string) {
	w.kvs[:w.np][i] = kv{key: key, val: val}
}

func (w *ServerMetaSink) SetTransient(i int, key, val string) {
	w.kvs[w.np : w.np+w.nt][i] = kv{key: key, val: val}
}

func (w *ServerMetaSink) SetStale(i int, key, val string) {
	w.kvs[w.np+w.nt:][i] = kv{key: key, val: val}
}

// PrepareServerMeta preallocates the server entry node and returns a sink that
// writes each classified key/value into its final position. It reports false on
// the rare paths that need the generic merge semantics (an existing non-empty
// node, an existing backward store, or an empty request); callers then fall
// back to SetServerMetaInfoFromEntries.
func PrepareServerMeta(ctx context.Context, np, nt, ns int) (context.Context, ServerMetaSink, bool) {
	if ctx == nil || np < 0 || nt < 0 || ns < 0 {
		return nil, ServerMetaSink{}, false
	}
	total := np + nt + ns
	if total <= 0 || total < np || total < nt || total < ns {
		return nil, ServerMetaSink{}, false
	}
	if old := getNode(ctx); old != nil && old.size() > 0 {
		return nil, ServerMetaSink{}, false
	}
	if hasBackwardStore(ctx.Value(bwCtxKeySend)) {
		return nil, ServerMetaSink{}, false
	}
	var r *serverEntryContext
	var kvs []kv
	switch {
	case total <= 8:
		b := new(serverEntryBox8)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 16:
		b := new(serverEntryBox16)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 24:
		b := new(serverEntryBox24)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 32:
		b := new(serverEntryBox32)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 40:
		b := new(serverEntryBox40)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 48:
		b := new(serverEntryBox48)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 56:
		b := new(serverEntryBox56)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 64:
		b := new(serverEntryBox64)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 76:
		b := new(serverEntryBox76)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 88:
		b := new(serverEntryBox88)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 100:
		b := new(serverEntryBox100)
		r = &b.ctx
		kvs = b.kvs[:total]
	default:
		kvs = make([]kv, total)
		r = new(serverEntryContext)
	}
	r.Context = ctx
	r.forward.persistent = kvs[:np:np]
	r.forward.transient = kvs[np : np+nt : np+nt]
	r.forward.stale = kvs[np+nt : total : total]
	return r, ServerMetaSink{kvs: kvs, np: np, nt: nt, node: &r.forward}, true
}

type serverEntryContext struct {
	context.Context
	forward  node
	backward bwInlineCtxValue
}

// Inline-backed storage boxes keep PrepareServerMeta requests up to 100 entries
// to a single heap allocation while aligning each box with a Go size class.
type (
	serverEntryBox8 struct {
		ctx serverEntryContext
		kvs [8]kv
	}
	serverEntryBox16 struct {
		ctx serverEntryContext
		kvs [16]kv
	}
	serverEntryBox24 struct {
		ctx serverEntryContext
		kvs [24]kv
	}
	serverEntryBox32 struct {
		ctx serverEntryContext
		kvs [32]kv
	}
	serverEntryBox40 struct {
		ctx serverEntryContext
		kvs [40]kv
	}
	serverEntryBox48 struct {
		ctx serverEntryContext
		kvs [48]kv
	}
	serverEntryBox56 struct {
		ctx serverEntryContext
		kvs [56]kv
	}
	serverEntryBox64 struct {
		ctx serverEntryContext
		kvs [64]kv
	}
	serverEntryBox76 struct {
		ctx serverEntryContext
		kvs [76]kv
	}
	serverEntryBox88 struct {
		ctx serverEntryContext
		kvs [88]kv
	}
	serverEntryBox100 struct {
		ctx serverEntryContext
		kvs [100]kv
	}
)

func (c *serverEntryContext) Value(key interface{}) interface{} {
	switch key {
	case ctxKey:
		return &c.forward
	case bwCtxKeySend:
		return &c.backward
	default:
		return c.Context.Value(key)
	}
}

func fillEntryNode(nd *node, entries []Entry) bool {
	if len(entries) > 0 && len(entries) <= 128 {
		return fillBoundedEntryNode(nd, entries)
	}
	return fillUnboundedEntryNode(nd, entries)
}

func fillUnboundedEntryNode(nd *node, entries []Entry) bool {
	var np, nt, ns int
	for i := range entries {
		e := &entries[i]
		if len(e.Key) == 0 || len(e.Value) == 0 {
			continue
		}
		switch e.Category {
		case CategoryTransient:
			nt++
		case CategoryStale:
			ns++
		default:
			np++
		}
	}
	if np+nt+ns == 0 {
		return false
	}
	buf := make([]kv, np+nt+ns)
	p := buf[:np:np]
	t := buf[np : np+nt : np+nt]
	s := buf[np+nt:]
	*nd = node{persistent: p, transient: t, stale: s}
	pi, ti, si := 0, 0, 0
	for i := range entries {
		e := &entries[i]
		if len(e.Key) == 0 || len(e.Value) == 0 {
			continue
		}
		switch e.Category {
		case CategoryTransient:
			t[ti] = kv{key: e.Key, val: e.Value}
			ti++
		case CategoryStale:
			s[si] = kv{key: e.Key, val: e.Value}
			si++
		default:
			p[pi] = kv{key: e.Key, val: e.Value}
			pi++
		}
	}
	return true
}

// Write persistent fields straight to their final positions. The other two
// categories store only indices until the partition boundaries are known.
// Preserve input order within each category, including empty/unknown handling.
func fillBoundedEntryNode(nd *node, entries []Entry) bool {
	var pending [128]uint8
	var buf []kv
	var np, nt, ns int
	for i := range entries {
		e := &entries[i]
		if e.Key == "" || e.Value == "" {
			continue
		}
		if buf == nil {
			buf = make([]kv, len(entries))
		}
		switch e.Category {
		case CategoryTransient:
			pending[nt] = uint8(i)
			nt++
		case CategoryStale:
			ns++
			pending[len(pending)-ns] = uint8(i)
		default:
			buf[np] = kv{e.Key, e.Value}
			np++
		}
	}
	if buf == nil {
		return false
	}
	nd.persistent = buf[:np:np]
	nd.transient = buf[np : np+nt : np+nt]
	nd.stale = buf[np+nt : np+nt+ns : np+nt+ns]
	for i := range nd.transient {
		e := &entries[pending[i]]
		nd.transient[i] = kv{e.Key, e.Value}
	}
	for i := range nd.stale {
		e := &entries[pending[len(pending)-1-i]]
		nd.stale[i] = kv{e.Key, e.Value}
	}
	return true
}
