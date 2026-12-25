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
		m := make(map[string]string, len(entries))
		for _, e := range entries {
			switch e.Category {
			case CategoryTransient:
				m[PrefixTransient+e.Key] = e.Value
			case CategoryStale:
				m[PrefixTransientUpstream+e.Key] = e.Value
			default:
				m[PrefixPersistent+e.Key] = e.Value
			}
		}
		return SetMetaInfoFromMap(ctx, m)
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
	if old := getNode(ctx); ctx == nil || len(entries) == 0 || (old != nil && old.size() > 0) {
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
	p, t, s []kv
}

func (w *ServerMetaSink) SetPersistent(i int, key, val string) {
	w.p[i] = kv{key: key, val: val}
}

func (w *ServerMetaSink) SetTransient(i int, key, val string) {
	w.t[i] = kv{key: key, val: val}
}

func (w *ServerMetaSink) SetStale(i int, key, val string) {
	w.s[i] = kv{key: key, val: val}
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
	case total <= 7:
		b := new(serverEntryBox7)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 15:
		b := new(serverEntryBox15)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 23:
		b := new(serverEntryBox23)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 31:
		b := new(serverEntryBox31)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 39:
		b := new(serverEntryBox39)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 47:
		b := new(serverEntryBox47)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 55:
		b := new(serverEntryBox55)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 63:
		b := new(serverEntryBox63)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 75:
		b := new(serverEntryBox75)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 87:
		b := new(serverEntryBox87)
		r = &b.ctx
		kvs = b.kvs[:total]
	case total <= 99:
		b := new(serverEntryBox99)
		r = &b.ctx
		kvs = b.kvs[:total]
	default:
		kvs = make([]kv, total)
		r = new(serverEntryContext)
	}
	p := kvs[:np:np]
	t := kvs[np : np+nt : np+nt]
	s := kvs[np+nt : total : total]
	r.Context = ctx
	r.forward = node{persistent: p, transient: t, stale: s}
	return r, ServerMetaSink{p: p, t: t, s: s}, true
}

type serverEntryContext struct {
	context.Context
	forward  node
	backward bwInlineCtxValue
}

// Inline-backed storage boxes keep PrepareServerMeta requests up to 99 entries
// to a single heap allocation while aligning each box with a Go size class.
type (
	serverEntryBox7 struct {
		ctx serverEntryContext
		kvs [7]kv
	}
	serverEntryBox15 struct {
		ctx serverEntryContext
		kvs [15]kv
	}
	serverEntryBox23 struct {
		ctx serverEntryContext
		kvs [23]kv
	}
	serverEntryBox31 struct {
		ctx serverEntryContext
		kvs [31]kv
	}
	serverEntryBox39 struct {
		ctx serverEntryContext
		kvs [39]kv
	}
	serverEntryBox47 struct {
		ctx serverEntryContext
		kvs [47]kv
	}
	serverEntryBox55 struct {
		ctx serverEntryContext
		kvs [55]kv
	}
	serverEntryBox63 struct {
		ctx serverEntryContext
		kvs [63]kv
	}
	serverEntryBox75 struct {
		ctx serverEntryContext
		kvs [75]kv
	}
	serverEntryBox87 struct {
		ctx serverEntryContext
		kvs [87]kv
	}
	serverEntryBox99 struct {
		ctx serverEntryContext
		kvs [99]kv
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
