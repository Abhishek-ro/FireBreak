package stats

import (
	"sync"
	"testing"
)

func TestNewRejectsInvalidShards(t *testing.T) {
	for _, shards := range []int{0, -1, -100} {
		if _, err := New(shards); err == nil {
			t.Fatalf("New(%d): expected error, got nil", shards)
		}
	}
}

func TestNewAllocatesPerShardSlice(t *testing.T) {
	s, err := New(4)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := len(s.PerShardRequests); got != 4 {
		t.Fatalf("PerShardRequests length = %d, want 4", got)
	}
	for i := range s.PerShardRequests {
		if v := s.PerShardRequests[i].Load(); v != 0 {
			t.Fatalf("PerShardRequests[%d] starts at %d, want 0", i, v)
		}
	}
}

func TestSnapshotReadsAllCounters(t *testing.T) {
	s, err := New(3)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.BackendCalls.Add(10)
	s.Hits.Add(100)
	s.Misses.Add(5)
	s.CoalescedWaiters.Add(42)
	s.PerShardRequests[0].Add(7)
	s.PerShardRequests[1].Add(8)
	s.PerShardRequests[2].Add(9)

	snap := s.Snapshot()
	if snap.BackendCalls != 10 {
		t.Fatalf("BackendCalls = %d, want 10", snap.BackendCalls)
	}
	if snap.Hits != 100 {
		t.Fatalf("Hits = %d, want 100", snap.Hits)
	}
	if snap.Misses != 5 {
		t.Fatalf("Misses = %d, want 5", snap.Misses)
	}
	if snap.CoalescedWaiters != 42 {
		t.Fatalf("CoalescedWaiters = %d, want 42", snap.CoalescedWaiters)
	}
	want := []int64{7, 8, 9}
	if len(snap.PerShardRequests) != len(want) {
		t.Fatalf("PerShardRequests length = %d, want %d", len(snap.PerShardRequests), len(want))
	}
	for i, v := range want {
		if snap.PerShardRequests[i] != v {
			t.Fatalf("PerShardRequests[%d] = %d, want %d", i, snap.PerShardRequests[i], v)
		}
	}
}

func TestSnapshotIsIndependentCopy(t *testing.T) {
	s, err := New(2)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.BackendCalls.Add(1)
	s.PerShardRequests[0].Add(1)

	snap := s.Snapshot()

	s.BackendCalls.Add(100)
	s.PerShardRequests[0].Add(100)

	if snap.BackendCalls != 1 {
		t.Fatalf("snapshot BackendCalls mutated: got %d, want 1", snap.BackendCalls)
	}
	if snap.PerShardRequests[0] != 1 {
		t.Fatalf("snapshot PerShardRequests[0] mutated: got %d, want 1", snap.PerShardRequests[0])
	}
}

func TestConcurrentIncrementsAreSafeAndCorrect(t *testing.T) {
	const shards = 4
	const workers = 50
	const incrementsPerWorker = 2000
	s, err := New(shards)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			shard := idx % shards
			for i := 0; i < incrementsPerWorker; i++ {
				s.BackendCalls.Add(1)
				s.Hits.Add(1)
				s.Misses.Add(1)
				s.CoalescedWaiters.Add(1)
				s.PerShardRequests[shard].Add(1)
			}
		}(w)
	}
	wg.Wait()

	snap := s.Snapshot()
	expected := int64(workers * incrementsPerWorker)
	if snap.BackendCalls != expected {
		t.Fatalf("BackendCalls = %d, want %d", snap.BackendCalls, expected)
	}
	if snap.Hits != expected {
		t.Fatalf("Hits = %d, want %d", snap.Hits, expected)
	}
	if snap.Misses != expected {
		t.Fatalf("Misses = %d, want %d", snap.Misses, expected)
	}
	if snap.CoalescedWaiters != expected {
		t.Fatalf("CoalescedWaiters = %d, want %d", snap.CoalescedWaiters, expected)
	}
	var shardSum int64
	for _, v := range snap.PerShardRequests {
		shardSum += v
	}
	if shardSum != expected {
		t.Fatalf("sum of PerShardRequests = %d, want %d", shardSum, expected)
	}
}
