package shard

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"firebreak/internal/pool"
	"firebreak/internal/stats"
	"firebreak/internal/testutil"
)

const (
	testTTL      = 10 * time.Second
	testAttempts = 3
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type options struct {
	coalesce     bool
	timeout      time.Duration
	maxWait      time.Duration
	poolSize     int
	capacity     int
	tinylfu      bool
	hotkeyDetect bool
	hotkeyLines  int
	earlyRefresh bool
}

type fakeHotKeys struct {
	mu sync.Mutex
	m  map[string]bool
}

func (f *fakeHotKeys) Contains(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m[key]
}

func (f *fakeHotKeys) set(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = make(map[string]bool)
	}
	f.m[key] = true
}

type rig struct {
	b     *testutil.Backend
	s     *Shard
	st    *stats.Stats
	clock *fakeClock
	hot   *fakeHotKeys
}

func newRig(t *testing.T, o options) *rig {
	t.Helper()
	if o.timeout == 0 {
		o.timeout = 400 * time.Millisecond
	}
	if o.maxWait == 0 {
		o.maxWait = 300 * time.Millisecond
	}
	if o.poolSize == 0 {
		o.poolSize = 8
	}
	if o.capacity == 0 {
		o.capacity = 100
	}
	if o.hotkeyLines == 0 {
		o.hotkeyLines = 250
	}
	b := testutil.StartBackend(t)
	p, err := pool.New(pool.Config{Addr: b.Addr, Size: o.poolSize, MaxWait: o.maxWait, Timeout: o.timeout, MaxReply: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	st, err := stats.New(1)
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)}
	hot := &fakeHotKeys{}
	s, err := New(Config{
		Capacity:     o.capacity,
		TTL:          testTTL,
		Window:       o.timeout + o.timeout/2,
		MarksCap:     16,
		Coalesce:     o.coalesce,
		Attempts:     testAttempts,
		WaiterBound:  time.Duration(testAttempts) * (o.maxWait + 2*o.timeout),
		TinyLFU:      o.tinylfu,
		HotkeyDetect: o.hotkeyDetect,
		HotkeyLines:  o.hotkeyLines,
		EarlyRefresh: o.earlyRefresh,
		Now:          clock.Now,
	}, p, st, hot)
	if err != nil {
		t.Fatal(err)
	}
	return &rig{b: b, s: s, st: st, clock: clock, hot: hot}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

type getResult struct {
	value string
	found bool
	err   error
}

func asyncGet(s *Shard, key string) chan getResult {
	ch := make(chan getResult, 1)
	go func() {
		v, f, err := s.Get(key)
		ch <- getResult{v, f, err}
	}()
	return ch
}

func mustGet(t *testing.T, s *Shard, key string) string {
	t.Helper()
	v, found, err := s.Get(key)
	if err != nil || !found {
		t.Fatalf("Get(%q): %q, %v, %v", key, v, found, err)
	}
	return v
}

func result(t *testing.T, ch chan getResult) getResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for a Get to return")
		return getResult{}
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	b := testutil.StartBackend(t)
	p, _ := pool.New(pool.Config{Addr: b.Addr, Size: 1, MaxWait: time.Second, Timeout: time.Second, MaxReply: 1})
	st, _ := stats.New(1)
	good := Config{Capacity: 1, TTL: time.Second, Window: time.Second, MarksCap: 1, Attempts: 1, WaiterBound: time.Second}
	for name, mutate := range map[string]func(*Config){
		"ttl":      func(c *Config) { c.TTL = 0 },
		"window":   func(c *Config) { c.Window = 0 },
		"attempts": func(c *Config) { c.Attempts = 0 },
		"bound":    func(c *Config) { c.WaiterBound = 0 },
		"capacity": func(c *Config) { c.Capacity = 0 },
		"marks":    func(c *Config) { c.MarksCap = 0 },
	} {
		c := good
		mutate(&c)
		if _, err := New(c, p, st, nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := New(good, nil, st, nil); err == nil {
		t.Error("nil pool: expected an error")
	}
	if _, err := New(good, p, nil, nil); err == nil {
		t.Error("nil stats: expected an error")
	}
}

func TestMissThenHit(t *testing.T) {
	r := newRig(t, options{})
	if got := mustGet(t, r.s, "k"); got != "v:k" {
		t.Fatalf("first Get = %q", got)
	}
	if got := mustGet(t, r.s, "k"); got != "v:k" {
		t.Fatalf("second Get = %q", got)
	}
	if r.b.Calls("GET") != 1 {
		t.Fatalf("backend GETs = %d, want 1", r.b.Calls("GET"))
	}
	snap := r.st.Snapshot()
	if snap.Hits != 1 || snap.Misses != 1 || snap.BackendCalls != 1 {
		t.Fatalf("stats = %+v", snap)
	}
}

func TestConfirmedSetClearsTheCachedCopy(t *testing.T) {
	r := newRig(t, options{})
	mustGet(t, r.s, "k")
	if err := r.s.Set("k", "new"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, r.s, "k"); got != "new" {
		t.Fatalf("Get after SET = %q, want new", got)
	}
	if r.b.Calls("GET") != 2 || r.b.Calls("SET") != 1 {
		t.Fatalf("backend GETs=%d SETs=%d", r.b.Calls("GET"), r.b.Calls("SET"))
	}
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatal("the fresh value should have been cached")
	}
}

func TestConfirmedDelClearsTheCachedCopy(t *testing.T) {
	r := newRig(t, options{})
	r.b.Put("k", "stored")
	mustGet(t, r.s, "k")
	n, err := r.s.Del("k")
	if err != nil || n != 1 {
		t.Fatalf("Del = %d, %v", n, err)
	}
	if got := mustGet(t, r.s, "k"); got != "v:k" {
		t.Fatalf("Get after DEL = %q, want the backend fallback", got)
	}
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2", r.b.Calls("GET"))
	}
}

