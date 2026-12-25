package metainfo

import (
	"context"
	"sync"
	"sync/atomic"
	"unsafe"
)

// nodeCache is the request-scoped forward-snapshot cache. One node is shared
// by every RPC of an HTTP request; the snapshot and the unmodified forward
// JSON are built once and reused.
type nodeCache struct {
	snap unsafe.Pointer // *ForwardMetaSnapshot

	mu       sync.Mutex
	mapCache map[string]string

	jsonStr string
	jsonErr error
	jsonSet bool

	anyCache any
	anySet   bool
}

func (n *node) loadCache() *nodeCache {
	return (*nodeCache)(atomic.LoadPointer(&n.cache))
}

func (n *node) getOrInitCache() *nodeCache {
	if c := n.loadCache(); c != nil {
		return c
	}
	c := &nodeCache{}
	if atomic.CompareAndSwapPointer(&n.cache, nil, unsafe.Pointer(c)) {
		return c
	}
	return n.loadCache()
}

func (c *nodeCache) loadSnap() *ForwardMetaSnapshot {
	return (*ForwardMetaSnapshot)(atomic.LoadPointer(&c.snap))
}

func (c *nodeCache) casSnap(snap *ForwardMetaSnapshot) *ForwardMetaSnapshot {
	if atomic.CompareAndSwapPointer(&c.snap, nil, unsafe.Pointer(snap)) {
		return snap
	}
	return c.loadSnap()
}

// ForwardMetaSnapshot is the immutable, deduped forward view of one metainfo
// node. It is request/attempt scoped and must not be shared across requests.
type ForwardMetaSnapshot struct {
	source  *node
	entries []Entry
}

// SnapshotForward returns a forward snapshot of the metainfo in ctx. The
// snapshot is cached on the metainfo node, so every RPC of the same HTTP
// request reuses one snapshot instead of rebuilding the entries and the map.
// Any WithValue/WithPersistentValue produces a new node and therefore a new
// snapshot. Entries carry the same prefixed keys as SaveMetaInfoToMap and are
// deduped last-wins.
func SnapshotForward(ctx context.Context) (context.Context, *ForwardMetaSnapshot) {
	if ctx == nil {
		return ctx, nil
	}
	n := getNode(ctx)
	if n == nil {
		return ctx, nil
	}
	if c := n.loadCache(); c != nil {
		if snap := c.loadSnap(); snap != nil {
			return ctx, snap
		}
	}
	fwd := n.transferForward()
	entries := make([]Entry, 0, len(fwd.stale)+len(fwd.transient)+len(fwd.persistent))
	seen := make(map[string]int, cap(entries))
	add := func(k, v string, cat uint8) {
		if idx, ok := seen[k]; ok {
			entries[idx] = Entry{Key: k, Value: v, Category: cat}
			return
		}
		seen[k] = len(entries)
		entries = append(entries, Entry{Key: k, Value: v, Category: cat})
	}
	for _, kv := range fwd.stale {
		add(PrefixTransient+kv.key, kv.val, CategoryTransient)
	}
	for _, kv := range fwd.transient {
		add(PrefixTransient+kv.key, kv.val, CategoryTransient)
	}
	for _, kv := range fwd.persistent {
		add(PrefixPersistent+kv.key, kv.val, CategoryPersistent)
	}
	snap := &ForwardMetaSnapshot{source: n, entries: entries}
	c := n.getOrInitCache()
	snap = c.casSnap(snap)
	return ctx, snap
}

// Entries returns the prefixed, deduped forward entries. The slice is owned by
// the snapshot and must not be modified.
func (s *ForwardMetaSnapshot) Entries() []Entry {
	if s == nil {
		return nil
	}
	return s.entries
}

// Len returns the number of deduped forward entries.
func (s *ForwardMetaSnapshot) Len() int {
	if s == nil {
		return 0
	}
	return len(s.entries)
}

// Map returns a fresh prefixed map for consumers that need a mutable map. The
// snapshot itself stays immutable.
func (s *ForwardMetaSnapshot) Map() map[string]string {
	if s == nil || len(s.entries) == 0 {
		return nil
	}
	m := make(map[string]string, len(s.entries))
	for _, e := range s.entries {
		m[e.Key] = e.Value
	}
	return m
}

// CachedMap returns the read-only prefixed map of the request-scoped node.
// Callers must not modify the returned map.
func (s *ForwardMetaSnapshot) CachedMap() map[string]string {
	if s == nil {
		return nil
	}
	if s.source == nil {
		return s.Map()
	}
	c := s.source.loadCache()
	if c == nil {
		return s.Map()
	}
	c.mu.Lock()
	if c.mapCache == nil && len(s.entries) > 0 {
		m := make(map[string]string, len(s.entries))
		for _, e := range s.entries {
			m[e.Key] = e.Value
		}
		c.mapCache = m
	}
	m := c.mapCache
	c.mu.Unlock()
	return m
}

// CachedJSON caches only the immutable forward snapshot. A nonempty overlay
// belongs to the individual RPC and may change between calls.
func (s *ForwardMetaSnapshot) CachedJSON(uem map[string]string, build func(map[string]string) (string, error)) (string, error) {
	return s.cachedJSON(uem, build, false)
}

// CachedJSONReadOnly is CachedJSON for a build callback that only reads the
// map. When uem is empty it serializes the cached map in place instead of
// copying it; build must not mutate the map.
func (s *ForwardMetaSnapshot) CachedJSONReadOnly(uem map[string]string, build func(map[string]string) (string, error)) (string, error) {
	return s.cachedJSON(uem, build, true)
}

func (s *ForwardMetaSnapshot) cachedJSON(uem map[string]string, build func(map[string]string) (string, error), readOnly bool) (string, error) {
	if len(uem) != 0 {
		m := s.Map()
		if m == nil {
			m = make(map[string]string, len(uem))
		}
		for k, v := range uem {
			m[k] = v
		}
		return build(m)
	}
	if s == nil || len(s.entries) == 0 {
		return "", nil
	}
	if s.source == nil {
		return build(s.Map())
	}
	c := s.source.loadCache()
	if c == nil {
		return build(s.Map())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.jsonSet {
		var m map[string]string
		if readOnly {
			if c.mapCache == nil {
				c.mapCache = s.Map()
			}
			m = c.mapCache
		} else {
			m = s.Map()
		}
		c.jsonStr, c.jsonErr = build(m)
		c.jsonSet = true
	}
	return c.jsonStr, c.jsonErr
}

// CachedAny returns a request-scoped value built by build, caching it on the
// node so every RPC of the same HTTP request reuses one instance. The caller
// owns the type of the value; the cache only stores it.
func (s *ForwardMetaSnapshot) CachedAny(build func() any) any {
	if s == nil || s.source == nil {
		return build()
	}
	c := s.source.loadCache()
	if c == nil {
		return build()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.anySet {
		c.anyCache = build()
		c.anySet = true
	}
	return c.anyCache
}
