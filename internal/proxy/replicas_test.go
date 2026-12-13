package proxy

import (
	"sync"
	"testing"
)

func TestReplicaTableLoadEmpty(t *testing.T) {
	var rt replicaTable
	if got := rt.Load(); got != nil {
		t.Fatalf("expected nil map before any Store, got %v", got)
	}
}

func TestReplicaTableStoreLoad(t *testing.T) {
	var rt replicaTable
	want := replicaMap{"product:42": {0, 1, 2}}
	rt.Store(want)
	got := rt.Load()
	if len(got) != 1 || len(got["product:42"]) != 3 {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestReplicaTableConcurrent(t *testing.T) {
	var rt replicaTable
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			rt.Store(replicaMap{"k": {i}})
		}(i)
		go func() {
			defer wg.Done()
			_ = rt.Load()
		}()
	}
	wg.Wait()
}