func TestGetInFlightWhenSetLandsDoesNotInsertTheOldValue(t *testing.T) {
	r := newRig(t, options{})
	r.b.Put("k", "old")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var first atomic.Bool
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" && first.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	ch := asyncGet(r.s, "k")
	<-entered
	if err := r.s.Set("k", "new"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if got := result(t, ch); got.err != nil || got.value != "old" {
		t.Fatalf("the in-flight Get should still return what it read: %+v", got)
	}
	if got := mustGet(t, r.s, "k"); got != "new" {
		t.Fatalf("Get after the SET = %q, want new: the old value must not have been cached", got)
	}
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2", r.b.Calls("GET"))
	}
}

func TestGetInFlightWhenSetTimesOutDoesNotInsertTheOldValue(t *testing.T) {
	r := newRig(t, options{})
	r.b.Put("k", "old")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var first atomic.Bool
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "SET" {
			return true
		}
		if cmd == "GET" && first.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	ch := asyncGet(r.s, "k")
	<-entered
	if err := r.s.Set("k", "new"); !errors.Is(err, ErrBackend) {
		t.Fatalf("Set = %v, want ErrBackend", err)
	}
	close(release)
	if got := result(t, ch); got.err != nil || got.value != "old" {
		t.Fatalf("the in-flight Get should still return what it read: %+v", got)
	}
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2: the old value must not have been cached", r.b.Calls("GET"))
	}
}

func timeoutScenario(t *testing.T, cmd string, run func(*Shard) error) {
	t.Helper()
	r := newRig(t, options{})
	r.b.SetHook(func(c string, args []string) bool {
		if c == cmd {
			time.Sleep(900 * time.Millisecond)
		}
		return false
	})
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 1 {
		t.Fatalf("backend GETs = %d, want 1", r.b.Calls("GET"))
	}
	start := time.Now()
	if err := run(r.s); !errors.Is(err, ErrBackend) {
		t.Fatalf("%s = %v, want ErrBackend", cmd, err)
	}
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Fatalf("%s took %s: the call timeout did not fire", cmd, elapsed)
	}

	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2: the cached copy should have been cleared", r.b.Calls("GET"))
	}
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatal("the value should be cached while the key is untrusted")
	}

	r.clock.Advance(testTTL/10 + time.Millisecond)
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 3 {
		t.Fatalf("backend GETs = %d, want 3: an untrusted key lives for 10 percent of the TTL", r.b.Calls("GET"))
	}

	r.clock.Advance(5 * time.Second)
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 3 {
		t.Fatalf("backend GETs = %d, want 3: after the window the key is trusted and lives for the full TTL", r.b.Calls("GET"))
	}
}

func TestSetTimeoutMarksTheKeyUntrusted(t *testing.T) {
	timeoutScenario(t, "SET", func(s *Shard) error { return s.Set("k", "new") })
}

