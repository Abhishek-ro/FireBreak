package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	bucketMs      = 100
	keyShardCount = 256
	maxBulk       = 64 << 20
	topKeysShown  = 20
)

var errProto = errors.New("protocol error")

type keyShard struct {
	mu sync.Mutex
	m  map[string]int64
}

type server struct {
	latency   time.Duration
	jitter    time.Duration
	sem       chan struct{}
	valueSize int

	storeMu sync.RWMutex
	store   map[string][]byte

	gets, sets, dels atomic.Int64
	inflight         atomic.Int64
	maxInflight      atomic.Int64
	shards           [keyShardCount]keyShard

	tlMu     sync.Mutex
	tlOrigin time.Time
	tlAll    []int64
	tlWatch  []int64

	watchMu       sync.RWMutex
	watchKey      string
	watchCalls    atomic.Int64
	watchInflight atomic.Int64
	watchMax      atomic.Int64

	startedAt time.Time
}

type keyCount struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type statsOut struct {
	TotalCalls       int64      `json:"total_calls"`
	Gets             int64      `json:"gets"`
	Sets             int64      `json:"sets"`
	Dels             int64      `json:"dels"`
	UniqueKeys       int        `json:"unique_keys"`
	Inflight         int64      `json:"inflight"`
	MaxInflight      int64      `json:"max_inflight"`
	WatchKey         string     `json:"watch_key"`
	WatchCalls       int64      `json:"watch_calls"`
	WatchMaxInflight int64      `json:"watch_max_inflight"`
	SinceResetMs     int64      `json:"since_reset_ms"`
	TopKeys          []keyCount `json:"top_keys"`
}

type timelineOut struct {
	BucketMs int     `json:"bucket_ms"`
	All      []int64 `json:"all"`
	Watch    []int64 `json:"watch"`
}

func newServer(latency, jitter time.Duration, maxConc, valueSize int) *server {
	s := &server{
		latency:   latency,
		jitter:    jitter,
		valueSize: valueSize,
		store:     make(map[string][]byte),
		startedAt: time.Now(),
		tlOrigin:  time.Now(),
	}
	if maxConc > 0 {
		s.sem = make(chan struct{}, maxConc)
	}
	for i := range s.shards {
		s.shards[i].m = make(map[string]int64)
	}
	return s
}

func shardOf(key string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return int(h % keyShardCount)
}

func updateMax(a *atomic.Int64, v int64) {
	for {
		cur := a.Load()
		if v <= cur || a.CompareAndSwap(cur, v) {
			return
		}
	}
}

func (s *server) record(key string) bool {
	sh := &s.shards[shardOf(key)]
	sh.mu.Lock()
	sh.m[key]++
	sh.mu.Unlock()

	s.watchMu.RLock()
	isWatch := s.watchKey != "" && key == s.watchKey
	s.watchMu.RUnlock()
	if isWatch {
		s.watchCalls.Add(1)
	}

	s.tlMu.Lock()
	idx := int(time.Since(s.tlOrigin) / (bucketMs * time.Millisecond))
	if idx < 0 {
		idx = 0
	}
	for len(s.tlAll) <= idx {
		s.tlAll = append(s.tlAll, 0)
		s.tlWatch = append(s.tlWatch, 0)
	}
	s.tlAll[idx]++
	if isWatch {
		s.tlWatch[idx]++
	}
	s.tlMu.Unlock()
	return isWatch
}

func (s *server) call(keys []string, work func()) {
	watched := false
	for _, k := range keys {
		if s.record(k) {
			watched = true
		}
	}
	updateMax(&s.maxInflight, s.inflight.Add(1))
	if watched {
		updateMax(&s.watchMax, s.watchInflight.Add(1))
	}
	if s.sem != nil {
		s.sem <- struct{}{}
	}
	d := s.latency
	if s.jitter > 0 {
		d += time.Duration(rand.Int63n(int64(s.jitter) + 1))
	}
	if d > 0 {
		time.Sleep(d)
	}
	work()
	if s.sem != nil {
		<-s.sem
	}
	if watched {
		s.watchInflight.Add(-1)
	}
	s.inflight.Add(-1)
}

