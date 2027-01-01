package metainfo

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

const (
	cacheFlagMapSet  uint32 = 1 << 0
	cacheFlagJSONSet uint32 = 1 << 1
	cacheFlagAnySet  uint32 = 1 << 2
)

// nodeCache is the request-scoped forward-snapshot cache. One node is shared
// by every RPC of an HTTP request; the snapshot and the unmodified forward
// JSON are built once and reused. Pointer-bearing fields are packed first to
// keep GC ptrdata at 128 B within the 160 B size class.
type nodeCache struct {
	snap     unsafe.Pointer // *ForwardMetaSnapshot (points to &snapVal)
	snapVal  ForwardMetaSnapshot
	mapCache map[string]string
	jsonStr  string
	jsonErr  error
	anyCache any

	mapMu             sync.Mutex
	jsonMu            sync.Mutex
	anyMu             sync.Mutex
	flags             uint32
	persistentDeduped bool
}

func (c *nodeCache) setFlag(bit uint32) {
	for {
		old := atomic.LoadUint32(&c.flags)
		if old&bit != 0 || atomic.CompareAndSwapUint32(&c.flags, old, old|bit) {
			return
		}
	}
}

var dedupedNodeSentinel = &nodeCache{persistentDeduped: true}

func (n *node) loadCacheRaw() unsafe.Pointer {
	return atomic.LoadPointer(&n.cache)
}

func (n *node) loadCache() *nodeCache {
	p := atomic.LoadPointer(&n.cache)
	if p == nil || p == unsafe.Pointer(dedupedNodeSentinel) {
		return nil
	}
	return (*nodeCache)(p)
}

func (n *node) isPersistentDeduped() bool {
	p := atomic.LoadPointer(&n.cache)
	return p != nil && (*nodeCache)(p).persistentDeduped
}

func (n *node) markPersistentDeduped() {
	atomic.CompareAndSwapPointer(&n.cache, nil, unsafe.Pointer(dedupedNodeSentinel))
}

func (n *node) installCache(c *nodeCache) *ForwardMetaSnapshot {
	for {
		cur := n.loadCacheRaw()
		if cur == nil || cur == unsafe.Pointer(dedupedNodeSentinel) {
			if cur == unsafe.Pointer(dedupedNodeSentinel) {
				c.persistentDeduped = true
			}
			if atomic.CompareAndSwapPointer(&n.cache, cur, unsafe.Pointer(c)) {
				return &c.snapVal
			}
			continue
		}
		existing := (*nodeCache)(cur)
		if snap := existing.loadSnap(); snap != nil {
			return snap
		}
		if len(c.snapVal.rawPersistent) > 0 && c.snapVal.entries == nil {
			return existing.casRawSnap(c.snapVal.rawPersistent, n)
		}
		return existing.casSnap(c.snapVal.entries, n)
	}
}

func (c *nodeCache) loadSnap() *ForwardMetaSnapshot {
	return (*ForwardMetaSnapshot)(atomic.LoadPointer(&c.snap))
}

func (c *nodeCache) casSnap(entries []Entry, source *node) *ForwardMetaSnapshot {
	snap := &ForwardMetaSnapshot{source: source, entries: entries}
	if atomic.CompareAndSwapPointer(&c.snap, nil, unsafe.Pointer(snap)) {
		return snap
	}
	return c.loadSnap()
}

func (c *nodeCache) casRawSnap(raw []ForwardRawKV, source *node) *ForwardMetaSnapshot {
	snap := &ForwardMetaSnapshot{source: source, rawPersistent: raw}
	if atomic.CompareAndSwapPointer(&c.snap, nil, unsafe.Pointer(snap)) {
		return snap
	}
	return c.loadSnap()
}