func TestDelTimeoutMarksTheKeyUntrusted(t *testing.T) {
	timeoutScenario(t, "DEL", func(s *Shard) error {
		_, err := s.Del("k")
		return err
	})
}

func TestDroppedConnectionOnSetAlsoMarksTheKeyUntrusted(t *testing.T) {
	r := newRig(t, options{})
	r.b.SetHook(func(cmd string, args []string) bool { return cmd == "SET" })
	if err := r.s.Set("k", "v"); !errors.Is(err, ErrBackend) {
		t.Fatalf("Set = %v, want ErrBackend", err)
	}
	mustGet(t, r.s, "k")
	r.clock.Advance(testTTL/10 + time.Millisecond)
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2", r.b.Calls("GET"))
	}
}

func TestWriteThatNeverReachedTheBackendDoesNotMarkTheKey(t *testing.T) {
	r := newRig(t, options{poolSize: 1, maxWait: 100 * time.Millisecond})
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var first atomic.Bool
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" && args[1] == "busy" && first.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	ch := asyncGet(r.s, "busy")
	<-entered
	if err := r.s.Set("z", "v"); !errors.Is(err, ErrBackend) {
		t.Fatalf("Set with a busy pool = %v, want ErrBackend", err)
	}
	if _, _, err := r.s.Get("other"); !errors.Is(err, ErrBackend) {
		t.Fatalf("Get with a busy pool = %v, want ErrBackend", err)
	}
	if got := r.st.Snapshot().BackendCalls; got != 1 {
		t.Fatalf("BackendCalls = %d, want 1: nothing was sent for the refused requests", got)
	}
	close(release)
	result(t, ch)

	mustGet(t, r.s, "z")
	r.clock.Advance(testTTL / 5)
	mustGet(t, r.s, "z")
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2: z was never marked, so it keeps the full TTL", r.b.Calls("GET"))
	}
}

func TestCoalesceSendsOneBackendCall(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var first atomic.Bool
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" && first.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	const waiters = 19
	leader := asyncGet(r.s, "product:42")
	<-entered
	chans := make([]chan getResult, waiters)
	for i := range chans {
		chans[i] = asyncGet(r.s, "product:42")
	}
	waitFor(t, "all waiters to join", func() bool { return r.st.Snapshot().CoalescedWaiters == waiters })
	close(release)
	for i, ch := range append([]chan getResult{leader}, chans...) {
		if got := result(t, ch); got.err != nil || got.value != "v:product:42" {
			t.Fatalf("request %d: %+v", i, got)
		}
	}
	if r.b.Calls("GET") != 1 {
		t.Fatalf("backend GETs = %d, want 1", r.b.Calls("GET"))
	}
	snap := r.st.Snapshot()
	if snap.BackendCalls != 1 || snap.Misses != waiters+1 || snap.CoalescedWaiters != waiters {
		t.Fatalf("stats = %+v", snap)
	}
	mustGet(t, r.s, "product:42")
	if r.b.Calls("GET") != 1 {
		t.Fatal("the value should be cached after the shared fetch")
	}
}

func TestWithoutCoalesceEveryMissGoesToTheBackend(t *testing.T) {
	r := newRig(t, options{})
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	chans := make([]chan getResult, 5)
	for i := range chans {
		chans[i] = asyncGet(r.s, "k")
	}
	for range chans {
		<-entered
	}
	close(release)
	for _, ch := range chans {
		result(t, ch)
	}
	if r.b.Calls("GET") != 5 || r.st.Snapshot().CoalescedWaiters != 0 {
		t.Fatalf("backend GETs = %d, waiters = %d", r.b.Calls("GET"), r.st.Snapshot().CoalescedWaiters)
	}
}

