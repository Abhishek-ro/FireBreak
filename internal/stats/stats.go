package stats

import (
	"fmt"
	"sync/atomic"
)

type Stats struct {
	BackendCalls     atomic.Int64
	Hits             atomic.Int64
	Misses           atomic.Int64
	CoalescedWaiters atomic.Int64
	PerShardRequests []atomic.Int64
}

func New(shards int) (*Stats, error) {
	if shards < 1 {
		return nil, fmt.Errorf("stats shards must be at least 1, got %d", shards)
	}
	return &Stats{
		PerShardRequests: make([]atomic.Int64, shards),
	}, nil
}

type Snapshot struct {
	BackendCalls     int64
	Hits             int64
	Misses           int64
	CoalescedWaiters int64
	PerShardRequests []int64
}

func (s *Stats) Snapshot() Snapshot {
	out := Snapshot{
		BackendCalls:     s.BackendCalls.Load(),
		Hits:             s.Hits.Load(),
		Misses:           s.Misses.Load(),
		CoalescedWaiters: s.CoalescedWaiters.Load(),
		PerShardRequests: make([]int64, len(s.PerShardRequests)),
	}
	for i := range s.PerShardRequests {
		out.PerShardRequests[i] = s.PerShardRequests[i].Load()
	}
	return out
}