// ForwardMetaSnapshot is the immutable, deduped forward view of one metainfo
// node. It is request/attempt scoped and must not be shared across requests.
type ForwardMetaSnapshot struct {
	source        *node
	entries       []Entry
	rawPersistent []ForwardRawKV
	lazyEntries   unsafe.Pointer // *[]Entry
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
	rawCache := n.loadCacheRaw()
	deduped := false
	if rawCache != nil {
		c := (*nodeCache)(rawCache)
		if rawCache != unsafe.Pointer(dedupedNodeSentinel) {
			if snap := c.loadSnap(); snap != nil {
				return ctx, snap
			}
		}
		deduped = c.persistentDeduped
	}
	if deduped && len(n.transient) == 0 && len(n.persistent) > 0 {
		raw := asForwardRawKV(n.persistent)
		c := &nodeCache{
			persistentDeduped: true,
			snapVal:           ForwardMetaSnapshot{source: n, rawPersistent: raw},
		}
		c.snap = unsafe.Pointer(&c.snapVal)
		return ctx, n.installCache(c)
	}
	// transferForward maps n.transient -> stale, clears transient, keeps persistent.
	total := len(n.transient) + len(n.persistent)
	var entries []Entry
	if total > 0 {
		entries = make([]Entry, 0, total)
		var keyBytes int
		if total <= 128 {
			var ht [256]uint8
			const mask = 255
			add := func(rawKey, v string, cat uint8, pfxLen int) {
				slot := (uint32(pairHash(rawKey)) ^ uint32(cat)*0x9e3779b1) & mask
				for ht[slot] != 0 {
					idx := int(ht[slot]) - 1
					if entries[idx].Category == cat && entries[idx].Key == rawKey {
						entries[idx].Value = v
						return
					}
					slot = (slot + 1) & mask
				}
				ht[slot] = uint8(len(entries) + 1)
				entries = append(entries, Entry{Key: rawKey, Value: v, Category: cat})
				keyBytes += pfxLen + len(rawKey)
			}
			for _, kv := range n.transient {
				add(kv.key, kv.val, CategoryTransient, len(PrefixTransient))
			}
			for _, kv := range n.persistent {
				add(kv.key, kv.val, CategoryPersistent, len(PrefixPersistent))
			}
		} else {
			type rawKeyCat struct {
				cat uint8
				key string
			}
			seen := make(map[rawKeyCat]int, total)
			add := func(rawKey, v string, cat uint8, pfxLen int) {
				mapKey := rawKeyCat{cat: cat, key: rawKey}
				if idx, ok := seen[mapKey]; ok {
					entries[idx].Value = v
					return
				}
				seen[mapKey] = len(entries)
				entries = append(entries, Entry{Key: rawKey, Value: v, Category: cat})
				keyBytes += pfxLen + len(rawKey)
			}
			for _, kv := range n.transient {
				add(kv.key, kv.val, CategoryTransient, len(PrefixTransient))
			}
			for _, kv := range n.persistent {
				add(kv.key, kv.val, CategoryPersistent, len(PrefixPersistent))
			}
		}
		var sb strings.Builder
		sb.Grow(keyBytes)
		for i := range entries {
			if entries[i].Category == CategoryTransient {
				sb.WriteString(PrefixTransient)
			} else {
				sb.WriteString(PrefixPersistent)
			}
			sb.WriteString(entries[i].Key)
		}
		all := sb.String()
		off := 0
		for i := range entries {
			plen := len(entries[i].Key)
			if entries[i].Category == CategoryTransient {
				plen += len(PrefixTransient)
			} else {
				plen += len(PrefixPersistent)
			}
			entries[i].Key = all[off : off+plen]
			off += plen
		}
	}
	if c := n.loadCache(); c != nil {
		if snap := c.loadSnap(); snap != nil {
			return ctx, snap
		}
	}
	c := &nodeCache{
		persistentDeduped: deduped,
		snapVal:           ForwardMetaSnapshot{source: n, entries: entries},
	}
	c.snap = unsafe.Pointer(&c.snapVal)
	return ctx, n.installCache(c)
}

// RawPersistent returns the unprefixed, already deduplicated persistent pairs
// when this snapshot is backed directly by a deduped node with no transient
// entries, including after lazy Entries() materialization populates lazyEntries.
// Returns nil when eager entries are already populated or no raw entries exist.
func (s *ForwardMetaSnapshot) RawPersistent() []ForwardRawKV {
	if s == nil || s.entries != nil || len(s.rawPersistent) == 0 {
		return nil
	}
	return s.rawPersistent
}

// Entries returns the prefixed, deduped forward entries. The slice is owned by
// the snapshot and must not be modified.
func (s *ForwardMetaSnapshot) Entries() []Entry {
	if s == nil {
		return nil
	}
	if s.entries != nil || len(s.rawPersistent) == 0 {
		return s.entries
	}
	if p := (*[]Entry)(atomic.LoadPointer(&s.lazyEntries)); p != nil {
		return *p
	}
	raw := s.rawPersistent
	entries := make([]Entry, len(raw))
	var keyBytes int
	for i := range raw {
		keyBytes += len(PrefixPersistent) + len(raw[i].Key)
	}
	var sb strings.Builder
	sb.Grow(keyBytes)
	for i := range raw {
		sb.WriteString(PrefixPersistent)
		sb.WriteString(raw[i].Key)
	}
	all := sb.String()
	off := 0
	for i := range raw {
		n := len(PrefixPersistent) + len(raw[i].Key)
		entries[i] = Entry{Key: all[off : off+n], Value: raw[i].Value, Category: CategoryPersistent}
		off += n
	}
	if atomic.CompareAndSwapPointer(&s.lazyEntries, nil, unsafe.Pointer(&entries)) {
		return entries
	}
	return *(*[]Entry)(atomic.LoadPointer(&s.lazyEntries))
}