func TestCoalesceSetDuringTheFetch(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	r.b.Put("k", "old")
	entered1, entered2 := make(chan struct{}, 1), make(chan struct{}, 1)
	release1, release2 := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd != "GET" {
			return false
		}
		switch calls.Add(1) {
		case 1:
			entered1 <- struct{}{}
			<-release1
		case 2:
			entered2 <- struct{}{}
			<-release2
		}
		return false
	})

	leader1 := asyncGet(r.s, "k")
	<-entered1
	waiter1 := asyncGet(r.s, "k")
	waitFor(t, "the first waiter to join", func() bool { return r.st.Snapshot().CoalescedWaiters == 1 })

	if err := r.s.Set("k", "new"); err != nil {
		t.Fatal(err)
	}
	leader2 := asyncGet(r.s, "k")
	<-entered2
	if got := r.st.Snapshot().CoalescedWaiters; got != 1 {
		t.Fatalf("a Get after the SET joined the old fetch: waiters = %d", got)
	}

	close(release1)
	for name, ch := range map[string]chan getResult{"leader1": leader1, "waiter1": waiter1} {
		if got := result(t, ch); got.err != nil || got.value != "old" {
			t.Fatalf("%s should keep the value it was waiting for: %+v", name, got)
		}
	}

	waiter2 := asyncGet(r.s, "k")
	waitFor(t, "a Get to join the new fetch", func() bool { return r.st.Snapshot().CoalescedWaiters == 2 })
	close(release2)
	for name, ch := range map[string]chan getResult{"leader2": leader2, "waiter2": waiter2} {
		if got := result(t, ch); got.err != nil || got.value != "new" {
			t.Fatalf("%s: %+v, want new", name, got)
		}
	}
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2: the old fetch must not have removed the new entry", r.b.Calls("GET"))
	}
	if got := mustGet(t, r.s, "k"); got != "new" {
		t.Fatalf("cached value = %q, want new", got)
	}
}

func TestCoalesceSetTimeoutDetachesTheEntry(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	r.b.Put("k", "old")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "SET" {
			return true
		}
		if cmd == "GET" && calls.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		return false
	})
	leader := asyncGet(r.s, "k")
	<-entered
	waiter := asyncGet(r.s, "k")
	waitFor(t, "the waiter to join", func() bool { return r.st.Snapshot().CoalescedWaiters == 1 })

	if err := r.s.Set("k", "new"); !errors.Is(err, ErrBackend) {
		t.Fatalf("Set = %v, want ErrBackend", err)
	}
	fresh := mustGet(t, r.s, "k")
	if r.st.Snapshot().CoalescedWaiters != 1 {
		t.Fatal("a Get after the timeout joined the old fetch")
	}
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2: the Get after the timeout starts its own fetch", r.b.Calls("GET"))
	}
	if fresh == "" {
		t.Fatal("empty value")
	}

	close(release)
	for name, ch := range map[string]chan getResult{"leader": leader, "waiter": waiter} {
		if got := result(t, ch); got.err != nil || got.value != "old" {
			t.Fatalf("%s should keep the value it was waiting for: %+v", name, got)
		}
	}

	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 2 {
		t.Fatal("the fresh fetch should have been cached")
	}
	r.clock.Advance(testTTL/10 + time.Millisecond)
	mustGet(t, r.s, "k")
	if r.b.Calls("GET") != 3 {
		t.Fatalf("backend GETs = %d, want 3: the fetch started after the timeout lives for 10 percent of the TTL", r.b.Calls("GET"))
	}
}

func TestCoalesceFailureRetriesThenGivesEveryoneAnError(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd != "GET" {
			return false
		}
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		return true
	})
	leader := asyncGet(r.s, "k")
	<-entered
	const waiters = 3
	chans := make([]chan getResult, waiters)
	for i := range chans {
		chans[i] = asyncGet(r.s, "k")
	}
	waitFor(t, "the waiters to join", func() bool { return r.st.Snapshot().CoalescedWaiters == waiters })
	close(release)
	for i, ch := range append([]chan getResult{leader}, chans...) {
		if got := result(t, ch); !errors.Is(got.err, ErrBackend) {
			t.Fatalf("request %d: %+v, want ErrBackend", i, got)
		}
	}
	if r.b.Calls("GET") != testAttempts || r.st.Snapshot().BackendCalls != testAttempts {
		t.Fatalf("backend GETs = %d, BackendCalls = %d, want %d attempts", r.b.Calls("GET"), r.st.Snapshot().BackendCalls, testAttempts)
	}

	r.b.SetHook(nil)
	if got := mustGet(t, r.s, "k"); got != "v:k" {
		t.Fatalf("Get after the failure = %q: the failed entry should have been removed", got)
	}
}

func TestCoalesceLeaderRetryRecoversFromOneFailure(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	var calls atomic.Int32
	r.b.SetHook(func(cmd string, args []string) bool {
		return cmd == "GET" && calls.Add(1) == 1
	})
	if got := mustGet(t, r.s, "k"); got != "v:k" {
		t.Fatalf("Get = %q", got)
	}
	if r.b.Calls("GET") != 2 {
		t.Fatalf("backend GETs = %d, want 2", r.b.Calls("GET"))
	}
}

