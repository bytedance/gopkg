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
	"strings"
)

// SetMetaInfoFromPairs sets metainfo from a flat sequence of raw key/value
// strings: kvs[0]/kvs[1], kvs[2]/kvs[3], and so on. Only keys with a
// recognized prefix are stored, with the same prefix classification and
// last-value-wins handling as SetMetaInfoFromMap, but without building an
// intermediate map or walking one.
//
// The caller owns the strings. The returned context keeps references to the
// key and value substrings after prefix removal.
func SetMetaInfoFromPairs(ctx context.Context, kvs []string) context.Context {
	if ctx == nil || len(kvs) < 2 {
		return ctx
	}
	if nd := getNode(ctx); nd != nil && nd.size() > 0 {
		m := make(map[string]string, len(kvs)/2)
		for i := 0; i+1 < len(kvs); i += 2 {
			if len(kvs[i]) == 0 || len(kvs[i+1]) == 0 {
				continue
			}
			m[kvs[i]] = kvs[i+1]
		}
		return SetMetaInfoFromMap(ctx, m)
	}
	return newCtxFromPairs(ctx, kvs)
}

// pairHash is FNV-1a over the stripped key. It only pre-filters duplicate
// candidates; a hash hit is confirmed with a full key comparison.
func pairHash(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

const (
	pairPersistent = iota
	pairTransient
	pairStale
)

type pairSeen struct {
	hash uint64
	idx  int32
	cat  uint8
}

func newCtxFromPairs(ctx context.Context, kvs []string) context.Context {
	var np, nt, ns int
	for i := 0; i+1 < len(kvs); i += 2 {
		k, v := kvs[i], kvs[i+1]
		if len(k) == 0 || len(v) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(k, PrefixTransientUpstream):
			if len(k) > lenPTU {
				ns++
			}
		case strings.HasPrefix(k, PrefixTransient):
			if len(k) > lenPT {
				nt++
			}
		case strings.HasPrefix(k, PrefixPersistent):
			if len(k) > lenPP {
				np++
			}
		}
	}
	if np+nt+ns == 0 {
		return ctx
	}
	buf := make([]kv, np+nt+ns)
	nd := &node{
		persistent: buf[:np:np],
		transient:  buf[np : np+nt : np+nt],
		stale:      buf[np+nt:],
	}
	// Duplicate keys keep the last value, matching map assignment. Hashes make
	// the duplicate check cheap without a map; a hash hit is verified against
	// the stored key and category.
	var seenSmall [64]pairSeen
	seen := seenSmall[:0]
	pi, ti, si := 0, 0, 0
	for i := 0; i+1 < len(kvs); i += 2 {
		k, v := kvs[i], kvs[i+1]
		if len(k) == 0 || len(v) == 0 {
			continue
		}
		var key string
		var cat uint8
		switch {
		case strings.HasPrefix(k, PrefixTransientUpstream):
			if len(k) <= lenPTU {
				continue
			}
			key, cat = k[lenPTU:], pairStale
		case strings.HasPrefix(k, PrefixTransient):
			if len(k) <= lenPT {
				continue
			}
			key, cat = k[lenPT:], pairTransient
		case strings.HasPrefix(k, PrefixPersistent):
			if len(k) <= lenPP {
				continue
			}
			key, cat = k[lenPP:], pairPersistent
		default:
			continue
		}
		h := pairHash(key)
		dup := int32(-1)
		for j := range seen {
			e := &seen[j]
			if e.hash == h && e.cat == cat && buf[e.idx].key == key {
				dup = e.idx
				break
			}
		}
		if dup >= 0 {
			buf[dup].val = v
			continue
		}
		var at int32
		switch cat {
		case pairPersistent:
			at = int32(pi)
			buf[pi] = kv{key: key, val: v}
			pi++
		case pairTransient:
			at = int32(np + ti)
			buf[np+ti] = kv{key: key, val: v}
			ti++
		default:
			at = int32(np + nt + si)
			buf[np+nt+si] = kv{key: key, val: v}
			si++
		}
		seen = append(seen, pairSeen{hash: h, idx: at, cat: cat})
	}
	// Trim any unused tail so the slices only expose stored pairs.
	nd.persistent = buf[:pi:pi]
	nd.transient = buf[np : np+ti : np+ti]
	nd.stale = buf[np+nt : np+nt+si : np+nt+si]
	return withNode(ctx, nd)
}
