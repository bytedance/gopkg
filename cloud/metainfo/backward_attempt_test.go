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

package metainfo_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/bytedance/gopkg/cloud/metainfo"
)

func TestPublishBackwardValuesFastPath(t *testing.T) {
	t.Run("inline", func(t *testing.T) {
		parent := metainfo.WithBackwardValues(context.Background())
		attempt := metainfo.ForkBackwardValues(parent)
		metainfo.SetBackwardValues(attempt, "k1", "v1", "k2", "v2", "k3", "v3")

		metainfo.PublishBackwardValues(attempt)
		// Double publish must be a safe no-op.
		metainfo.PublishBackwardValues(attempt)

		got := metainfo.RecvAllBackwardValues(parent)
		if len(got) != 3 || got["k1"] != "v1" || got["k2"] != "v2" || got["k3"] != "v3" {
			t.Fatalf("parent backward values = %v", got)
		}

		// Late writes on a published attempt must stay isolated from parent.
		metainfo.SetBackwardValue(attempt, "k1", "late-override")
		metainfo.SetBackwardValue(attempt, "k4", "late-new")
		got = metainfo.RecvAllBackwardValues(parent)
		if len(got) != 3 || got["k1"] != "v1" || got["k4"] != "" {
			t.Fatalf("late attempt write mutated parent: %v", got)
		}
	})

	t.Run("overflow_and_concurrent_late_writes", func(t *testing.T) {
		parent := metainfo.WithBackwardValues(context.Background())
		attempt := metainfo.ForkBackwardValues(parent)

		pairs := make([]string, 0, 36)
		for i := 0; i < 18; i++ {
			pairs = append(pairs, fmt.Sprintf("key-%02d", i), fmt.Sprintf("val-%02d", i))
		}
		metainfo.SetBackwardValues(attempt, pairs...)
		metainfo.SetBackwardValue(attempt, "rip", "127.0.0.1:8888")

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 64; i++ {
				metainfo.SetBackwardValue(attempt, "late", fmt.Sprintf("%d", i))
			}
		}()
		metainfo.PublishBackwardValues(attempt)
		metainfo.PublishBackwardValues(attempt)
		wg.Wait()

		// Even if late ran before PublishBackwardValues, subsequent writes after
		// wg.Wait() must not mutate parent.
		metainfo.SetBackwardValue(attempt, "key-00", "late-mutated")
		metainfo.SetBackwardValue(attempt, "after", "yes")

		got := metainfo.RecvAllBackwardValues(parent)
		if len(got) < 19 || got["key-00"] != "val-00" || got["key-17"] != "val-17" || got["rip"] != "127.0.0.1:8888" || got["after"] != "" {
			t.Fatalf("unexpected parent map after fast publish: len=%d key-00=%q key-17=%q rip=%q after=%q",
				len(got), got["key-00"], got["key-17"], got["rip"], got["after"])
		}
	})
}

func TestPublishBackwardValuesMergeOverflow(t *testing.T) {
	parent := metainfo.WithBackwardValues(context.Background())
	metainfo.SetBackwardValues(parent, "seed", "initial", "shared", "from-parent")

	attempt := metainfo.ForkBackwardValues(parent)
	pairs := make([]string, 0, 36)
	for i := 0; i < 18; i++ {
		pairs = append(pairs, fmt.Sprintf("mkey-%02d", i), fmt.Sprintf("mval-%02d", i))
	}
	metainfo.SetBackwardValues(attempt, pairs...)
	// Concurrent parent update while attempt is in flight must survive merge.
	metainfo.SetBackwardValue(parent, "concurrent", "keep")
	metainfo.PublishBackwardValues(attempt)

	got := metainfo.RecvAllBackwardValues(parent)
	if got["seed"] != "initial" || got["shared"] != "from-parent" || got["concurrent"] != "keep" || got["mkey-17"] != "mval-17" || len(got) != 21 {
		t.Fatalf("merged parent values mismatch: len=%d seed=%q shared=%q concurrent=%q mkey-17=%q",
			len(got), got["seed"], got["shared"], got["concurrent"], got["mkey-17"])
	}
}

func TestSetBackwardValuesSingleMapAllocation(t *testing.T) {
	pairs := make([]string, 0, 34)
	for i := 0; i < 17; i++ {
		pairs = append(pairs, fmt.Sprintf("h-%02d", i), fmt.Sprintf("v-%02d", i))
	}

	t.Run("inline_direct", func(t *testing.T) {
		var checkCtx context.Context
		allocs := testing.AllocsPerRun(20, func() {
			ctx := metainfo.WithBackwardValuesInline(context.Background())
			metainfo.SetBackwardValues(ctx, pairs...)
			metainfo.SetBackwardValue(ctx, "rip", "10.0.0.1:8080")
			metainfo.SetBackwardValue(ctx, "mtt", "123")
			checkCtx = ctx
		})
		got := metainfo.RecvAllBackwardValues(checkCtx)
		if len(got) != 19 || got["h-00"] != "v-00" || got["h-16"] != "v-16" || got["rip"] != "10.0.0.1:8080" || got["mtt"] != "123" {
			t.Fatalf("unexpected backward values: len=%d got=%v", len(got), got)
		}
		// WithValue wrapper + bwInlineCtxValue + map header + buckets (1-2 table allocations) <= 6 allocs total.
		if allocs > 6 {
			t.Fatalf("AllocsPerRun = %.1f, want <= 6 (no intermediate map rehash)", allocs)
		}
	})

	t.Run("inline_fork_attempt", func(t *testing.T) {
		base := metainfo.WithBackwardValuesInline(context.Background())
		var checkAttempt context.Context
		allocs := testing.AllocsPerRun(20, func() {
			attempt := metainfo.ForkBackwardValues(base)
			metainfo.SetBackwardValues(attempt, pairs...)
			metainfo.SetBackwardValue(attempt, "rip", "10.0.0.1:8080")
			metainfo.SetBackwardValue(attempt, "mtt", "123")
			checkAttempt = attempt
		})
		got := metainfo.RecvAllBackwardValues(checkAttempt)
		if len(got) != 19 || got["h-00"] != "v-00" || got["h-16"] != "v-16" || got["rip"] != "10.0.0.1:8080" || got["mtt"] != "123" {
			t.Fatalf("unexpected attempt backward values: len=%d got=%v", len(got), got)
		}
		// backwardAttempt + map header + SwissTable dir/tables <= 5 allocs total (no intermediate map rehash).
		if allocs > 5 {
			t.Fatalf("fork AllocsPerRun = %.1f, want <= 5 (no intermediate map rehash)", allocs)
		}
	})
}
