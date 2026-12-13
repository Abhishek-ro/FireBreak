package proxy

import "sync/atomic"

type replicaMap map[string][]int

type replicaTable struct {
	m atomic.Pointer[replicaMap]
}

func (t *replicaTable) Load() replicaMap {
	p := t.m.Load()
	if p == nil {
		return nil
	}
	return *p
}

func (t *replicaTable) Store(m replicaMap) {
	t.m.Store(&m)
}

func cloneReplicaMap(m replicaMap) replicaMap {
	next := make(replicaMap, len(m)+1)
	for k, v := range m {
		next[k] = v
	}
	return next
}
