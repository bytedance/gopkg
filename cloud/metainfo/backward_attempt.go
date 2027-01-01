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

import "context"

// backwardAttempt owns a private receiver. bwInlineCtxValue.setLocked only
// appends keys, so the inline entries keep their indices throughout the attempt.
type bwParent struct {
	plain  *bwCtxValue
	inline *bwInlineCtxValue
}

func (p *bwParent) lock() {
	switch {
	case p.plain != nil:
		p.plain.lock()
	case p.inline != nil:
		p.inline.lock()
	}
}

func (p *bwParent) unlock() {
	switch {
	case p.plain != nil:
		p.plain.unlock()
	case p.inline != nil:
		p.inline.unlock()
	}
}

func (p *bwParent) rlock() {
	switch {
	case p.plain != nil:
		p.plain.rlock()
	case p.inline != nil:
		p.inline.rlock()
	}
}

func (p *bwParent) runlock() {
	switch {
	case p.plain != nil:
		p.plain.runlock()
	case p.inline != nil:
		p.inline.runlock()
	}
}

func (p *bwParent) setLocked(k, v string) {
	switch {
	case p.plain != nil:
		p.plain.setLocked(k, v)
	case p.inline != nil:
		p.inline.setLocked(k, v)
	}
}

func (p *bwParent) reserveMapLocked(extra int) {
	switch {
	case p.plain != nil:
		p.plain.reserveMapLocked(extra)
	case p.inline != nil:
		p.inline.reserveMapLocked(extra)
	}
}

func (p *bwParent) snapshotLocked() (n int, ks [backwardInlineSlots]string, vs [backwardInlineSlots]string, kvs map[string]string) {
	switch {
	case p.plain != nil:
		return p.plain.snapshotLocked()
	case p.inline != nil:
		return p.inline.snapshotLocked()
	}
	return
}

type backwardAttempt struct {
	context.Context
	parent    bwParent
	recv      bwInlineCtxValue
	initialN  int
	initial   [backwardInlineSlots]string
	overflow  map[string]string
	published bool
}

// ForkBackwardValues snapshots the receiver for a single RPC attempt. It
// returns ctx unchanged if backward values have not been enabled. Only the
// receive key is shadowed, so send-side metadata and cancellation are shared.
func ForkBackwardValues(ctx context.Context) context.Context {
	var parent bwParent
	switch p := ctx.Value(bwCtxKeyRecv).(type) {
	case *bwCtxValue:
		parent.plain = p
	case *bwInlineCtxValue:
		parent.inline = p
	default:
		return ctx
	}
	a := &backwardAttempt{Context: ctx, parent: parent}
	parent.rlock()
	n, ks, vs, kvs := parent.snapshotLocked()
	parent.runlock()
	if n != 0 {
		a.initialN, a.initial = n, vs
		a.recv.n, a.recv.ks, a.recv.vs = n, ks, vs
	}
	if len(kvs) != 0 {
		a.overflow = kvs
		a.recv.kvs = make(map[string]string, len(kvs))
		for k, v := range kvs {
			a.recv.kvs[k] = v
		}
	}
	return a
}

func (a *backwardAttempt) Value(key any) any {
	if key == bwCtxKeyRecv {
		return &a.recv
	}
	return a.Context.Value(key)
}

// PublishBackwardValues merges changes from the exact context returned by
// ForkBackwardValues. Call once for the winning attempt only. Late writes stay
// private and unchanged entries cannot overwrite concurrent parent updates.
func PublishBackwardValues(ctx context.Context) {
	a, ok := ctx.(*backwardAttempt)
	if !ok {
		return
	}
	child := &a.recv
	child.Lock()
	defer child.Unlock()
	if a.published {
		return
	}
	a.published = true
	if child.n == 0 && len(child.kvs) == 0 {
		return
	}
	// Nested attempts always acquire locks from child to parent. No
	// application code runs while either receiver is locked.
	parent := &a.parent
	parent.lock()
	defer parent.unlock()
	if a.initialN == 0 && len(a.overflow) == 0 {
		if parent.inline != nil && parent.inline.n == 0 && len(parent.inline.kvs) == 0 {
			parent.inline.n, parent.inline.ks, parent.inline.vs = child.n, child.ks, child.vs
			parent.inline.kvs = child.kvs
			child.n = 0
			child.kvs = nil
			return
		}
		if parent.plain != nil && len(parent.plain.kvs) == 0 {
			if child.kvs != nil {
				parent.plain.kvs = child.kvs
				child.kvs = nil
			} else if parent.plain.kvs == nil {
				parent.plain.reserveMapLocked(child.n)
			}
			for i := 0; i < child.n; i++ {
				parent.plain.kvs[child.ks[i]] = child.vs[i]
			}
			child.n = 0
			return
		}
	}
	if len(child.kvs) > 0 {
		parent.reserveMapLocked(child.n + len(child.kvs))
	}
	for i := 0; i < child.n; i++ {
		if i >= a.initialN || a.initial[i] != child.vs[i] {
			parent.setLocked(child.ks[i], child.vs[i])
		}
	}
	for k, v := range child.kvs {
		if old, ok := a.overflow[k]; !ok || old != v {
			parent.setLocked(k, v)
		}
	}
}
