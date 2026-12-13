package shard

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"firebreak/internal/cache"
	"firebreak/internal/pool"
	"firebreak/internal/resp"
	"firebreak/internal/stats"
)

var ErrBackend = errors.New("backend unavailable")

type HotKeys interface {
	Contains(key string) bool
}

type Config struct {
	Capacity     int
	TTL          time.Duration
	Window       time.Duration
	MarksCap     int
	Coalesce     bool
	Attempts     int
	WaiterBound  time.Duration
	TinyLFU      bool
	HotkeyDetect bool
	HotkeyLines  int
	EarlyRefresh bool
	Now          func() time.Time
}

type note struct {
	stale bool
	short bool
}

type flight struct {
	done    chan struct{}
	value   string
	found   bool
	err     error
	refresh bool
}

type Shard struct {
	cfg      Config
	pool     *pool.Pool
	stats    *stats.Stats
	cache    *cache.Cache
	marks    *cache.Marks
	sketch   *cache.Sketch
	notebook *cache.Notebook

	mu         sync.Mutex
	notes      map[string]map[uint64]*note
	nextID     uint64
	inflight   map[string]*flight
	hotSet     HotKeys
	windowReqs atomic.Int64
}

func New(cfg Config, p *pool.Pool, st *stats.Stats, hk HotKeys) (*Shard, error) {
	if p == nil || st == nil {
		return nil, errors.New("shard needs a pool and stats")
	}
	if cfg.TTL <= 0 {
		return nil, fmt.Errorf("shard ttl must be positive, got %s", cfg.TTL)
	}
	if cfg.Window <= 0 {
		return nil, fmt.Errorf("shard untrusted window must be positive, got %s", cfg.Window)
	}
	if cfg.Attempts < 1 {
		return nil, fmt.Errorf("shard attempts must be at least 1, got %d", cfg.Attempts)
	}
	if cfg.WaiterBound <= 0 {
		return nil, fmt.Errorf("shard waiter bound must be positive, got %s", cfg.WaiterBound)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c, err := cache.New(cfg.Capacity, cfg.Now)
	if err != nil {
		return nil, err
	}
	m, err := cache.NewMarks(cfg.MarksCap)
	if err != nil {
		return nil, err
	}
	return &Shard{
		cfg:      cfg,
		pool:     p,
		stats:    st,
		cache:    c,
		marks:    m,
		sketch:   cache.NewSketch(cfg.Capacity),
		notebook: cache.NewNotebook(cfg.HotkeyLines),
		notes:    make(map[string]map[uint64]*note),
		inflight: make(map[string]*flight),
		hotSet:   hk,
	}, nil
}

func (s *Shard) Get(key string) (string, bool, error) {
	s.mu.Lock()
	if s.cfg.TinyLFU {
		s.sketch.Add(key)
	}
	if s.cfg.HotkeyDetect {
		s.notebook.Hit(key)
		s.windowReqs.Add(1)
	}
	if v, ok := s.cache.Get(key); ok {
		s.stats.Hits.Add(1)
		s.triggerEarlyRefresh(key)
		s.mu.Unlock()
		return v, true, nil
	}
	s.stats.Misses.Add(1)
	if !s.cfg.Coalesce {
		s.mu.Unlock()
		return s.fetch(key, false)
	}
	if f, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		s.stats.CoalescedWaiters.Add(1)
		return s.wait(f)
	}
	f := &flight{done: make(chan struct{})}
	s.inflight[key] = f
	s.mu.Unlock()
	return s.lead(key, f)
}

func (s *Shard) Set(key, value string) error {
	reply, err := s.write(key, "SET", key, value)
	if err != nil {
		return err
	}
	if reply.Kind != '+' {
		return ErrBackend
	}
	return nil
}

func (s *Shard) Del(key string) (int64, error) {
	reply, err := s.write(key, "DEL", key)
	if err != nil {
		return 0, err
	}
	if reply.Kind != ':' {
		return 0, ErrBackend
	}
	return reply.Int, nil
}

func (s *Shard) lead(key string, f *flight) (string, bool, error) {
	var (
		value string
		found bool
		err   error
	)
	for i := 0; i < s.cfg.Attempts; i++ {
		value, found, err = s.fetch(key, f.refresh)
		if err == nil {
			break
		}
	}
	s.mu.Lock()
	f.value, f.found, f.err = value, found, err
	if s.inflight[key] == f {
		delete(s.inflight, key)
	}
	s.mu.Unlock()
	close(f.done)
	return value, found, err
}

func (s *Shard) wait(f *flight) (string, bool, error) {
	timer := time.NewTimer(s.cfg.WaiterBound)
	defer timer.Stop()
	select {
	case <-f.done:
		return f.value, f.found, f.err
	case <-timer.C:
		return "", false, ErrBackend
	}
}