func TestWaiterGivesUpAtItsBound(t *testing.T) {
	r := newRig(t, options{coalesce: true})
	r.s.cfg.WaiterBound = 100 * time.Millisecond
	f := &flight{done: make(chan struct{})}
	r.s.mu.Lock()
	r.s.inflight["k"] = f
	r.s.mu.Unlock()
	start := time.Now()
	_, _, err := r.s.Get("k")
	if !errors.Is(err, ErrBackend) {
		t.Fatalf("Get = %v, want ErrBackend", err)
	}
	if elapsed := time.Since(start); elapsed < 90*time.Millisecond || elapsed > time.Second {
		t.Fatalf("waited %s, want about 100ms", elapsed)
	}
	if r.b.Calls("GET") != 0 {
		t.Fatal("a waiter timing out must not start a backend call")
	}
}

func TestNotesAreRemovedAfterEveryFetch(t *testing.T) {
	r := newRig(t, options{})
	for i := 0; i < 5; i++ {
		mustGet(t, r.s, "k")
		r.clock.Advance(testTTL + time.Second)
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if len(r.s.notes) != 0 {
		t.Fatalf("%d keys still have notes", len(r.s.notes))
	}
}

func TestInsertAdmitsWhenCacheHasRoom(t *testing.T) {
	r := newRig(t, options{tinylfu: true, capacity: 2})
	r.b.Put("a", "va")
	if _, _, err := r.s.Get("a"); err != nil {
		t.Fatal(err)
	}
	if !r.s.cache.Contains("a") {
		t.Fatal("expected a to be cached, cache had room")
	}
}

func TestInsertRejectsColderCandidate(t *testing.T) {
	r := newRig(t, options{tinylfu: true, capacity: 1})
	r.b.Put("hot", "vhot")
	if _, _, err := r.s.Get("hot"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, _, err := r.s.Get("hot"); err != nil {
			t.Fatal(err)
		}
	}
	r.b.Put("cold", "vcold")
	if _, _, err := r.s.Get("cold"); err != nil {
		t.Fatal(err)
	}
	if r.s.cache.Contains("cold") {
		t.Fatal("cold candidate should have been rejected against a much hotter victim")
	}
	if !r.s.cache.Contains("hot") {
		t.Fatal("hot victim should still be cached")
	}
}

func TestInsertAdmitsHotterCandidate(t *testing.T) {
	r := newRig(t, options{tinylfu: true, capacity: 1})
	r.b.Put("cold", "vcold")
	if _, _, err := r.s.Get("cold"); err != nil {
		t.Fatal(err)
	}
	r.b.Put("hot", "vhot")
	for i := 0; i < 20; i++ {
		if _, _, err := r.s.Get("hot"); err != nil {
			t.Fatal(err)
		}
	}
	if !r.s.cache.Contains("hot") {
		t.Fatal("hot candidate should eventually win against a cold victim")
	}
}

func TestInsertBypassesCompareForExpiredVictim(t *testing.T) {
	r := newRig(t, options{tinylfu: true, capacity: 1})
	r.b.Put("old", "vold")
	if _, _, err := r.s.Get("old"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, _, err := r.s.Get("old"); err != nil {
			t.Fatal(err)
		}
	}
	r.clock.Advance(testTTL + time.Second)
	r.b.Put("new", "vnew")
	if _, _, err := r.s.Get("new"); err != nil {
		t.Fatal(err)
	}
	if !r.s.cache.Contains("new") {
		t.Fatal("new should replace an already-expired victim regardless of frequency")
	}
}

func TestHotkeyDetectOffByDefaultDoesNotCount(t *testing.T) {
	r := newRig(t, options{})
	r.b.Put("a", "va")
	for i := 0; i < 5; i++ {
		if _, _, err := r.s.Get("a"); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.s.WindowRequests(); got != 0 {
		t.Fatalf("WindowRequests() = %d, want 0 when hotkey detection is off", got)
	}
}

func TestHotkeyDetectCountsGetAndWrite(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true})
	r.b.Put("a", "va")
	if _, _, err := r.s.Get("a"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Set("a", "vb"); err != nil {
		t.Fatal(err)
	}
	if got := r.s.WindowRequests(); got != 2 {
		t.Fatalf("WindowRequests() = %d, want 2", got)
	}
}

func TestHotkeyHalveHalvesWindowRequestsAndNotebook(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true})
	r.b.Put("a", "va")
	for i := 0; i < 10; i++ {
		if _, _, err := r.s.Get("a"); err != nil {
			t.Fatal(err)
		}
	}
	before := r.s.WindowRequests()
	r.s.Halve()
	after := r.s.WindowRequests()
	if after != before/2 {
		t.Fatalf("WindowRequests() after Halve = %d, want %d", after, before/2)
	}
}

