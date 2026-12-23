package proxy

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"firebreak/internal/hash"
	"firebreak/internal/pool"
	"firebreak/internal/resp"
	"firebreak/internal/shard"
	"firebreak/internal/stats"
)

type Config struct {
	Backend         string
	TTL             time.Duration
	CacheSize       int
	Shards          int
	Coalesce        bool
	MaxRequestSize  int
	PoolSize        int
	PoolMaxWait     time.Duration
	BackendTimeout  time.Duration
	IdleTimeout     time.Duration
	RequestDeadline time.Duration
	Attempts        int
	TinyLFU         bool
	HotkeyDetect    bool
	HotkeyLines     int
	HotkeyShare     float64
	HotkeyTick      time.Duration
	HotkeyWindow    time.Duration
	EarlyRefresh    bool
	ReplicateHot    bool
	Now             func() time.Time
}

func DefaultConfig() Config {
	return Config{
		TTL:             60 * time.Second,
		CacheSize:       10000,
		Shards:          4,
		MaxRequestSize:  1 << 20,
		PoolSize:        256,
		PoolMaxWait:     5 * time.Second,
		BackendTimeout:  time.Second,
		IdleTimeout:     5 * time.Minute,
		RequestDeadline: 10 * time.Second,
		Attempts:        3,
		HotkeyLines:     250,
		HotkeyShare:     0.05,
		HotkeyTick:      time.Second,
		HotkeyWindow:    10 * time.Second,
	}
}

type Proxy struct {
	cfg           Config
	shards        []*shard.Shard
	stats         *stats.Stats
	hotHalveEvery int
	hotTickCount  int
	replicas      replicaTable
	replicasMu    sync.Mutex
	hotKeys       *hotKeyTable
}

func New(cfg Config) (*Proxy, error) {
	if cfg.Shards < 1 {
		return nil, fmt.Errorf("shards must be at least 1, got %d", cfg.Shards)
	}
	if cfg.CacheSize < cfg.Shards {
		return nil, fmt.Errorf("cache size %d is smaller than the number of shards %d", cfg.CacheSize, cfg.Shards)
	}
	if cfg.TTL <= 0 {
		return nil, fmt.Errorf("ttl must be positive, got %s", cfg.TTL)
	}
	if cfg.MaxRequestSize < 1 {
		return nil, fmt.Errorf("max request size must be at least 1, got %d", cfg.MaxRequestSize)
	}
	if cfg.IdleTimeout <= 0 || cfg.RequestDeadline <= 0 {
		return nil, errors.New("idle timeout and request deadline must be positive")
	}
	if cfg.Attempts < 1 {
		return nil, fmt.Errorf("attempts must be at least 1, got %d", cfg.Attempts)
	}
	if cfg.HotkeyDetect && cfg.HotkeyTick <= 0 {
		return nil, fmt.Errorf("hotkey tick must be positive, got %s", cfg.HotkeyTick)
	}
	if cfg.HotkeyDetect && cfg.HotkeyWindow <= 0 {
		return nil, fmt.Errorf("hotkey window must be positive, got %s", cfg.HotkeyWindow)
	}
	if cfg.HotkeyDetect && (cfg.HotkeyShare <= 0 || cfg.HotkeyShare > 1) {
		return nil, fmt.Errorf("hotkey share must be above 0 and at most 1, got %v", cfg.HotkeyShare)
	}
	st, err := stats.New(cfg.Shards)
	if err != nil {
		return nil, err
	}
	pl, err := pool.New(pool.Config{
		Addr:     cfg.Backend,
		Size:     cfg.PoolSize,
		MaxWait:  cfg.PoolMaxWait,
		Timeout:  cfg.BackendTimeout,
		MaxReply: cfg.MaxRequestSize,
	})
	if err != nil {
		return nil, err
	}
	window := cfg.BackendTimeout + cfg.BackendTimeout/2
	marksCap := cfg.PoolSize * ceilDiv(window, cfg.BackendTimeout)
	bound := time.Duration(cfg.Attempts) * (cfg.PoolMaxWait + 2*cfg.BackendTimeout)
	hk := &hotKeyTable{}
	shards := make([]*shard.Shard, cfg.Shards)
	for i, capacity := range splitCapacity(cfg.CacheSize, cfg.Shards) {
		shards[i], err = shard.New(shard.Config{
			Capacity:     capacity,
			TTL:          cfg.TTL,
			Window:       window,
			MarksCap:     marksCap,
			Coalesce:     cfg.Coalesce,
			Attempts:     cfg.Attempts,
			WaiterBound:  bound,
			TinyLFU:      cfg.TinyLFU,
			HotkeyDetect: cfg.HotkeyDetect,
			HotkeyLines:  cfg.HotkeyLines,
			EarlyRefresh: cfg.EarlyRefresh,
			Now:          cfg.Now,
		}, pl, st, hk)
		if err != nil {
			return nil, err
		}
	}
	halveEvery := 0
	if cfg.HotkeyDetect {
		halveEvery = int(cfg.HotkeyWindow / cfg.HotkeyTick)
		if halveEvery < 1 {
			halveEvery = 1
		}
	}
	return &Proxy{cfg: cfg, shards: shards, stats: st, hotHalveEvery: halveEvery, hotKeys: hk}, nil
}