// Len returns the number of deduped forward entries.
func (s *ForwardMetaSnapshot) Len() int {
	if s == nil {
		return 0
	}
	if s.entries != nil {
		return len(s.entries)
	}
	return len(s.rawPersistent)
}

// Map returns a fresh prefixed map for consumers that need a mutable map. The
// snapshot itself stays immutable.
func (s *ForwardMetaSnapshot) Map() map[string]string {
	if s == nil {
		return nil
	}
	entries := s.Entries()
	if len(entries) == 0 {
		return nil
	}
	m := make(map[string]string, len(entries))
	for _, e := range entries {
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
	if atomic.LoadUint32(&c.flags)&cacheFlagMapSet != 0 {
		return c.mapCache
	}
	c.mapMu.Lock()
	if atomic.LoadUint32(&c.flags)&cacheFlagMapSet == 0 {
		entries := s.Entries()
		if len(entries) > 0 {
			m := make(map[string]string, len(entries))
			for _, e := range entries {
				m[e.Key] = e.Value
			}
			c.mapCache = m
		}
		c.setFlag(cacheFlagMapSet)
	}
	m := c.mapCache
	c.mapMu.Unlock()
	return m
}

// CachedJSON caches only the immutable forward snapshot. A nonempty overlay
// belongs to the individual RPC and may change between calls. On a cold miss,
// build runs at most once under the JSON cache slot lock and must not
// recursively invoke CachedJSON/CachedJSONReadOnly or form a cross-slot cycle
// with CachedAny on the same snapshot.
func (s *ForwardMetaSnapshot) CachedJSON(uem map[string]string, build func(map[string]string) (string, error)) (string, error) {
	return s.cachedJSON(uem, build, false)
}

// CachedJSONReadOnly is CachedJSON for a build callback that only reads the
// map. When uem is empty it serializes the cached map in place instead of
// copying it; build must not mutate the map. On a cold miss, build runs at
// most once under the JSON cache slot lock and must not recursively invoke
// CachedJSON/CachedJSONReadOnly or form a cross-slot cycle with CachedAny on
// the same snapshot.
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
	if s == nil || s.Len() == 0 {
		return "", nil
	}
	if s.source == nil {
		return build(s.Map())
	}
	c := s.source.loadCache()
	if c == nil {
		return build(s.Map())
	}
	if atomic.LoadUint32(&c.flags)&cacheFlagJSONSet != 0 {
		return c.jsonStr, c.jsonErr
	}
	c.jsonMu.Lock()
	defer c.jsonMu.Unlock()
	if atomic.LoadUint32(&c.flags)&cacheFlagJSONSet == 0 {
		var m map[string]string
		if readOnly {
			m = s.CachedMap()
		} else {
			m = s.Map()
		}
		c.jsonStr, c.jsonErr = build(m)
		c.setFlag(cacheFlagJSONSet)
	}
	return c.jsonStr, c.jsonErr
}

// CachedAny returns a request-scoped value built by build, caching it on the
// node so every RPC of the same HTTP request reuses one instance. The caller
// owns the type of the value; the cache only stores it. On a cold miss, build
// runs at most once under the any cache slot lock and must not recursively
// invoke CachedAny or form a cross-slot cycle with CachedJSON/CachedJSONReadOnly
// on the same snapshot.
func (s *ForwardMetaSnapshot) CachedAny(build func() any) any {
	if s == nil || s.source == nil {
		return build()
	}
	c := s.source.loadCache()
	if c == nil {
		return build()
	}
	if atomic.LoadUint32(&c.flags)&cacheFlagAnySet != 0 {
		return c.anyCache
	}
	c.anyMu.Lock()
	defer c.anyMu.Unlock()
	if atomic.LoadUint32(&c.flags)&cacheFlagAnySet == 0 {
		c.anyCache = build()
		c.setFlag(cacheFlagAnySet)
	}
	return c.anyCache
}