func TestEarlyRefreshFiresInBackgroundAndUpdatesValueWithoutBlocking(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true, earlyRefresh: true})
	r.b.Put("k", "v1")
	if got := mustGet(t, r.s, "k"); got != "v1" {
		t.Fatalf("Get(k) = %q, want v1", got)
	}
	r.hot.set("k")
	r.clock.Advance(9 * time.Second)
	r.b.Put("k", "v2")

	got, found, err := r.s.Get("k")
	if err != nil || !found || got != "v1" {
		t.Fatalf("Get(k) = %q, %v, %v, want (v1, true, nil): early refresh must still return the cached value", got, found, err)
	}
	waitFor(t, "the background refresh to call the backend", func() bool {
		return r.b.Calls("GET") == 2
	})
	waitFor(t, "the refreshed value to land in the cache", func() bool {
		v, found, err := r.s.Get("k")
		return err == nil && found && v == "v2"
	})
}

func TestEarlyRefreshSkipsKeyThatIsNotHot(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true, earlyRefresh: true})
	r.b.Put("k", "v1")
	mustGet(t, r.s, "k")
	r.clock.Advance(9 * time.Second)
	r.b.Put("k", "v2")

	if got := mustGet(t, r.s, "k"); got != "v1" {
		t.Fatalf("Get(k) = %q, want v1: a non-hot key must not be refreshed", got)
	}
	if calls := r.b.Calls("GET"); calls != 1 {
		t.Fatalf("backend GETs = %d, want 1", calls)
	}
}

func TestEarlyRefreshSkipsKeyFarFromExpiry(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true, earlyRefresh: true})
	r.b.Put("k", "v1")
	mustGet(t, r.s, "k")
	r.hot.set("k")
	r.clock.Advance(1 * time.Second)
	r.b.Put("k", "v2")

	if got := mustGet(t, r.s, "k"); got != "v1" {
		t.Fatalf("Get(k) = %q, want v1: a key with most of its TTL left must not be refreshed", got)
	}
	if calls := r.b.Calls("GET"); calls != 1 {
		t.Fatalf("backend GETs = %d, want 1", calls)
	}
}

func TestEarlyRefreshOffNeverTriggers(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true, earlyRefresh: false})
	r.b.Put("k", "v1")
	mustGet(t, r.s, "k")
	r.hot.set("k")
	r.clock.Advance(9 * time.Second)
	r.b.Put("k", "v2")

	if got := mustGet(t, r.s, "k"); got != "v1" {
		t.Fatalf("Get(k) = %q, want v1: early refresh is off", got)
	}
	if calls := r.b.Calls("GET"); calls != 1 {
		t.Fatalf("backend GETs = %d, want 1", calls)
	}
}

func TestEarlyRefreshDoesNotDuplicateWhileOneIsInFlight(t *testing.T) {
	r := newRig(t, options{hotkeyDetect: true, earlyRefresh: true})
	r.b.Put("k", "v1")
	mustGet(t, r.s, "k")
	r.hot.set("k")
	r.clock.Advance(9 * time.Second)
	r.b.Put("k", "v2")

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var first atomic.Bool
	r.b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" && first.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return false
	})

	got, found, err := r.s.Get("k")
	if err != nil || !found || got != "v1" {
		t.Fatalf("Get(k) = %q, %v, %v, want (v1, true, nil)", got, found, err)
	}
	<-entered

	got, found, err = r.s.Get("k")
	if err != nil || !found || got != "v1" {
		t.Fatalf("second Get(k) = %q, %v, %v, want (v1, true, nil): must not block on the in-flight refresh", got, found, err)
	}
	close(release)

	waitFor(t, "the refreshed value to land in the cache", func() bool {
		v, found, err := r.s.Get("k")
		return err == nil && found && v == "v2"
	})
	if calls := r.b.Calls("GET"); calls != 2 {
		t.Fatalf("backend GETs = %d, want 2: the second Get must not have fired its own refresh", calls)
	}
}
