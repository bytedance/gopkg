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
	"sync"
)

const backwardInlineSlots = 4

// bwInlineCtxValue backs inline backward value stores (WithBackwardValuesInline,
// WithBackwardValuesToSendInline, serverEntryContext, and backwardAttempt),
// keeping up to four entries inline before overflowing to kvs.
type bwInlineCtxValue struct {
	sync.RWMutex
	kvs map[string]string
	n   int
	ks  [backwardInlineSlots]string
	vs  [backwardInlineSlots]string
}

func hasBackwardStore(v any) bool {
	switch v.(type) {
	case *bwCtxValue, *bwInlineCtxValue:
		return true
	}
	return false
}

func (p *bwCtxValue) setLocked(k, v string) {
	if p.kvs == nil {
		p.kvs = make(map[string]string)
	}
	p.kvs[k] = v
}

func (p *bwCtxValue) reserveMapLocked(extra int) {
	if p.kvs != nil || extra <= 0 {
		return
	}
	// Leave headroom for 1-2 follow-up SetBackwardValue calls (e.g. RemoteAddr)
	// right after SetBackwardValues so the map does not immediately rehash.
	capHint := extra + 2
	if capHint < 8 {
		capHint = 8
	}
	p.kvs = make(map[string]string, capHint)
}

func (p *bwCtxValue) lenValues() int {
	p.RLock()
	n := len(p.kvs)
	p.RUnlock()
	return n
}

func (p *bwCtxValue) rangeValues(fn func(k, v string) bool) {
	p.RLock()
	defer p.RUnlock()
	for k, v := range p.kvs {
		if !fn(k, v) {
			return
		}
	}
}

func (p *bwCtxValue) lock()    { p.Lock() }
func (p *bwCtxValue) rlock()   { p.RLock() }
func (p *bwCtxValue) unlock()  { p.Unlock() }
func (p *bwCtxValue) runlock() { p.RUnlock() }

func (p *bwCtxValue) snapshotLocked() (n int, ks [backwardInlineSlots]string, vs [backwardInlineSlots]string, kvs map[string]string) {
	if cnt := len(p.kvs); cnt > 0 {
		kvs = make(map[string]string, cnt)
		for k, v := range p.kvs {
			kvs[k] = v
		}
	}
	return
}

func (p *bwInlineCtxValue) lock()    { p.Lock() }
func (p *bwInlineCtxValue) rlock()   { p.RLock() }
func (p *bwInlineCtxValue) unlock()  { p.Unlock() }
func (p *bwInlineCtxValue) runlock() { p.RUnlock() }

func (p *bwInlineCtxValue) snapshotLocked() (n int, ks [backwardInlineSlots]string, vs [backwardInlineSlots]string, kvs map[string]string) {
	n, ks, vs = p.n, p.ks, p.vs
	if cnt := len(p.kvs); cnt > 0 {
		kvs = make(map[string]string, cnt)
		for k, v := range p.kvs {
			kvs[k] = v
		}
	}
	return
}

func (p *bwInlineCtxValue) get(k string) (v string, ok bool) {
	p.RLock()
	for i := 0; i < p.n; i++ {
		if p.ks[i] == k {
			v, ok = p.vs[i], true
			p.RUnlock()
			return
		}
	}
	v, ok = p.kvs[k]
	p.RUnlock()
	return
}

func (p *bwInlineCtxValue) getAll() (m map[string]string) {
	p.RLock()
	cnt := p.n + len(p.kvs)
	if cnt > 0 {
		m = make(map[string]string, cnt)
		for i := 0; i < p.n; i++ {
			m[p.ks[i]] = p.vs[i]
		}
		for k, v := range p.kvs {
			m[k] = v
		}
	}
	p.RUnlock()
	return
}

func (p *bwInlineCtxValue) set(k, v string) {
	p.Lock()
	p.setLocked(k, v)
	p.Unlock()
}

func (p *bwInlineCtxValue) setLocked(k, v string) {
	for i := 0; i < p.n; i++ {
		if p.ks[i] == k {
			p.vs[i] = v
			return
		}
	}
	// Overflow-only forks start with n == 0 and a populated map; keep new
	// writes in kvs so they cannot shadow or duplicate existing map entries.
	// Note: len(p.kvs) == 0 still lets reserveMapLocked preallocate an empty
	// overflow map before filling the 4 inline slots.
	if p.n < backwardInlineSlots && (p.n > 0 || len(p.kvs) == 0) {
		p.ks[p.n], p.vs[p.n] = k, v
		p.n++
		return
	}
	if p.kvs == nil {
		p.kvs = make(map[string]string, 8)
	}
	p.kvs[k] = v
}

func (p *bwInlineCtxValue) reserveMapLocked(extra int) {
	if p.kvs != nil {
		return
	}
	spill := p.n + extra - backwardInlineSlots
	if spill <= 0 {
		return
	}
	// Leave headroom for 1-2 follow-up SetBackwardValue calls (e.g. RemoteAddr)
	// right after SetBackwardValues so the map does not immediately rehash.
	capHint := spill + 2
	if capHint < 8 {
		capHint = 8
	}
	p.kvs = make(map[string]string, capHint)
}

