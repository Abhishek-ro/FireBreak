package hash

const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

func Sum(key string) uint64 {
	h := uint64(fnvOffset)
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= fnvPrime
	}
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func Shard(key string, shards int) int {
	return int(Sum(key) % uint64(shards))
}
