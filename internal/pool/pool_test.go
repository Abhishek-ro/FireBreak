package pool

import (
	"errors"
	"net"
	"testing"
	"time"

	"firebreak/internal/testutil"
)

func newPool(t *testing.T, b *testutil.Backend, size int, maxWait, timeout time.Duration) *Pool {
	t.Helper()
	p, err := New(Config{Addr: b.Addr, Size: size, MaxWait: maxWait, Timeout: timeout, MaxReply: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewRejectsBadConfig(t *testing.T) {
	good := Config{Addr: "127.0.0.1:1", Size: 1, MaxWait: time.Second, Timeout: time.Second, MaxReply: 1}
	for name, mutate := range map[string]func(*Config){
		"size":     func(c *Config) { c.Size = 0 },
		"max wait": func(c *Config) { c.MaxWait = 0 },
		"timeout":  func(c *Config) { c.Timeout = 0 },
		"reply":    func(c *Config) { c.MaxReply = 0 },
	} {
		c := good
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestDoRoundTrip(t *testing.T) {
	b := testutil.StartBackend(t)
	p := newPool(t, b, 2, time.Second, time.Second)
	c, err := p.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release(c)
	reply, err := c.Do("GET", "k")
	if err != nil || reply.Kind != '$' || reply.Str != "v:k" {
		t.Fatalf("GET: %+v, %v", reply, err)
	}
	reply, err = c.Do("SET", "k", "x")
	if err != nil || reply.Kind != '+' {
		t.Fatalf("SET: %+v, %v", reply, err)
	}
	reply, err = c.Do("DEL", "k")
	if err != nil || reply.Kind != ':' || reply.Int != 1 {
		t.Fatalf("DEL: %+v, %v", reply, err)
	}
}

func TestReleasedConnectionIsReused(t *testing.T) {
	b := testutil.StartBackend(t)
	p := newPool(t, b, 2, time.Second, time.Second)
	c1, _ := p.Acquire()
	if _, err := c1.Do("PING"); err != nil {
		t.Fatal(err)
	}
	p.Release(c1)
	c2, _ := p.Acquire()
	if c2 != c1 {
		t.Fatal("expected the released connection to be handed out again")
	}
	if _, err := c2.Do("PING"); err != nil {
		t.Fatal(err)
	}
	p.Release(c2)
	if b.Conns() != 1 {
		t.Fatalf("backend saw %d connections, want 1", b.Conns())
	}
}

func TestAcquireWaitsThenTimesOutWhenAllSlotsAreBusy(t *testing.T) {
	b := testutil.StartBackend(t)
	p := newPool(t, b, 1, 100*time.Millisecond, time.Second)
	held, err := p.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = p.Acquire()
	waited := time.Since(start)
	if !errors.Is(err, ErrWaitTimeout) {
		t.Fatalf("got %v, want ErrWaitTimeout", err)
	}
	if waited < 90*time.Millisecond || waited > 400*time.Millisecond {
		t.Fatalf("waited %s, want about 100ms", waited)
	}
	p.Release(held)
}

func TestWaiterGetsTheSlotWhenItIsReleased(t *testing.T) {
	b := testutil.StartBackend(t)
	p := newPool(t, b, 1, 2*time.Second, time.Second)
	held, _ := p.Acquire()
	got := make(chan error, 1)
	go func() {
		c, err := p.Acquire()
		if err == nil {
			p.Release(c)
		}
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	p.Release(held)
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("waiter got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter was not woken")
	}
}

func TestTimedOutConnectionIsNeverReused(t *testing.T) {
	b := testutil.StartBackend(t)
	b.SetHook(func(cmd string, args []string) bool {
		if cmd == "GET" && args[1] == "slow" {
			time.Sleep(300 * time.Millisecond)
		}
		return false
	})
	p := newPool(t, b, 1, time.Second, 100*time.Millisecond)
	c, _ := p.Acquire()
	if _, err := c.Do("GET", "slow"); err == nil {
		t.Fatal("expected a timeout")
	} else {
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("got %v, want a timeout error", err)
		}
	}
	p.Discard(c)
	c2, err := p.Acquire()
	if err != nil {
		t.Fatalf("the slot should be free after Discard: %v", err)
	}
	if c2 == c {
		t.Fatal("a timed-out connection came back from the pool")
	}
	reply, err := c2.Do("GET", "fast")
	if err != nil || reply.Str != "v:fast" {
		t.Fatalf("new connection got the wrong reply: %+v, %v", reply, err)
	}
	p.Release(c2)
	if b.Conns() != 2 {
		t.Fatalf("backend saw %d connections, want 2", b.Conns())
	}
}

func TestFailedDialFreesTheSlot(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	p, err := New(Config{Addr: addr, Size: 1, MaxWait: 2 * time.Second, Timeout: time.Second, MaxReply: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		start := time.Now()
		_, err := p.Acquire()
		if err == nil || errors.Is(err, ErrWaitTimeout) {
			t.Fatalf("attempt %d: got %v, want a dial error", i, err)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("attempt %d took %s: the slot was not freed", i, time.Since(start))
		}
	}
}
