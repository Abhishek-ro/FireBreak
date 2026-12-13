package cache

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func newTestCache(t *testing.T, capacity int) (*Cache, *fakeClock) {
	t.Helper()
	clock := newFakeClock()
	c, err := New(capacity, clock.Now)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, clock
}

func assertConsistent(t *testing.T, c *Cache) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := 0
	prev := c.order.head
	for n := c.order.head.next; n != c.order.tail; n = n.next {
		if n.prev != prev {
			t.Fatalf("node %q has a broken prev pointer", n.key)
		}
		if c.items[n.key] != n {
			t.Fatalf("node %q is in the list but not in the map", n.key)
		}
		seen++
		if seen > len(c.items) {
			t.Fatalf("list has more nodes than the map has entries")
		}
		prev = n
	}
	if c.order.tail.prev != prev {
		t.Fatalf("tail has a broken prev pointer")
	}
	if seen != len(c.items) {
		t.Fatalf("list has %d nodes but map has %d entries", seen, len(c.items))
	}
}

func TestNewRejectsInvalidArguments(t *testing.T) {
	clock := newFakeClock()
	tests := []struct {
		name     string
		capacity int
		now      func() time.Time
	}{
		{"zero capacity", 0, clock.Now},
		{"negative capacity", -5, clock.Now},
		{"nil clock", 10, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(tt.capacity, tt.now)
			if err == nil {
				t.Fatalf("expected an error, got cache %v", c)
			}
		})
	}
}

func TestGetOnEmptyCacheMisses(t *testing.T) {
	c, _ := newTestCache(t, 2)
	if value, hit := c.Get("missing"); hit || value != "" {
		t.Fatalf("got (%q, %v), want a miss", value, hit)
	}
}

func TestSetThenGetHits(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("k", "v", time.Minute)
	value, hit := c.Get("k")
	if !hit || value != "v" {
		t.Fatalf("got (%q, %v), want (\"v\", true)", value, hit)
	}
}

func TestGetRespectsTTL(t *testing.T) {
	tests := []struct {
		name    string
		elapsed time.Duration
		wantHit bool
	}{
		{"before expiry", 9 * time.Second, true},
		{"exactly at expiry", 10 * time.Second, false},
		{"after expiry", 11 * time.Second, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, clock := newTestCache(t, 2)
			c.Set("k", "v", 10*time.Second)
			clock.Advance(tt.elapsed)
			if _, hit := c.Get("k"); hit != tt.wantHit {
				t.Fatalf("hit = %v, want %v", hit, tt.wantHit)
			}
		})
	}
}

func TestGetOnExpiredKeyRemovesIt(t *testing.T) {
	c, clock := newTestCache(t, 2)
	c.Set("k", "v", time.Second)
	clock.Advance(time.Second)
	c.Get("k")
	if got := len(c.items); got != 0 {
		t.Fatalf("map has %d entries after expired Get, want 0", got)
	}
	assertConsistent(t, c)
}

func TestEvictsLeastRecentlyUsed(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("a", "1", time.Minute)
	c.Set("b", "2", time.Minute)
	c.Get("a")
	c.Set("c", "3", time.Minute)

	if _, hit := c.Get("b"); hit {
		t.Fatal("b should have been evicted")
	}
	if _, hit := c.Get("a"); !hit {
		t.Fatal("a should still be cached")
	}
	if _, hit := c.Get("c"); !hit {
		t.Fatal("c should be cached")
	}
	assertConsistent(t, c)
}

func TestSetOnExistingKeyKeepsValueAndTTL(t *testing.T) {
	c, clock := newTestCache(t, 2)
	c.Set("k", "first", 10*time.Second)
	clock.Advance(5 * time.Second)
	c.Set("k", "second", 10*time.Second)

	value, hit := c.Get("k")
	if !hit || value != "first" {
		t.Fatalf("got (%q, %v), want (\"first\", true)", value, hit)
	}
	clock.Advance(6 * time.Second)
	if _, hit := c.Get("k"); hit {
		t.Fatal("entry should have expired 10s after the first Set")
	}
	assertConsistent(t, c)
}

func TestSetOnExistingKeyMovesItToFront(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("a", "1", time.Minute)
	c.Set("b", "2", time.Minute)
	c.Set("a", "1", time.Minute)
	c.Set("c", "3", time.Minute)

	if _, hit := c.Get("a"); !hit {
		t.Fatal("a should still be cached")
	}
	if _, hit := c.Get("b"); hit {
		t.Fatal("b should have been evicted")
	}
	assertConsistent(t, c)
}

func TestSetOnExistingKeyAtCapacityDoesNotEvict(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("a", "1", time.Minute)
	c.Set("b", "2", time.Minute)
	c.Set("b", "2", time.Minute)

	if _, hit := c.Get("a"); !hit {
		t.Fatal("a should not have been evicted")
	}
	assertConsistent(t, c)
}