func (s *server) synth(key string) []byte {
	b := make([]byte, s.valueSize)
	n := copy(b, "v:"+key+":")
	for i := n; i < len(b); i++ {
		b[i] = 'x'
	}
	return b
}

func (s *server) reset() {
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		sh.m = make(map[string]int64)
		sh.mu.Unlock()
	}
	s.gets.Store(0)
	s.sets.Store(0)
	s.dels.Store(0)
	s.tlMu.Lock()
	s.tlOrigin = time.Now()
	s.tlAll = nil
	s.tlWatch = nil
	s.tlMu.Unlock()
	s.watchCalls.Store(0)
	s.maxInflight.Store(s.inflight.Load())
	s.watchMax.Store(s.watchInflight.Load())
}

func (s *server) stats() statsOut {
	var uniq int
	var all []keyCount
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		uniq += len(sh.m)
		for k, c := range sh.m {
			all = append(all, keyCount{k, c})
		}
		sh.mu.Unlock()
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Count > all[j].Count })
	if len(all) > topKeysShown {
		all = all[:topKeysShown]
	}
	s.watchMu.RLock()
	wk := s.watchKey
	s.watchMu.RUnlock()
	s.tlMu.Lock()
	since := time.Since(s.tlOrigin).Milliseconds()
	s.tlMu.Unlock()
	g, st, d := s.gets.Load(), s.sets.Load(), s.dels.Load()
	return statsOut{
		TotalCalls:       g + st + d,
		Gets:             g,
		Sets:             st,
		Dels:             d,
		UniqueKeys:       uniq,
		Inflight:         s.inflight.Load(),
		MaxInflight:      s.maxInflight.Load(),
		WatchKey:         wk,
		WatchCalls:       s.watchCalls.Load(),
		WatchMaxInflight: s.watchMax.Load(),
		SinceResetMs:     since,
		TopKeys:          all,
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(line, "\r\n"), nil
}

func readCommand(r *bufio.Reader) ([][]byte, error) {
	line, err := readLine(r)
	if err != nil {
		return nil, err
	}
	if len(line) == 0 {
		return nil, nil
	}
	if line[0] != '*' {
		return bytes.Fields(line), nil
	}
	n, err := strconv.Atoi(string(line[1:]))
	if err != nil || n < 0 || n > 1024 {
		return nil, errProto
	}
	args := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		l, err := readLine(r)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 || l[0] != '$' {
			return nil, errProto
		}
		size, err := strconv.Atoi(string(l[1:]))
		if err != nil || size < 0 || size > maxBulk {
			return nil, errProto
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, buf[:size])
	}
	return args, nil
}

func writeBulk(w *bufio.Writer, b []byte) {
	w.WriteByte('$')
	w.WriteString(strconv.Itoa(len(b)))
	w.WriteString("\r\n")
	w.Write(b)
	w.WriteString("\r\n")
}