func ceilDiv(a, b time.Duration) int {
	return int((a + b - 1) / b)
}

func splitCapacity(size, shards int) []int {
	out := make([]int, shards)
	base, extra := size/shards, size%shards
	for i := range out {
		out[i] = base
		if i < extra {
			out[i]++
		}
	}
	return out
}

func (p *Proxy) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go p.handle(c)
	}
}

func (p *Proxy) StatsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		snap := p.stats.Snapshot()
		hotSet := p.hotKeys.Load()
		hot := make([]string, 0, len(hotSet))
		for k := range hotSet {
			hot = append(hot, k)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statsBody{
			BackendCalls:     snap.BackendCalls,
			Hits:             snap.Hits,
			Misses:           snap.Misses,
			CoalescedWaiters: snap.CoalescedWaiters,
			PerShardRequests: snap.PerShardRequests,
			HotKeys:          hot,
		})
	})
	return mux
}

type statsBody struct {
	BackendCalls     int64    `json:"backend_calls"`
	Hits             int64    `json:"hits"`
	Misses           int64    `json:"misses"`
	CoalescedWaiters int64    `json:"coalesced_waiters"`
	PerShardRequests []int64  `json:"per_shard_requests"`
	HotKeys          []string `json:"hot_keys"`
}

func (p *Proxy) handle(c net.Conn) {
	defer c.Close()
	r := resp.NewReader(c, p.cfg.MaxRequestSize)
	w := bufio.NewWriter(c)
	for {
		c.SetReadDeadline(time.Now().Add(p.cfg.IdleTimeout))
		if err := r.Wait(); err != nil {
			return
		}
		c.SetReadDeadline(time.Now().Add(p.cfg.RequestDeadline))
		args, err := r.ReadRequest()
		c.SetWriteDeadline(time.Now().Add(p.cfg.RequestDeadline))
		if err != nil {
			if errors.Is(err, resp.ErrProtocol) || errors.Is(err, resp.ErrTooLarge) {
				resp.WriteError(w, "ERR protocol error")
				w.Flush()
			}
			return
		}
		p.dispatch(w, args)
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func (p *Proxy) dispatch(w *bufio.Writer, args []string) {
	switch strings.ToUpper(args[0]) {
	case "PING":
		switch len(args) {
		case 1:
			resp.WriteSimple(w, "PONG")
		case 2:
			resp.WriteBulk(w, args[1])
		default:
			wrongArgs(w, "ping")
		}
	case "GET":
		if len(args) != 2 {
			wrongArgs(w, "get")
			return
		}
		value, found, err := p.getValue(args[1])
		switch {
		case err != nil:
			resp.WriteError(w, "ERR "+err.Error())
		case !found:
			resp.WriteNull(w)
		default:
			resp.WriteBulk(w, value)
		}
	case "SET":
		if len(args) != 3 {
			wrongArgs(w, "set")
			return
		}
		err := p.route(args[1]).Set(args[1], args[2])
		p.clearReplicas(args[1])
		if err != nil {
			resp.WriteError(w, "ERR "+err.Error())
			return
		}
		resp.WriteSimple(w, "OK")
	case "DEL":
		if len(args) != 2 {
			wrongArgs(w, "del")
			return
		}
		n, err := p.route(args[1]).Del(args[1])
		p.clearReplicas(args[1])
		if err != nil {
			resp.WriteError(w, "ERR "+err.Error())
			return
		}
		resp.WriteInt(w, n)
	default:
		resp.WriteError(w, "ERR unknown command '"+strings.ToLower(args[0])+"'")
	}
}

func (p *Proxy) hotKeyTick() {
	p.hotTickCount++
	halve := p.hotHalveEvery > 0 && p.hotTickCount%p.hotHalveEvery == 0
	if halve {
		for _, sh := range p.shards {
			sh.Halve()
		}
	}
	var total int64
	for _, sh := range p.shards {
		total += sh.WindowRequests()
	}
	p.replicasMu.Lock()
	defer p.replicasMu.Unlock()
	replicas := p.replicas.Load()
	candidates := map[string]struct{}{}
	for _, sh := range p.shards {
		for _, k := range sh.NotebookKeys() {
			candidates[k] = struct{}{}
		}
	}
	newHot := hotKeySet{}
	if total > 0 && p.cfg.HotkeyShare > 0 {
		threshold := uint64(p.cfg.HotkeyShare * float64(total))
		for key := range candidates {
			count := p.mergedCount(key, replicas)
			if count >= threshold {
				newHot[key] = struct{}{}
			}
		}
	}
	p.hotKeys.Store(newHot)
	if !p.cfg.ReplicateHot {
		return
	}
	next := replicas
	changed := false
	for key := range newHot {
		if _, already := replicas[key]; already {
			continue
		}
		shards := p.startCopies(key)
		if shards == nil {
			continue
		}
		if !changed {
			next = cloneReplicaMap(replicas)
			changed = true
		}
		next[key] = shards
	}
	if changed {
		p.replicas.Store(next)
	}
}

func (p *Proxy) startCopies(key string) []int {
	home := hash.Shard(key, len(p.shards))
	value, ok := p.shards[home].PeekValue(key)
	if !ok {
		return nil
	}
	shards := []int{home}
	for i, sh := range p.shards {
		if i == home {
			continue
		}
		sh.AdoptCopy(key, value)
		shards = append(shards, i)
	}
	return shards
}

func (p *Proxy) getValue(key string) (string, bool, error) {
	home := hash.Shard(key, len(p.shards))
	shards := p.replicas.Load()[key]
	if len(shards) == 0 {
		p.stats.PerShardRequests[home].Add(1)
		return p.shards[home].Get(key)
	}
	idx := shards[rand.Intn(len(shards))]
	p.stats.PerShardRequests[idx].Add(1)
	value, found, err := p.shards[idx].Get(key)
	if err != nil || found || idx == home {
		return value, found, err
	}
	p.stats.PerShardRequests[home].Add(1)
	return p.shards[home].Get(key)
}

func (p *Proxy) clearReplicas(key string) {
	p.replicasMu.Lock()
	defer p.replicasMu.Unlock()
	replicas := p.replicas.Load()
	shards, ok := replicas[key]
	if !ok {
		return
	}
	home := hash.Shard(key, len(p.shards))
	for _, idx := range shards {
		if idx == home {
			continue
		}
		p.shards[idx].Invalidate(key)
	}
	next := cloneReplicaMap(replicas)
	delete(next, key)
	p.replicas.Store(next)
}

func (p *Proxy) mergedCount(key string, replicas replicaMap) uint64 {
	if shards, ok := replicas[key]; ok {
		var count uint64
		for _, idx := range shards {
			count += p.shards[idx].NotebookCount(key)
		}
		return count
	}
	home := hash.Shard(key, len(p.shards))
	return p.shards[home].NotebookCount(key)
}

func (p *Proxy) RunHotKeys(stop <-chan struct{}) {
	if !p.cfg.HotkeyDetect {
		return
	}
	ticker := time.NewTicker(p.cfg.HotkeyTick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.hotKeyTick()
		case <-stop:
			return
		}
	}
}

func (p *Proxy) route(key string) *shard.Shard {
	i := hash.Shard(key, len(p.shards))
	p.stats.PerShardRequests[i].Add(1)
	return p.shards[i]
}

func wrongArgs(w *bufio.Writer, cmd string) {
	resp.WriteError(w, "ERR wrong number of arguments for '"+cmd+"' command")
}
