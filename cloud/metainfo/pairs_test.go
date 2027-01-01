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

package metainfo_test

import (
	"context"
	"testing"

	"github.com/bytedance/gopkg/cloud/metainfo"
)

func mapFromPairs(kvs []string) map[string]string {
	m := make(map[string]string, len(kvs)/2)
	for i := 0; i+1 < len(kvs); i += 2 {
		m[kvs[i]] = kvs[i+1]
	}
	return m
}

func assertSameMetaInfo(t *testing.T, want, got context.Context) {
	t.Helper()
	wantValues := metainfo.GetAllValues(want)
	gotValues := metainfo.GetAllValues(got)
	assert(t, len(wantValues) == len(gotValues), wantValues, gotValues)
	for k, v := range wantValues {
		assert(t, gotValues[k] == v, k, v, gotValues[k])
	}
	wantPersistent := metainfo.GetAllPersistentValues(want)
	gotPersistent := metainfo.GetAllPersistentValues(got)
	assert(t, len(wantPersistent) == len(gotPersistent), wantPersistent, gotPersistent)
	for k, v := range wantPersistent {
		assert(t, gotPersistent[k] == v, k, v, gotPersistent[k])
	}
}

func TestSetMetaInfoFromPairsMatchesMap(t *testing.T) {
	assert(t, metainfo.SetMetaInfoFromPairs(nil, nil) == nil)

	ctx := context.Background()
	assert(t, metainfo.SetMetaInfoFromPairs(ctx, nil) == ctx)

	kvs := []string{
		"foo-key", "foo-val",
		metainfo.PrefixTransient + "tk", "tv",
		metainfo.PrefixPersistent + "pk", "pv",
		metainfo.PrefixTransientUpstream + "uk", "uv",
		metainfo.PrefixTransient, "empty-key",
		metainfo.PrefixTransient + "empty-value", "",
		metainfo.PrefixTransient + "dup", "first",
		metainfo.PrefixTransient + "dup", "second",
	}
	pairsCtx := metainfo.SetMetaInfoFromPairs(ctx, kvs)
	mapCtx := metainfo.SetMetaInfoFromMap(ctx, mapFromPairs(kvs))
	assertSameMetaInfo(t, mapCtx, pairsCtx)

	if v, ok := metainfo.GetValue(pairsCtx, "dup"); !ok || v != "second" {
		t.Fatalf("duplicate key = %q, %v; want second", v, ok)
	}
	if _, ok := metainfo.GetValue(pairsCtx, "foo-key"); ok {
		t.Fatal("non-metainfo key leaked into context")
	}
	if _, ok := metainfo.GetValue(pairsCtx, ""); ok {
		t.Fatal("empty key leaked into context")
	}
	if _, ok := metainfo.GetValue(pairsCtx, "empty-value"); ok {
		t.Fatal("empty value leaked into context")
	}
}

func TestSetMetaInfoFromPairsMergesWithExistingNode(t *testing.T) {
	ctx := metainfo.WithValue(context.Background(), "base", "bv")
	ctx = metainfo.SetMetaInfoFromPairs(ctx, []string{
		metainfo.PrefixTransient + "extra", "ev",
		metainfo.PrefixPersistent + "pk", "pv",
	})
	if v, ok := metainfo.GetValue(ctx, "base"); !ok || v != "bv" {
		t.Fatalf("base value lost: %q, %v", v, ok)
	}
	if v, ok := metainfo.GetValue(ctx, "extra"); !ok || v != "ev" {
		t.Fatalf("extra value missing: %q, %v", v, ok)
	}
	if v, ok := metainfo.GetPersistentValue(ctx, "pk"); !ok || v != "pv" {
		t.Fatalf("persistent value missing: %q, %v", v, ok)
	}
}
