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

package skipmap

import (
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"
)

func TestStringMap(t *testing.T) {
	m := NewString()

	// Correctness.
	m.Store("123", "123")
	v, ok := m.Load("123")
	if !ok || v != "123" || m.Len() != 1 {
		t.Fatal("invalid")
	}

	m.Store("123", "456")
	v, ok = m.Load("123")
	if !ok || v != "456" || m.Len() != 1 {
		t.Fatal("invalid")
	}

	m.Store("123", 456)
	v, ok = m.Load("123")
	if !ok || v != 456 || m.Len() != 1 {
		t.Fatal("invalid")
	}

	m.Delete("123")
	_, ok = m.Load("123")
	if ok || m.Len() != 0 {
		t.Fatal("invalid")
	}

	_, ok = m.LoadOrStore("123", 456)
	if ok || m.Len() != 1 {
		t.Fatal("invalid")
	}

	v, ok = m.Load("123")
	if !ok || v != 456 || m.Len() != 1 {
		t.Fatal("invalid")
	}

	v, ok = m.LoadAndDelete("123")
	if !ok || v != 456 || m.Len() != 0 {
		t.Fatal("invalid")
	}

	_, ok = m.LoadOrStore("123", 456)
	if ok || m.Len() != 1 {
		t.Fatal("invalid")
	}

	m.LoadOrStore("456", 123)
	if ok || m.Len() != 2 {
		t.Fatal("invalid")
	}

	m.Range(func(key string, value interface{}) bool {
		if key == "123" {
			m.Store("123", 123)
		} else if key == "456" {
			m.LoadAndDelete("456")
		}
		return true
	})

	v, ok = m.Load("123")
	if !ok || v != 123 || m.Len() != 1 {
		t.Fatal("invalid")
	}

	// Concurrent.
	var wg sync.WaitGroup
	for i := 0; i < 1000; i++ {
		i := i
		wg.Add(1)
		go func() {
			n := strconv.Itoa(i)
			m.Store(n, int(i+1000))
			wg.Done()
		}()
	}
	wg.Wait()
	var count2 int64
	m.Range(func(key string, value interface{}) bool {
		atomic.AddInt64(&count2, 1)
		return true
	})
	m.Delete("600")
	var count int64
	m.Range(func(key string, value interface{}) bool {
		atomic.AddInt64(&count, 1)
		return true
	})

	val, ok := m.Load("500")
	if !ok || reflect.TypeOf(val).Kind().String() != "int" || val.(int) != 1500 {
		t.Fatal("fail")
	}

	_, ok = m.Load("600")
	if ok {
		t.Fatal("fail")
	}

	if m.Len() != 999 || int(count) != m.Len() {
		t.Fatal("fail", m.Len(), count, count2)
	}
}

func TestStringNodeLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("layout assumes 64-bit pointers")
	}
	var n stringNode
	if got := unsafe.Sizeof(n); got != 88 {
		t.Fatalf("sizeof(stringNode) = %d, want 88", got)
	}
	if off := unsafe.Offsetof(n.flags); off >= 64 {
		t.Fatalf("offsetof(stringNode.flags) = %d, want < 64", off)
	}
	if off := unsafe.Offsetof(n.value); off >= 64 {
		t.Fatalf("offsetof(stringNode.value) = %d, want < 64", off)
	}
	if off := unsafe.Offsetof(n.key); off >= 64 {
		t.Fatalf("offsetof(stringNode.key) = %d, want < 64", off)
	}
	if off := unsafe.Offsetof(n.next.base); off >= 64 {
		t.Fatalf("offsetof(stringNode.next.base) = %d, want < 64", off)
	}
}

func TestStringMapLoadOrStoreLinearizability(t *testing.T) {
	m := NewString()
	const workers = 16
	const keys = 64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 50; iter++ {
				for k := 0; k < keys; k++ {
					ks := "k-" + strconv.Itoa(k)
					if (w+iter)%3 == 0 {
						act, loaded := m.LoadOrStoreLazy(ks, func() interface{} { return k })
						if act.(int) != k {
							t.Errorf("LoadOrStoreLazy(%s) = %v, loaded=%v", ks, act, loaded)
						}
					} else {
						act, loaded := m.LoadOrStore(ks, k)
						if act.(int) != k {
							t.Errorf("LoadOrStore(%s) = %v, loaded=%v", ks, act, loaded)
						}
					}
					if v, ok := m.Load(ks); ok && v.(int) != k {
						t.Errorf("Load(%s) = %v", ks, v)
					}
					if (w+k+iter)%11 == 0 {
						m.Delete(ks)
					}
				}
			}
		}()
	}
	wg.Wait()
}
