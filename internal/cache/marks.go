package cache

import (
	"fmt"
	"time"
)

type Marks struct {
	items    map[string]*node
	order    *list
	capacity int
}

func NewMarks(capacity int) (*Marks, error) {
	if capacity < 1 {
		return nil, fmt.Errorf("marks capacity must be at least 1, got %d", capacity)
	}
	return &Marks{
		items:    make(map[string]*node, capacity),
		order:    newList(),
		capacity: capacity,
	}, nil
}

func (m *Marks) Mark(key string, until time.Time) {
	if n, ok := m.items[key]; ok {
		n.expiresAt = until
		m.order.moveToFront(n)
		return
	}
	if len(m.items) >= m.capacity {
		oldest := m.order.removeBack()
		delete(m.items, oldest.key)
	}
	n := &node{key: key, expiresAt: until}
	m.items[key] = n
	m.order.pushFront(n)
}

func (m *Marks) Untrusted(key string, now time.Time) bool {
	n, ok := m.items[key]
	if !ok {
		return false
	}
	if !now.Before(n.expiresAt) {
		m.order.unlink(n)
		delete(m.items, key)
		return false
	}
	return true
}

func (m *Marks) Len() int {
	return len(m.items)
}