func (p *bwInlineCtxValue) setMany(kvs []string) {
	p.Lock()
	p.reserveMapLocked(len(kvs) / 2)
	for i := 0; i < len(kvs); i += 2 {
		p.setLocked(kvs[i], kvs[i+1])
	}
	p.Unlock()
}

func (p *bwInlineCtxValue) setMap(kvs map[string]string) {
	p.Lock()
	p.reserveMapLocked(len(kvs))
	for k, v := range kvs {
		p.setLocked(k, v)
	}
	p.Unlock()
}

func (p *bwInlineCtxValue) lenValues() int {
	p.RLock()
	n := p.n + len(p.kvs)
	p.RUnlock()
	return n
}

func (p *bwInlineCtxValue) rangeValues(fn func(k, v string) bool) {
	p.RLock()
	defer p.RUnlock()
	for i := 0; i < p.n; i++ {
		if !fn(p.ks[i], p.vs[i]) {
			return
		}
	}
	for k, v := range p.kvs {
		if !fn(k, v) {
			return
		}
	}
}

// WithBackwardValuesInline returns a new context whose receiver keeps up to
// four values inline. Callers that fork an attempt per RPC on the Proxyless
// path use it to avoid map copies; general callers should use
// WithBackwardValues, which stays compact.
func WithBackwardValuesInline(ctx context.Context) context.Context {
	if hasBackwardStore(ctx.Value(bwCtxKeyRecv)) {
		return ctx
	}
	return context.WithValue(ctx, bwCtxKeyRecv, &bwInlineCtxValue{})
}

// WithBackwardValuesToSendInline returns a new context whose send-side store
// keeps up to four values inline so Proxyless servers avoid map allocations
// for the common small-metadata case.
func WithBackwardValuesToSendInline(ctx context.Context) context.Context {
	if hasBackwardStore(ctx.Value(bwCtxKeySend)) {
		return ctx
	}
	return context.WithValue(ctx, bwCtxKeySend, &bwInlineCtxValue{})
}

// HasBackwardValues reports whether the context has a backward-values
// receiver. It performs no allocation and is safe on a nil-free context.
func HasBackwardValues(ctx context.Context) bool {
	return hasBackwardStore(ctx.Value(bwCtxKeyRecv))
}

// HasBackwardValuesToSend reports whether the context carries the send-side
// backward value store. Callers use it to skip formatting values that would be
// discarded by SendBackwardValue. It performs no allocation.
func HasBackwardValuesToSend(ctx context.Context) bool {
	return hasBackwardStore(ctx.Value(bwCtxKeySend))
}

// SendBackwardValueIfEnabled looks up the send-side store once and calls fn
// only when the store exists. Callers use it to skip value formatting (for
// example clock reads and decimal conversions) when no backward values can be
// sent.
func SendBackwardValueIfEnabled(ctx context.Context, key string, fn func() string) (ok bool) {
	switch p := ctx.Value(bwCtxKeySend).(type) {
	case *bwCtxValue:
		p.set(key, fn())
		return true
	case *bwInlineCtxValue:
		p.set(key, fn())
		return true
	}
	return
}

// BackwardValuesToSendSnapshot exposes the send-side values for iteration
// without copying them into a map. Range holds the value lock for the duration
// of the callback; callbacks must not call back into this value.
type BackwardValuesToSendSnapshot struct {
	p any
}

// RangeBackwardValuesToSend iterates the send-side backward values without
// allocating a snapshot. It returns false when the context has no send-side
// store. The callback holds the value lock and must not call back into this
// value.
func RangeBackwardValuesToSend(ctx context.Context, fn func(k, v string) bool) bool {
	switch p := ctx.Value(bwCtxKeySend).(type) {
	case *bwCtxValue:
		p.rangeValues(fn)
		return true
	case *bwInlineCtxValue:
		p.rangeValues(fn)
		return true
	}
	return false
}

// SnapshotBackwardValuesToSend returns a snapshot handle, or nil when the
// context was not created with WithBackwardValuesToSend.
func SnapshotBackwardValuesToSend(ctx context.Context) *BackwardValuesToSendSnapshot {
	switch p := ctx.Value(bwCtxKeySend).(type) {
	case *bwCtxValue:
		return &BackwardValuesToSendSnapshot{p: p}
	case *bwInlineCtxValue:
		return &BackwardValuesToSendSnapshot{p: p}
	}
	return nil
}

// Len reports the number of values in the snapshot.
func (s *BackwardValuesToSendSnapshot) Len() int {
	if s == nil || s.p == nil {
		return 0
	}
	switch p := s.p.(type) {
	case *bwCtxValue:
		return p.lenValues()
	case *bwInlineCtxValue:
		return p.lenValues()
	}
	return 0
}

// Range calls fn for each key-value pair until fn returns false.
func (s *BackwardValuesToSendSnapshot) Range(fn func(k, v string) bool) {
	if s == nil || s.p == nil {
		return
	}
	switch p := s.p.(type) {
	case *bwCtxValue:
		p.rangeValues(fn)
	case *bwInlineCtxValue:
		p.rangeValues(fn)
	}
}