func (s *Shard) fetch(key string, refresh bool) (string, bool, error) {
	c, err := s.pool.Acquire()
	if err != nil {
		return "", false, ErrBackend
	}
	s.mu.Lock()
	id, n := s.addNote(key)
	s.mu.Unlock()
	s.stats.BackendCalls.Add(1)
	reply, err := c.Do("GET", key)
	if err != nil {
		s.pool.Discard(c)
		s.mu.Lock()
		s.dropNote(key, id)
		s.mu.Unlock()
		return "", false, ErrBackend
	}
	s.pool.Release(c)
	if reply.Kind != '$' {
		s.mu.Lock()
		s.dropNote(key, id)
		s.mu.Unlock()
		return "", false, ErrBackend
	}
	s.mu.Lock()
	s.dropNote(key, id)
	if !n.stale && !reply.Null {
		s.insert(key, reply.Str, n.short, refresh, false)
	}
	s.mu.Unlock()
	return reply.Str, !reply.Null, nil
}

func (s *Shard) write(key string, args ...string) (resp.Reply, error) {
	s.mu.Lock()
	if s.cfg.TinyLFU {
		s.sketch.Add(key)
	}
	if s.cfg.HotkeyDetect {
		s.notebook.Hit(key)
		s.windowReqs.Add(1)
	}
	s.mu.Unlock()
	c, err := s.pool.Acquire()
	if err != nil {
		return resp.Reply{}, ErrBackend
	}
	s.stats.BackendCalls.Add(1)
	reply, err := c.Do(args...)
	if err != nil {
		s.pool.Discard(c)
		s.mu.Lock()
		s.invalidate(key)
		s.marks.Mark(key, s.cfg.Now().Add(s.cfg.Window))
		s.mu.Unlock()
		return resp.Reply{}, ErrBackend
	}
	s.pool.Release(c)
	if reply.Kind == '-' {
		return resp.Reply{}, ErrBackend
	}
	s.mu.Lock()
	s.invalidate(key)
	s.mu.Unlock()
	return reply, nil
}

func (s *Shard) invalidate(key string) {
	for _, n := range s.notes[key] {
		n.stale = true
	}
	s.cache.Delete(key)
	delete(s.inflight, key)
}

func (s *Shard) addNote(key string) (uint64, *note) {
	s.nextID++
	n := &note{short: s.marks.Untrusted(key, s.cfg.Now())}
	m := s.notes[key]
	if m == nil {
		m = make(map[uint64]*note)
		s.notes[key] = m
	}
	m[s.nextID] = n
	return s.nextID, n
}

func (s *Shard) dropNote(key string, id uint64) {
	m := s.notes[key]
	delete(m, id)
	if len(m) == 0 {
		delete(s.notes, key)
	}
}

func (s *Shard) insert(key, value string, short, refresh, bypassAdmission bool) {
	ttl := s.cfg.TTL
	if short || s.marks.Untrusted(key, s.cfg.Now()) {
		ttl = max(ttl/10, time.Nanosecond)
	}
	if !bypassAdmission && s.cfg.TinyLFU && !s.cache.Contains(key) {
		if victim, expired, full := s.cache.Victim(); full && !expired && s.sketch.Estimate(victim) >= s.sketch.Estimate(key) {
			return
		}
	}
	if refresh {
		s.cache.Refresh(key, value, ttl)
		return
	}
	s.cache.Set(key, value, ttl)
}

func (s *Shard) isHot(key string) bool {
	if s.hotSet == nil {
		return false
	}
	return s.hotSet.Contains(key)
}

func (s *Shard) NotebookCount(key string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notebook.Count(key)
}

func (s *Shard) NotebookKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notebook.Keys()
}

func (s *Shard) PeekValue(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cache.Get(key)
}

func (s *Shard) AdoptCopy(key, value string) {
	s.mu.Lock()
	id, n := s.addNote(key)
	s.mu.Unlock()

	s.mu.Lock()
	s.dropNote(key, id)
	if !n.stale {
		s.insert(key, value, n.short, false, true)
	}
	s.mu.Unlock()
}

func (s *Shard) Invalidate(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidate(key)
}

func (s *Shard) triggerEarlyRefresh(key string) {
	if !s.cfg.EarlyRefresh || !s.isHot(key) {
		return
	}
	if _, ok := s.inflight[key]; ok {
		return
	}
	exp, ok := s.cache.ExpiresAt(key)
	if !ok {
		return
	}
	if exp.Sub(s.cfg.Now()) > s.cfg.TTL/5 {
		return
	}
	f := &flight{done: make(chan struct{}), refresh: true}
	s.inflight[key] = f
	go func() {
		_, _, _ = s.lead(key, f)
	}()
}

func (s *Shard) WindowRequests() int64 {
	return s.windowReqs.Load()
}

func (s *Shard) Halve() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notebook.Halve()
	s.windowReqs.Store(s.windowReqs.Load() / 2)
}