func TestDelete(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("k", "v", time.Minute)
	c.Delete("k")
	c.Delete("never-set")

	if _, hit := c.Get("k"); hit {
		t.Fatal("k should be gone after Delete")
	}
	assertConsistent(t, c)
}

func TestConcurrentMissesOnExpiredKeyLeaveOneNode(t *testing.T) {
	const workers = 200
	const ttl = 10 * time.Second
	c, clock := newTestCache(t, 10)
	c.Set("hot", "old", ttl)
	clock.Advance(ttl)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, hit := c.Get("hot"); !hit {
				c.Set("hot", "fresh", ttl)
			}
		}()
	}
	close(start)
	wg.Wait()

	assertConsistent(t, c)
	if got := len(c.items); got != 1 {
		t.Fatalf("map has %d entries, want 1", got)
	}
	if value, hit := c.Get("hot"); !hit || value != "fresh" {
		t.Fatalf("got (%q, %v), want (\"fresh\", true)", value, hit)
	}
}

func TestConcurrentMixedOperationsKeepStructureConsistent(t *testing.T) {
	const workers = 50
	const opsPerWorker = 2000
	const capacity = 20
	c, clock := newTestCache(t, capacity)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < opsPerWorker; i++ {
				key := fmt.Sprintf("key-%d", rng.Intn(50))
				switch rng.Intn(4) {
				case 0:
					c.Get(key)
				case 1, 2:
					c.Set(key, "value", time.Second)
				case 3:
					c.Delete(key)
				}
				if i%100 == 0 {
					clock.Advance(100 * time.Millisecond)
				}
			}
		}(int64(w))
	}
	wg.Wait()

	assertConsistent(t, c)
	if got := len(c.items); got > capacity {
		t.Fatalf("map has %d entries, capacity is %d", got, capacity)
	}
}

func TestTwoUsersMissingThenBothSettingLeavesOneNode(t *testing.T) {
	c, _ := newTestCache(t, 10)

	if _, hit := c.Get("k"); hit {
		t.Fatal("user 1 should miss")
	}
	if _, hit := c.Get("k"); hit {
		t.Fatal("user 2 should miss")
	}
	c.Set("k", "from-user-1", time.Minute)
	c.Set("k", "from-user-2", time.Minute)

	assertConsistent(t, c)
	if got := len(c.items); got != 1 {
		t.Fatalf("map has %d entries, want 1", got)
	}
	if value, _ := c.Get("k"); value != "from-user-1" {
		t.Fatalf("got %q, want the first Set to win", value)
	}
}

func TestRefreshOnExistingKeyOverwritesValueAndTTL(t *testing.T) {
	c, clock := newTestCache(t, 2)
	c.Set("k", "first", 10*time.Second)
	clock.Advance(5 * time.Second)
	c.Refresh("k", "second", 10*time.Second)

	value, hit := c.Get("k")
	if !hit || value != "second" {
		t.Fatalf("got (%q, %v), want (\"second\", true)", value, hit)
	}
	clock.Advance(6 * time.Second)
	if _, hit := c.Get("k"); !hit {
		t.Fatal("entry should still be alive, Refresh should have reset the TTL from its own call time")
	}
	assertConsistent(t, c)
}

func TestRefreshOnMissingKeyInsertsIt(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Refresh("k", "v", time.Minute)

	if value, hit := c.Get("k"); !hit || value != "v" {
		t.Fatalf("got (%q, %v), want (\"v\", true)", value, hit)
	}
	assertConsistent(t, c)
}

func TestRefreshMovesKeyToFront(t *testing.T) {
	c, _ := newTestCache(t, 2)
	c.Set("a", "1", time.Minute)
	c.Set("b", "2", time.Minute)
	c.Refresh("a", "1", time.Minute)
	c.Set("c", "3", time.Minute)

	if _, hit := c.Get("a"); !hit {
		t.Fatal("a should still be cached")
	}
	if _, hit := c.Get("b"); hit {
		t.Fatal("b should have been evicted")
	}
	assertConsistent(t, c)
}

func TestExpiresAtReturnsNodeDeadline(t *testing.T) {
	c, clock := newTestCache(t, 2)
	c.Set("k", "v", 10*time.Second)

	got, ok := c.ExpiresAt("k")
	if !ok {
		t.Fatal("want ok for a cached key")
	}
	want := clock.Now().Add(10 * time.Second)
	if !got.Equal(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestExpiresAtMissingKey(t *testing.T) {
	c, _ := newTestCache(t, 2)
	if _, ok := c.ExpiresAt("missing"); ok {
		t.Fatal("want not ok for a key that was never set")
	}
}
