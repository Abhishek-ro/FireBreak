package testutil

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"

	"firebreak/internal/resp"
)

type Backend struct {
	Addr string

	mu    sync.Mutex
	ln    net.Listener
	data  map[string]string
	calls map[string]int
	conns []net.Conn
	hook  func(cmd string, args []string) bool
}

func StartBackend(t testing.TB) *Backend {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	b := &Backend{
		Addr:  ln.Addr().String(),
		ln:    ln,
		data:  make(map[string]string),
		calls: make(map[string]int),
	}
	go b.acceptLoop()
	t.Cleanup(b.Close)
	return b
}

func (b *Backend) Close() {
	b.ln.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.Close()
	}
}

func (b *Backend) SetHook(h func(cmd string, args []string) bool) {
	b.mu.Lock()
	b.hook = h
	b.mu.Unlock()
}

func (b *Backend) Put(key, value string) {
	b.mu.Lock()
	b.data[key] = value
	b.mu.Unlock()
}

func (b *Backend) Value(key string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.data[key]
	return v, ok
}

func (b *Backend) Calls(cmd string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[cmd]
}

func (b *Backend) Conns() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.conns)
}

func (b *Backend) acceptLoop() {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		b.conns = append(b.conns, c)
		b.mu.Unlock()
		go b.serve(c)
	}
}

func (b *Backend) serve(c net.Conn) {
	defer c.Close()
	r := resp.NewReader(c, 1<<20)
	w := bufio.NewWriter(c)
	for {
		args, err := r.ReadRequest()
		if err != nil {
			return
		}
		cmd := strings.ToUpper(args[0])
		b.mu.Lock()
		b.calls[cmd]++
		hook := b.hook
		value := ""
		if cmd == "GET" {
			v, ok := b.data[args[1]]
			if !ok {
				v = "v:" + args[1]
			}
			value = v
		}
		b.mu.Unlock()
		if hook != nil && hook(cmd, args) {
			return
		}
		switch cmd {
		case "GET":
			resp.WriteBulk(w, value)
		case "SET":
			b.Put(args[1], args[2])
			resp.WriteSimple(w, "OK")
		case "DEL":
			b.mu.Lock()
			delete(b.data, args[1])
			b.mu.Unlock()
			resp.WriteInt(w, 1)
		case "PING":
			resp.WriteSimple(w, "PONG")
		default:
			resp.WriteError(w, "ERR unknown command")
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}
