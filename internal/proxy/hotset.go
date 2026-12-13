package proxy

import "sync/atomic"

type hotKeySet map[string]struct{}

type hotKeyTable struct {
	m atomic.Pointer[hotKeySet]
}

func (t *hotKeyTable) Load() hotKeySet {
	p := t.m.Load()
	if p == nil {
		return nil
	}
	return *p
}

func (t *hotKeyTable) Store(s hotKeySet) {
	t.m.Store(&s)
}

func (t *hotKeyTable) Contains(key string) bool {
	_, ok := t.Load()[key]
	return ok
}
