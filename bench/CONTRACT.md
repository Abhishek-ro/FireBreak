# Proxy contract

The runner starts your proxy once per run, so it has to follow this contract. If a name here changes, change it in `scenarios.py` and `run.py` too. This file is the single source of truth.

## Command line

The runner always passes these:

| Flag | Value used | Meaning |
|---|---|---|
| `--listen` | `127.0.0.1:6380` | RESP address clients connect to |
| `--admin` | `127.0.0.1:9100` | HTTP address serving `/stats` |
| `--backend` | `127.0.0.1:7000` | RESP address of the backend |
| `--ttl` | `60s` or `3s` | cache entry lifetime (Go duration) |
| `--cache-size` | `10000` | max cached entries across all shards |
| `--shards` | `4` | number of cache shards |

Feature flags are plain booleans, passed only when on. Default is off.

| Flag | Feature |
|---|---|
| `--coalesce` | one backend call per key, other misses wait for it |
| `--tinylfu` | TinyLFU admission and eviction instead of plain LRU |
| `--hotkey-detect` | Space-Saving heavy hitters |
| `--early-refresh` | refresh hot keys before they expire |
| `--replicate-hot` | replicate hot keys across shards |

With no feature flags the proxy is the baseline: plain LRU cache with TTL, cache-aside, nothing else. TinyLFU has to be compared against something, so the baseline does cache.

Unknown flags must not crash the proxy while a feature is unfinished. Accept the flag and ignore it, or the run for that config will fail.

## Commands

Supported on the RESP port:

- `GET key` returns a bulk string
- `SET key value` returns `+OK`, must reach the backend and invalidate the cached copy
- `DEL key` returns an integer, must reach the backend and invalidate the cached copy
- `PING`

The backend speaks the same commands. For a `GET` it always returns a value.

## Stats endpoint

`GET /stats` on the admin address returns JSON. Numeric fields are cumulative counters since the proxy started. The load generator reads it at the start and end of the measured window and reports the difference.

```json
{
  "backend_calls": 0,
  "hits": 0,
  "misses": 0,
  "coalesced_waiters": 0,
  "per_shard_requests": [0, 0, 0, 0],
  "hot_keys": []
}
```

- `backend_calls`: every request your proxy sent to the backend, including refreshes and replication traffic
- `hits`, `misses`: client GETs answered from cache or not
- `coalesced_waiters`: GETs that waited on someone else's backend call
- `per_shard_requests`: one counter per shard, length equal to `--shards`, counts client requests routed to each shard
- `hot_keys`: strings, the keys currently considered hot. Not a counter, the last value is kept

Missing fields are fine, the harness just shows `n/a`. The harness never trusts `backend_calls` for its headline numbers, it uses the fake backend's own counter.

## Process behaviour

- Start listening within 15 seconds
- Exit on SIGTERM or when killed, no cleanup required
- Do not print per-request logs, stdout goes to `results/logs/proxy.log`
