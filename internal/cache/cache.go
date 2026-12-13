package cache

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

type Cache struct {
	mu       sync.Mutex
	items    map[string]*node
	order    *list
	capacity int
	now      func() time.Time
}

func New(capacity int, now func() time.Time) (*Cache, error) {
	if capacity < 1 {
		return nil, fmt.Errorf("cache capacity must be at least 1, got %d", capacity)
	}
	if now == nil {
		return nil, errors.New("cache clock must not be nil")
	}
	return &Cache{
		items:    make(map[string]*node, capacity),
		order:    newList(),
		capacity: capacity,
		now:      now,
	}, nil
}

func (c *Cache) Get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.items[key]
	if !ok {
		return "", false
	}
	if !c.now().Before(n.expiresAt) {
		c.remove(n)
		return "", false
	}
	c.order.moveToFront(n)
	return n.value, true
}

func (c *Cache) Set(key, value string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.items[key]; ok {
		c.order.moveToFront(n)
		return
	}
	if len(c.items) >= c.capacity {
		c.evictOldest()
	}
	n := &node{key: key, value: value, expiresAt: c.now().Add(ttl)}
	c.items[key] = n
	c.order.pushFront(n)
}

func (c *Cache) Contains(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.items[key]
	return ok
}

func (c *Cache) Refresh(key, value string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.items[key]; ok {
		n.value = value
		n.expiresAt = c.now().Add(ttl)
		c.order.moveToFront(n)
		return
	}
	if len(c.items) >= c.capacity {
		c.evictOldest()
	}
	n := &node{key: key, value: value, expiresAt: c.now().Add(ttl)}
	c.items[key] = n
	c.order.pushFront(n)
}

func (c *Cache) ExpiresAt(key string) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.items[key]
	if !ok {
		return time.Time{}, false
	}
	return n.expiresAt, true
}

func (c *Cache) Victim() (key string, expired bool, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) < c.capacity {
		return "", false, false
	}
	n := c.order.back()
	if n == nil {
		return "", false, false
	}
	return n.key, !c.now().Before(n.expiresAt), true
}

func (c *Cache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.items[key]; ok {
		c.remove(n)
	}
}

func (c *Cache) remove(n *node) {
	c.order.unlink(n)
	delete(c.items, n.key)
}

func (c *Cache) evictOldest() {
	oldest := c.order.removeBack()
	delete(c.items, oldest.key)
}
