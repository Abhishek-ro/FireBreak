package shard

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"firebreak/internal/cache"
	"firebreak/internal/pool"
	"firebreak/internal/resp"
	"firebreak/internal/stats"
)

var ErrBackend = errors.New("backend unavailable")

type Config struct {
	Capacity    int
	TTL         time.Duration
	Window      time.Duration
	MarksCap    int
	Coalesce    bool
	Attempts    int
	WaiterBound time.Duration
	Now         func() time.Time
}

type note struct {
	stale bool
	short bool
}

type flight struct {
	done  chan struct{}
	value string
	found bool
	err   error
}

type Shard struct {
	cfg   Config
	pool  *pool.Pool
	stats *stats.Stats
	cache *cache.Cache
	marks *cache.Marks

	mu       sync.Mutex
	notes    map[string]map[uint64]*note
	nextID   uint64
	inflight map[string]*flight
}

func New(cfg Config, p *pool.Pool, st *stats.Stats) (*Shard, error) {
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
		notes:    make(map[string]map[uint64]*note),
		inflight: make(map[string]*flight),
	}, nil
}

func (s *Shard) Get(key string) (string, bool, error) {
	s.mu.Lock()
	if v, ok := s.cache.Get(key); ok {
		s.mu.Unlock()
		s.stats.Hits.Add(1)
		return v, true, nil
	}
	s.stats.Misses.Add(1)
	if !s.cfg.Coalesce {
		s.mu.Unlock()
		return s.fetch(key)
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
		value, found, err = s.fetch(key)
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

func (s *Shard) fetch(key string) (string, bool, error) {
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
		s.insert(key, reply.Str, n.short)
	}
	s.mu.Unlock()
	return reply.Str, !reply.Null, nil
}

func (s *Shard) write(key string, args ...string) (resp.Reply, error) {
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

func (s *Shard) insert(key, value string, short bool) {
	ttl := s.cfg.TTL
	if short || s.marks.Untrusted(key, s.cfg.Now()) {
		ttl = max(ttl/10, time.Nanosecond)
	}
	s.cache.Set(key, value, ttl)
}
