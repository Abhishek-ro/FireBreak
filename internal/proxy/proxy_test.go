package proxy

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"firebreak/internal/hash"
	"firebreak/internal/resp"
	"firebreak/internal/testutil"
)

type client struct {
	c  net.Conn
	br *bufio.Reader
	bw *bufio.Writer
}

func (c *client) do(t *testing.T, args ...string) resp.Reply {
	t.Helper()
	c.send(args...)
	return c.read(t)
}

func (c *client) send(args ...string) {
	resp.WriteCommand(c.bw, args...)
	c.bw.Flush()
}

func (c *client) read(t *testing.T) resp.Reply {
	t.Helper()
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	r, err := resp.ReadReply(c.br, 1<<20)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	return r
}

func (c *client) expectClosed(t *testing.T) {
	t.Helper()
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.br.ReadByte(); err != io.EOF {
		t.Fatalf("expected the connection to be closed, got %v", err)
	}
}

type env struct {
	p  *Proxy
	b  *testutil.Backend
	ln net.Listener
}

func start(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	b := testutil.StartBackend(t)
	cfg := DefaultConfig()
	cfg.Backend = b.Addr
	cfg.TTL = 10 * time.Second
	cfg.CacheSize = 100
	cfg.PoolSize = 8
	cfg.PoolMaxWait = 500 * time.Millisecond
	cfg.BackendTimeout = 500 * time.Millisecond
	cfg.MaxRequestSize = 4096
	if mutate != nil {
		mutate(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go p.Serve(ln)
	return &env{p: p, b: b, ln: ln}
}

func (e *env) dial(t *testing.T) *client {
	t.Helper()
	c, err := net.Dial("tcp", e.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &client{c: c, br: bufio.NewReader(c), bw: bufio.NewWriter(c)}
}

func TestNewRejectsBadConfig(t *testing.T) {
	good := DefaultConfig()
	good.Backend = "127.0.0.1:1"
	for name, mutate := range map[string]func(*Config){
		"zero shards":              func(c *Config) { c.Shards = 0 },
		"cache smaller than shard": func(c *Config) { c.CacheSize = 3 },
		"ttl":                      func(c *Config) { c.TTL = 0 },
		"max request size":         func(c *Config) { c.MaxRequestSize = 0 },
		"idle timeout":             func(c *Config) { c.IdleTimeout = 0 },
		"request deadline":         func(c *Config) { c.RequestDeadline = 0 },
		"attempts":                 func(c *Config) { c.Attempts = 0 },
		"pool size":                func(c *Config) { c.PoolSize = 0 },
		"pool max wait":            func(c *Config) { c.PoolMaxWait = 0 },
		"backend timeout":          func(c *Config) { c.BackendTimeout = 0 },
		"hotkey tick":              func(c *Config) { c.HotkeyDetect = true; c.HotkeyTick = 0 },
		"hotkey window":            func(c *Config) { c.HotkeyDetect = true; c.HotkeyWindow = 0 },
		"hotkey share zero":        func(c *Config) { c.HotkeyDetect = true; c.HotkeyShare = 0 },
		"hotkey share above one":   func(c *Config) { c.HotkeyDetect = true; c.HotkeyShare = 5 },
	} {
		c := good
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := New(good); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestSplitCapacity(t *testing.T) {
	cases := []struct {
		size, shards int
		want         []int
	}{
		{10000, 4, []int{2500, 2500, 2500, 2500}},
		{10, 4, []int{3, 3, 2, 2}},
		{4, 4, []int{1, 1, 1, 1}},
		{7, 1, []int{7}},
	}
	for _, c := range cases {
		got := splitCapacity(c.size, c.shards)
		sum := 0
		for i, g := range got {
			sum += g
			if g != c.want[i] {
				t.Fatalf("splitCapacity(%d, %d) = %v, want %v", c.size, c.shards, got, c.want)
			}
		}
		if sum != c.size {
			t.Fatalf("splitCapacity(%d, %d) sums to %d", c.size, c.shards, sum)
		}
	}
}

func TestCeilDiv(t *testing.T) {
	cases := []struct{ a, b, want time.Duration }{
		{1500, 1000, 2},
		{1000, 1000, 1},
		{1001, 1000, 2},
		{10, 5, 2},
	}
	for _, c := range cases {
		if got := ceilDiv(c.a, c.b); time.Duration(got) != c.want {
			t.Fatalf("ceilDiv(%d, %d) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestCommands(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)

	if r := c.do(t, "PING"); r.Kind != '+' || r.Str != "PONG" {
		t.Fatalf("PING: %+v", r)
	}
	if r := c.do(t, "ping", "hello"); r.Kind != '$' || r.Str != "hello" {
		t.Fatalf("PING hello: %+v", r)
	}
	if r := c.do(t, "GET", "k"); r.Kind != '$' || r.Str != "v:k" {
		t.Fatalf("GET: %+v", r)
	}
	if r := c.do(t, "SET", "k", "new"); r.Kind != '+' || r.Str != "OK" {
		t.Fatalf("SET: %+v", r)
	}
	if v, _ := e.b.Value("k"); v != "new" {
		t.Fatalf("the SET did not reach the backend: %q", v)
	}
	if r := c.do(t, "get", "k"); r.Kind != '$' || r.Str != "new" {
		t.Fatalf("GET after SET: %+v", r)
	}
	if r := c.do(t, "DEL", "k"); r.Kind != ':' || r.Int != 1 {
		t.Fatalf("DEL: %+v", r)
	}
	if _, ok := e.b.Value("k"); ok {
		t.Fatal("the DEL did not reach the backend")
	}
	if r := c.do(t, "GET", "k"); r.Kind != '$' || r.Str != "v:k" {
		t.Fatalf("GET after DEL: %+v", r)
	}
}

func TestGetIsServedFromTheCache(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)
	for i := 0; i < 5; i++ {
		c.do(t, "GET", "k")
	}
	if e.b.Calls("GET") != 1 {
		t.Fatalf("backend GETs = %d, want 1", e.b.Calls("GET"))
	}
}

func TestBadCommandsKeepTheConnection(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)
	for _, args := range [][]string{
		{"NOPE"},
		{"GET"},
		{"GET", "a", "b"},
		{"SET", "a"},
		{"SET", "a", "b", "c"},
		{"DEL"},
		{"DEL", "a", "b"},
		{"PING", "a", "b"},
	} {
		if r := c.do(t, args...); r.Kind != '-' {
			t.Fatalf("%v: got %+v, want an error reply", args, r)
		}
	}
	if r := c.do(t, "PING"); r.Kind != '+' {
		t.Fatalf("the connection should still work: %+v", r)
	}
}

func TestInvalidRESPGetsAnErrorAndTheConnectionIsClosed(t *testing.T) {
	for name, raw := range map[string]string{
		"inline command":     "PING\r\n",
		"bad array count":    "*abc\r\n",
		"bad bulk type":      "*1\r\n+OK\r\n",
		"too many digits":    "*1\r\n$1234567890\r\n",
		"missing bulk crlf":  "*1\r\n$3\r\nabcXY",
		"oversized declared": "*2\r\n$3\r\nGET\r\n$100000\r\n",
	} {
		e := start(t, nil)
		c := e.dial(t)
		c.c.Write([]byte(raw))
		r := c.read(t)
		if r.Kind != '-' || !strings.Contains(r.Str, "protocol error") {
			t.Fatalf("%s: got %+v, want a protocol error", name, r)
		}
		c.expectClosed(t)
	}
}

func TestRequestSplitAcrossWritesIsHandled(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)
	raw := "*2\r\n$3\r\nGET\r\n$1\r\nk\r\n"
	for i := 0; i < len(raw); i++ {
		c.c.Write([]byte{raw[i]})
		time.Sleep(time.Millisecond)
	}
	if r := c.read(t); r.Kind != '$' || r.Str != "v:k" {
		t.Fatalf("got %+v", r)
	}
}

func TestPipelinedRequests(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)
	c.send("SET", "a", "1")
	c.send("GET", "a")
	c.send("PING")
	if r := c.read(t); r.Kind != '+' || r.Str != "OK" {
		t.Fatalf("first: %+v", r)
	}
	if r := c.read(t); r.Kind != '$' || r.Str != "1" {
		t.Fatalf("second: %+v", r)
	}
	if r := c.read(t); r.Kind != '+' || r.Str != "PONG" {
		t.Fatalf("third: %+v", r)
	}
}

func TestIdleConnectionIsClosed(t *testing.T) {
	e := start(t, func(c *Config) { c.IdleTimeout = 100 * time.Millisecond })
	c := e.dial(t)
	if r := c.do(t, "PING"); r.Kind != '+' {
		t.Fatal("PING failed")
	}
	c.expectClosed(t)
}

func TestStalledRequestClosesTheConnection(t *testing.T) {
	e := start(t, func(c *Config) { c.RequestDeadline = 100 * time.Millisecond })
	c := e.dial(t)
	c.c.Write([]byte("*2\r\n$3\r\nGET\r\n$5\r\nab"))
	c.expectClosed(t)
}

func TestSlowIdleClientIsNotAffectedByTheRequestDeadline(t *testing.T) {
	e := start(t, func(c *Config) { c.RequestDeadline = 100 * time.Millisecond })
	c := e.dial(t)
	time.Sleep(250 * time.Millisecond)
	if r := c.do(t, "PING"); r.Kind != '+' {
		t.Fatalf("PING after an idle gap: %+v", r)
	}
}

func TestBackendDownGivesAnErrorReply(t *testing.T) {
	e := start(t, nil)
	e.b.Close()
	c := e.dial(t)
	for _, args := range [][]string{{"GET", "k"}, {"SET", "k", "v"}, {"DEL", "k"}} {
		if r := c.do(t, args...); r.Kind != '-' {
			t.Fatalf("%v: got %+v, want an error reply", args, r)
		}
	}
	if r := c.do(t, "PING"); r.Kind != '+' {
		t.Fatal("the client connection should survive backend errors")
	}
}

func TestStatsEndpoint(t *testing.T) {
	e := start(t, func(c *Config) { c.Shards = 4 })
	c := e.dial(t)
	keys := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	want := make([]int64, 4)
	for _, k := range keys {
		c.do(t, "GET", k)
		c.do(t, "GET", k)
		want[hash.Shard(k, 4)] += 2
	}
	c.do(t, "SET", "a", "x")
	want[hash.Shard("a", 4)]++
	c.do(t, "PING")

	rec := httptest.NewRecorder()
	e.p.StatsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/stats", nil))
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"backend_calls", "hits", "misses", "coalesced_waiters", "per_shard_requests", "hot_keys"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("missing field %q in %s", field, rec.Body.String())
		}
	}
	var body struct {
		BackendCalls     int64    `json:"backend_calls"`
		Hits             int64    `json:"hits"`
		Misses           int64    `json:"misses"`
		CoalescedWaiters int64    `json:"coalesced_waiters"`
		PerShardRequests []int64  `json:"per_shard_requests"`
		HotKeys          []string `json:"hot_keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Hits != 8 || body.Misses != 8 || body.BackendCalls != 9 || body.CoalescedWaiters != 0 {
		t.Fatalf("stats = %+v", body)
	}
	if string(raw["hot_keys"]) != "[]" {
		t.Fatalf("hot_keys = %s, want []", raw["hot_keys"])
	}
	if len(body.PerShardRequests) != 4 {
		t.Fatalf("per_shard_requests has %d entries, want 4", len(body.PerShardRequests))
	}
	for i := range want {
		if body.PerShardRequests[i] != want[i] {
			t.Fatalf("per_shard_requests = %v, want %v", body.PerShardRequests, want)
		}
	}
}

func TestCoalesceFlag(t *testing.T) {
	for _, coalesce := range []bool{false, true} {
		t.Run(fmt.Sprintf("coalesce=%v", coalesce), func(t *testing.T) {
			e := start(t, func(c *Config) { c.Coalesce = coalesce })
			entered := make(chan struct{}, 64)
			release := make(chan struct{})
			e.b.SetHook(func(cmd string, args []string) bool {
				if cmd == "GET" {
					entered <- struct{}{}
					<-release
				}
				return false
			})
			const clients = 10
			done := make(chan error, clients)
			for i := 0; i < clients; i++ {
				c := e.dial(t)
				go func() {
					c.send("GET", "hot")
					c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
					r, err := resp.ReadReply(c.br, 1<<20)
					if err == nil && r.Str != "v:hot" {
						err = errors.New("wrong value " + r.Str)
					}
					done <- err
				}()
			}
			<-entered
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				snap := e.p.stats.Snapshot()
				if snap.Misses == clients {
					break
				}
				time.Sleep(2 * time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond)
			close(release)
			for i := 0; i < clients; i++ {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			want := clients
			if coalesce {
				want = 1
			}
			if got := e.b.Calls("GET"); got != want {
				t.Fatalf("backend GETs = %d, want %d", got, want)
			}
			if got := e.p.stats.Snapshot().CoalescedWaiters; coalesce && got != clients-1 || !coalesce && got != 0 {
				t.Fatalf("coalesced waiters = %d", got)
			}
		})
	}
}

func TestHotKeyTickFindsAndMergesHotKeyAcrossShards(t *testing.T) {
	e := start(t, func(c *Config) {
		c.HotkeyDetect = true
		c.HotkeyLines = 10
		c.HotkeyShare = 0.3
		c.HotkeyTick = time.Hour
		c.HotkeyWindow = 10 * time.Hour
	})
	c := e.dial(t)
	for i := 0; i < 20; i++ {
		c.do(t, "GET", "hot")
	}
	c.do(t, "GET", "cold")
	e.p.hotKeyTick()

	rec := httptest.NewRecorder()
	e.p.StatsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/stats", nil))
	var body struct {
		HotKeys []string `json:"hot_keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range body.HotKeys {
		if k == "hot" {
			found = true
		}
		if k == "cold" {
			t.Fatalf("cold should not be hot: %v", body.HotKeys)
		}
	}
	if !found {
		t.Fatalf("hot_keys = %v, want to contain \"hot\"", body.HotKeys)
	}
}

func TestHotKeyTickForgetsStaleHotKeyAsOthersKeepTraffic(t *testing.T) {
	e := start(t, func(c *Config) {
		c.HotkeyDetect = true
		c.HotkeyLines = 10
		c.HotkeyShare = 0.3
		c.HotkeyTick = time.Hour
		c.HotkeyWindow = 2 * time.Hour
	})
	c := e.dial(t)
	for i := 0; i < 20; i++ {
		c.do(t, "GET", "hot")
	}
	e.p.hotKeyTick()
	if !containsHotKey(e, "hot") {
		t.Fatal("hot should be flagged hot right after the burst")
	}
	for i := 0; i < 60; i++ {
		c.do(t, "GET", "steady")
		if i%2 == 1 {
			e.p.hotKeyTick()
		}
	}
	if containsHotKey(e, "hot") {
		t.Fatal("hot should have faded out after sustained unrelated traffic and repeated halving")
	}
}

func containsHotKey(e *env, key string) bool {
	rec := httptest.NewRecorder()
	e.p.StatsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/stats", nil))
	var body struct {
		HotKeys []string `json:"hot_keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		return false
	}
	for _, k := range body.HotKeys {
		if k == key {
			return true
		}
	}
	return false
}

func TestHotKeyDetectOffKeepsHotKeysEmptyUnderTraffic(t *testing.T) {
	e := start(t, nil)
	c := e.dial(t)
	for i := 0; i < 50; i++ {
		c.do(t, "GET", "hot")
	}
	if containsHotKey(e, "hot") {
		t.Fatal("hot_keys should stay empty when --hotkey-detect is off")
	}
}

func TestFailedWriteClearsReplicaCopies(t *testing.T) {
	for _, write := range [][]string{{"SET", "hot", "new"}, {"DEL", "hot"}} {
		t.Run(write[0], func(t *testing.T) {
			e := start(t, func(c *Config) {
				c.HotkeyDetect = true
				c.ReplicateHot = true
				c.HotkeyShare = 0.3
				c.HotkeyTick = time.Hour
				c.HotkeyWindow = 10 * time.Hour
			})
			e.b.Put("hot", "old")
			c := e.dial(t)
			for i := 0; i < 20; i++ {
				c.do(t, "GET", "hot")
			}
			e.p.hotKeyTick()
			if n := len(e.p.replicas.Load()["hot"]); n != 4 {
				t.Fatalf("hot is on %d shards, want 4", n)
			}
			e.b.SetHook(func(cmd string, args []string) bool {
				if cmd != write[0] {
					return false
				}
				e.b.Put(args[1], "new")
				return true
			})
			if r := c.do(t, write...); r.Kind != '-' {
				t.Fatalf("%s reply kind = %q, want an error", write[0], r.Kind)
			}
			for i := 0; i < 40; i++ {
				if r := c.do(t, "GET", "hot"); r.Str != "new" {
					t.Fatalf("GET %d after failed %s = %q, want \"new\"", i, write[0], r.Str)
				}
			}
		})
	}
}
