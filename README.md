# Firebreak

A hot-key-aware caching proxy, written in Go, standard library only. It speaks RESP (the
Redis protocol), sits in front of a backend, and exists to answer one question: what do you
do when one key gets hit far harder than every other key in your cache?

## The problem

Say a popular artist's tickets go on sale at noon. Thousands of fans hit "check availability"
for the *same show* in the same second. That single row — `tickets:show-42` — is one cache
entry. Every 60 seconds it expires. For a moment after each expiry, every one of those
thousands of requests sees a miss at the same time and all of them call the backend at once,
even though they're all asking for the exact same thing.

A plain cache-aside layer does nothing to stop this: it doesn't know one key is different
from any other, and it doesn't do anything about the fact that a single shard's lock, and a
single backend connection, is now the only thing standing between the stampede and the
backend. Firebreak exists to find that key before it causes damage and take it out of the
single-shard, single-request bottleneck.

## What it does

- Shards the cache (`--shards`, 4 by default) and locks per shard, not globally.
- Coalesces concurrent misses for the same key into one backend call (`--coalesce`).
- Detects hot keys with Space-Saving heavy hitters (`--hotkey-detect`).
- Refreshes a hot key before its TTL runs out, so nobody waits on it (`--early-refresh`).
- Replicates a hot key's value across every shard so its GETs stop queuing behind one
  lock (`--replicate-hot`).
- Uses TinyLFU admission and eviction instead of plain LRU, so a flood of one-time keys
  can't push out keys that are actually popular (`--tinylfu`).

Every feature above is off by default. With none of them on, Firebreak is the baseline:
a sharded LRU+TTL cache-aside proxy, nothing else.

## Architecture

```mermaid
flowchart TD
    C[Client] -->|GET / SET / DEL| P[Proxy: parse RESP, hash key % shards]

    P -->|key not replicated| HOME[Home shard: lock, cache lookup]
    P -->|key replicated| PICK[Pick one shard at random from its copies]
    PICK -->|miss, and it wasn't home| HOME
    PICK -->|hit| RET[Return value]

    HOME -->|hit| RET
    HOME -->|miss, first one in| FETCH[Fetch from backend pool]
    HOME -->|miss, fetch already in flight| WAIT[Wait on the in-flight entry]
    FETCH -->|backend ok| INSERT[Insert into cache\nstale-insert guard checked first]
    FETCH -->|backend error / timeout| FAIL[Every waiter gets the error, nothing is cached]
    INSERT --> RET
    WAIT --> RET

    SETDEL[SET / DEL] --> CLEAR[Clear home shard, then every shard holding a copy]

    TICK[Hot-key tick, once a second] --> MERGE[Merge each shard's count for a key\nso a replicated key can't look cold]
    MERGE --> DECIDE[Decide the shared hot set]
    DECIDE -->|newly hot| COPY[Read value from home, copy to every other shard]
    DECIDE -->|still hot| KEEP[Leave its copies alone]
    DECIDE -->|no longer hot| FORGET[Drop from the hot set\ncopies stay until the next SET/DEL or their TTL]
```

The stale-insert guard is the piece that makes coalescing and replication safe together: every
in-flight fetch or copy registers a note before it starts, and a SET or DEL flips every note it
finds for that key before it clears the cached value. Whoever reaches the shard's lock
first — the writer or the fetch coming back — wins; the other side checks its note and throws
its value away instead of writing something stale.

## Design decisions and trade-offs

The full trail — every question asked, every wrong first answer, every correction — is in
[`decisions/decision-log.md`](decisions/decision-log.md). The highlights:

- **Coalescing is hand-built**, not `singleflight`, to actually learn the mechanics: an
  in-flight map keyed by the request's own entry (not just the key), so a late-returning
  fetch can tell whether it's still the one everyone is waiting on or whether a SET already
  moved on without it.
- **One lock per shard, not one lock for the cache.** A single global lock makes every GET of
  every key serialize behind each other; sharding by `hash(key) % shards` keeps a normal key's
  traffic on one lock without touching the others.
- **Hot-key detection is Space-Saving alone, not Space-Saving plus a Count-Min Sketch.** Both
  were costed out at the actual 5% threshold this project uses: a key above that line always
  has a notebook line already, so the sketch's extra hashing and memory bought no accuracy it
  didn't already have — it only pays off at a much lower threshold than Firebreak needs.
- **Early refresh is sent by the first customer past 80% of the TTL, not a timer.** A timer
  fires for every hot key whether anyone is asking or not; the customer-triggered version only
  does the extra work for a key someone is actually about to wait on.
- **Replication's GET-side lookup is a read-only, atomically-swapped snapshot, not a locked
  map.** A shard decides it's listed or not with no lock of its own; the once-a-second tick
  builds a new snapshot and swaps it in whole, so a GET never contends with the tick.
- **A SET or DEL clears exactly the shards currently listed for that key**, not all shards
  unconditionally — clearing every shard regardless of whether it holds a copy was the
  original design, dropped once the per-key replica list existed, so there was no reason left
  to pay the cost of visiting shards that were never copied to.

## Limitations

- Single process, single machine. No cross-instance coordination — if you ran two of these
  in front of the same backend, each would detect and replicate hot keys independently.
- In-memory only. Nothing is persisted; a restart is a cold cache.
- Replication only ever targets keys that cross the hot threshold; it isn't a general
  multi-shard replication scheme and doesn't try to be one.