func (s *server) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReaderSize(conn, 64<<10)
	w := bufio.NewWriterSize(conn, 64<<10)
	for {
		args, err := readCommand(r)
		if err != nil {
			if errors.Is(err, errProto) {
				w.WriteString("-ERR protocol error\r\n")
				w.Flush()
			}
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(string(args[0]))
		switch cmd {
		case "PING":
			w.WriteString("+PONG\r\n")
		case "GET":
			if len(args) != 2 {
				w.WriteString("-ERR wrong number of arguments for 'get' command\r\n")
				break
			}
			key := string(args[1])
			s.gets.Add(1)
			s.call([]string{key}, func() {
				s.storeMu.RLock()
				v, ok := s.store[key]
				s.storeMu.RUnlock()
				if !ok {
					v = s.synth(key)
				}
				writeBulk(w, v)
			})
		case "SET":
			if len(args) < 3 {
				w.WriteString("-ERR wrong number of arguments for 'set' command\r\n")
				break
			}
			key := string(args[1])
			val := append([]byte(nil), args[2]...)
			s.sets.Add(1)
			s.call([]string{key}, func() {
				s.storeMu.Lock()
				s.store[key] = val
				s.storeMu.Unlock()
				w.WriteString("+OK\r\n")
			})
		case "DEL":
			if len(args) < 2 {
				w.WriteString("-ERR wrong number of arguments for 'del' command\r\n")
				break
			}
			keys := make([]string, 0, len(args)-1)
			for _, a := range args[1:] {
				keys = append(keys, string(a))
			}
			s.dels.Add(1)
			s.call(keys, func() {
				s.storeMu.Lock()
				for _, k := range keys {
					delete(s.store, k)
				}
				s.storeMu.Unlock()
				w.WriteString(":" + strconv.Itoa(len(keys)) + "\r\n")
			})
		case "SELECT", "FLUSHALL", "FLUSHDB":
			if cmd != "SELECT" {
				s.storeMu.Lock()
				s.store = make(map[string][]byte)
				s.storeMu.Unlock()
			}
			w.WriteString("+OK\r\n")
		case "DBSIZE":
			s.storeMu.RLock()
			n := len(s.store)
			s.storeMu.RUnlock()
			w.WriteString(":" + strconv.Itoa(n) + "\r\n")
		case "CONFIG", "COMMAND":
			w.WriteString("*0\r\n")
		case "INFO":
			writeBulk(w, []byte("# fakebackend\r\n"))
		case "QUIT":
			w.WriteString("+OK\r\n")
			w.Flush()
			return
		default:
			w.WriteString("-ERR unknown command '" + strings.ToLower(string(args[0])) + "'\r\n")
		}
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return
			}
		}
	}
}

func (s *server) adminMux() *http.ServeMux {
	mux := http.NewServeMux()
	writeJSON := func(rw http.ResponseWriter, v interface{}) {
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(v)
	}
	mux.HandleFunc("/healthz", func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte("ok"))
	})
	mux.HandleFunc("/stats", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, s.stats())
	})
	mux.HandleFunc("/reset", func(rw http.ResponseWriter, r *http.Request) {
		s.reset()
		writeJSON(rw, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/watch", func(rw http.ResponseWriter, r *http.Request) {
		s.watchMu.Lock()
		s.watchKey = r.URL.Query().Get("key")
		s.watchMu.Unlock()
		s.watchCalls.Store(0)
		s.watchMax.Store(s.watchInflight.Load())
		writeJSON(rw, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/timeline", func(rw http.ResponseWriter, r *http.Request) {
		s.tlMu.Lock()
		out := timelineOut{
			BucketMs: bucketMs,
			All:      append([]int64{}, s.tlAll...),
			Watch:    append([]int64{}, s.tlWatch...),
		}
		s.tlMu.Unlock()
		writeJSON(rw, out)
	})
	return mux
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7000", "RESP listen address")
	admin := flag.String("admin", "127.0.0.1:7001", "admin HTTP listen address")
	latency := flag.Duration("latency", 10*time.Millisecond, "base latency per call")
	jitter := flag.Duration("jitter", 2*time.Millisecond, "random extra latency, uniform in [0, jitter]")
	maxConc := flag.Int("max-concurrency", 0, "max calls served at once, 0 means unlimited")
	valueSize := flag.Int("value-size", 128, "size in bytes of generated values")
	flag.Parse()

	s := newServer(*latency, *jitter, *maxConc, *valueSize)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	go func() {
		if err := http.ListenAndServe(*admin, s.adminMux()); err != nil {
			log.Fatalf("admin: %v", err)
		}
	}()
	fmt.Printf("fakebackend resp=%s admin=%s latency=%s jitter=%s max-concurrency=%d\n",
		*listen, *admin, *latency, *jitter, *maxConc)
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		go s.handle(conn)
	}
}
