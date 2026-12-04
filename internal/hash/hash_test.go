package hash

import (
	"fmt"
	"hash/fnv"
	"testing"
)

func fmix64(h uint64) uint64 {
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func TestSumIsFNV1aThenFmix64(t *testing.T) {
	for _, key := range []string{"", "a", "product:42", "user:9999", "a much longer key with spaces and symbols !@#"} {
		f := fnv.New64a()
		f.Write([]byte(key))
		want := fmix64(f.Sum64())
		if got := Sum(key); got != want {
			t.Fatalf("Sum(%q) = %d, want %d", key, got, want)
		}
	}
}

func TestShardIsDeterministicAndInRange(t *testing.T) {
	for _, shards := range []int{1, 2, 3, 4, 7, 16} {
		for i := 0; i < 500; i++ {
			key := fmt.Sprintf("key:%d", i)
			a := Shard(key, shards)
			if a < 0 || a >= shards {
				t.Fatalf("Shard(%q, %d) = %d out of range", key, shards, a)
			}
			if b := Shard(key, shards); a != b {
				t.Fatalf("Shard(%q, %d) not deterministic: %d then %d", key, shards, a, b)
			}
		}
	}
}

func TestShardSpreadsKeysThatDifferOnlyInTheFirstLetter(t *testing.T) {
	seen := map[int]bool{}
	for _, c := range "aeimquy" {
		seen[Shard(string(c), 4)] = true
	}
	if len(seen) < 2 {
		t.Fatalf("keys a, e, i, m, q, u, y all landed on %d shard(s)", len(seen))
	}
}

func TestShardSpreadsManyKeysEvenly(t *testing.T) {
	const shards = 4
	const keys = 20000
	counts := make([]int, shards)
	for i := 0; i < keys; i++ {
		counts[Shard(fmt.Sprintf("key:%d", i), shards)]++
	}
	for s, c := range counts {
		if c < keys/shards*8/10 || c > keys/shards*12/10 {
			t.Fatalf("shard %d got %d of %d keys, counts %v", s, c, keys, counts)
		}
	}
}