- The admin `/stats` endpoint has no auth — it's meant to sit on a loopback address next to
  the proxy, not be exposed on its own.
- There's one narrow, accepted race: if a SET lands in the exact window between a brand-new
  hot key's value being read off its home shard and that value landing on a copy, that one
  copy can end up stale until a future SET/DEL or its TTL clears it. It's bounded to a key's
  very first replication and self-heals; it isn't actively fixed.
- Hot-key detection, early refresh, and replication keep the backend-call reduction under
  the single-hot-key stampede benchmark (10-51 calls, same as coalescing alone) but
  reintroduce client-visible errors there that coalescing and TinyLFU alone don't have —
  reproduced across two separate full benchmark runs, so it isn't a one-off. The likely
  cause is early refresh running independently per shard once a key is replicated (each
  shard holding a copy fires its own refresh, uncoordinated with the others), adding real
  concurrent load under this specific extreme test. Not root-caused further; flagged here
  rather than hidden.
- The backend connection pool (`PoolSize`, defaults to 256) isn't exposed as a flag. Under a
  workload with a low hit ratio and heavy backend-bound traffic — the benchmark's uniform
  distribution — the pool saturates and both tail latency and error rate get far worse,
  across every config, not just the baseline. It should probably scale with target
  throughput and backend latency, or at minimum be configurable; neither is done here.
- The benchmark's heaviest scenarios (1,000+ concurrent clients, 20,000 req/s) exceeded what
  the single machine used to run it could reliably generate — the load generator itself
  flagged scheduler lag on most of those runs. `bench/results/results.md`'s Checks section
  lists exactly which runs; their latency and error numbers are directional, not exact.

## Related tools, honestly

`singleflight` (`golang.org/x/sync/singleflight`) already does what Firebreak's coalescing
does, in far less code — it isn't used here on purpose, because the point of this project was
to build it by hand and understand what it costs. Varnish, Envoy, and Nginx all do
caching/proxying at a scale and with a feature set (TLS, config reload, clustering, a real
plugin ecosystem) this project doesn't attempt. Firebreak is a focused, from-scratch look at
one specific problem — the single hot key — not a production replacement for any of them.

## Running it

```sh
go build -o firebreak ./cmd/firebreak
./firebreak --listen 127.0.0.1:6380 --admin 127.0.0.1:9100 --backend 127.0.0.1:7000 \
    --coalesce --tinylfu --hotkey-detect --early-refresh --replicate-hot
```

It exits cleanly on Ctrl+C or SIGTERM.

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `--listen` | `127.0.0.1:6380` | RESP address clients connect to |
| `--admin` | `127.0.0.1:9100` | HTTP address serving `/stats` |
| `--backend` | `127.0.0.1:7000` | RESP address of the backend |
| `--ttl` | `60s` | cache entry lifetime |
| `--cache-size` | `10000` | max cached entries across all shards |
| `--shards` | `4` | number of cache shards |
| `--max-request-size` | `1MiB` | max bytes of one request |
| `--pool-max-wait` | `5s` | max wait for a free backend connection |
| `--coalesce` | off | one backend call per key, other misses wait for it |
| `--tinylfu` | off | TinyLFU admission and eviction instead of plain LRU |
| `--hotkey-detect` | off | Space-Saving heavy hitters |
| `--hotkey-share` | `0.05` | share of recent requests that makes a key hot, above 0 and at most 1 |
| `--early-refresh` | off | refresh hot keys before they expire |
| `--replicate-hot` | off | replicate hot keys across shards |

### Tests

```sh
go test ./...
```

### Benchmark

The benchmark harness lives in [`bench/`](bench/README.md) — a fake backend, a load
generator, and a Python runner that drives both against the proxy across a matrix of
configurations and plots the results.

```sh
cd bench
python run.py all
```

**Results.** Everything below ran on one machine (12 cores, 5.8 GB RAM) with the backend,
proxy, and load generator all competing for the same CPUs, so these are relative numbers,
not production figures. Full tables and graphs are in
[`bench/results/results.md`](bench/results/results.md).

Under steady traffic, hit ratio climbs as coalescing and TinyLFU stack on top of the
baseline proxy:

| Traffic skew | Baseline proxy | + coalescing + TinyLFU |
|---|---|---|
| Zipf 0.8 (light skew) | 44% hit ratio | 51% |
| Zipf 0.99 (moderate skew) | 61% | 72% |
| Zipf 1.2 (heavy skew) | 53% | 88% |

Hot-key detection, early refresh, and replication barely move these numbers — they target a
different problem, and steady Zipfian traffic isn't concentrated on one key enough to
trigger them much.

That different problem is the one this project is actually about: a single key taking
20,000 req/s from 1,000 clients (3s TTL, 50ms per backend call). The baseline proxy sends
anywhere from a few hundred to several thousand backend calls for that one key (averaging
~6,000, high variance) and drops client requests throughout. Every feature-enabled config
cuts that to 10-51 backend calls — a ~99% reduction, reproduced across repeated runs.
Coalescing and TinyLFU alone do this with zero client-visible errors, every seed, every run.
Hot-key detection, early refresh, and replication keep the same backend-call reduction but
reintroduce client-visible errors under this specific extreme test — see Limitations for
why.

The load generator itself couldn't always keep up with the heaviest scenarios on this
hardware. `results.md`'s own Checks section lists every run it flagged as saturated —
numbers from those runs are directional, not exact.
