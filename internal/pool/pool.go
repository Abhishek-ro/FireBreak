package pool

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"time"

	"firebreak/internal/resp"
)

var ErrWaitTimeout = errors.New("pool: wait timeout")

type Config struct {
	Addr     string
	Size     int
	MaxWait  time.Duration
	Timeout  time.Duration
	MaxReply int
}

type Pool struct {
	cfg   Config
	slots chan struct{}
	idle  chan *Conn
}

type Conn struct {
	nc       net.Conn
	br       *bufio.Reader
	bw       *bufio.Writer
	timeout  time.Duration
	maxReply int
}

func New(cfg Config) (*Pool, error) {
	if cfg.Size < 1 {
		return nil, fmt.Errorf("pool size must be at least 1, got %d", cfg.Size)
	}
	if cfg.MaxWait <= 0 {
		return nil, fmt.Errorf("pool max wait must be positive, got %s", cfg.MaxWait)
	}
	if cfg.Timeout <= 0 {
		return nil, fmt.Errorf("backend timeout must be positive, got %s", cfg.Timeout)
	}
	if cfg.MaxReply < 1 {
		return nil, fmt.Errorf("pool max reply must be at least 1, got %d", cfg.MaxReply)
	}
	return &Pool{
		cfg:   cfg,
		slots: make(chan struct{}, cfg.Size),
		idle:  make(chan *Conn, cfg.Size),
	}, nil
}

func (p *Pool) Acquire() (*Conn, error) {
	timer := time.NewTimer(p.cfg.MaxWait)
	defer timer.Stop()
	select {
	case p.slots <- struct{}{}:
	case <-timer.C:
		return nil, ErrWaitTimeout
	}
	select {
	case c := <-p.idle:
		return c, nil
	default:
	}
	nc, err := net.DialTimeout("tcp", p.cfg.Addr, p.cfg.Timeout)
	if err != nil {
		<-p.slots
		return nil, err
	}
	return &Conn{
		nc:       nc,
		br:       bufio.NewReader(nc),
		bw:       bufio.NewWriter(nc),
		timeout:  p.cfg.Timeout,
		maxReply: p.cfg.MaxReply,
	}, nil
}

func (p *Pool) Release(c *Conn) {
	select {
	case p.idle <- c:
	default:
		c.nc.Close()
	}
	<-p.slots
}

func (p *Pool) Discard(c *Conn) {
	c.nc.Close()
	<-p.slots
}

func (c *Conn) Do(args ...string) (resp.Reply, error) {
	if err := c.nc.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return resp.Reply{}, err
	}
	resp.WriteCommand(c.bw, args...)
	if err := c.bw.Flush(); err != nil {
		return resp.Reply{}, err
	}
	return resp.ReadReply(c.br, c.maxReply)
}
