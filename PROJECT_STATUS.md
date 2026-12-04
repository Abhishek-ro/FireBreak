# Firebreak: Project Status

Audit date: 2026-11-14. Folder audited: `C:\Users\Lenovo\OneDrive\Desktop\Firebreak`.
The audit was read-only. This file is the only thing added to the project.

**How to read this**

- **Fact**: I read it in the code or ran it. File references are `path:line`.
- **Unverified**: I could not check it. It is never counted as done.
- **Assumption** and **Recommendation** are labelled where they appear.
- **OWNER DECISION**: design calls that `claude-notes/notes.md` §9 reserves for you. I left the solutions blank on purpose.

---

## 1. Summary

- Firebreak today is an LRU+TTL cache package, an atomic-counters package, and a finished benchmark harness. **There is no proxy.** No `cmd/` folder, no `main`, nothing that listens on a port.
- **0 of 24** requirements in `bench/CONTRACT.md` are met end to end (section 5.4).
- What exists is clean and well tested: 176 lines of product code, 437 lines of tests, 98.3% coverage, race-clean over 30 shuffled runs, lint-clean.
- Overall completion: **about 17%** by weighted effort, **about 13%** against the full contract scope. The method is in section 9.2. It is a rough index, not a measurement.
- Top problems:
  1. The proxy itself is unbuilt, so none of the project's claims can be measured yet.
  2. The docs contradict each other on protocol and scope (HTTP in `notes.md`, RESP everywhere else).
  3. The "stale insert after SET or DEL" design is still open, and the harness cannot detect stale values.
  4. No version control in the folder.
  5. The contract asks for 7 benchmark configs. `notes.md` v1 scope covers about 3.
- Next three tasks: `cmd/firebreak/main.go` with the full flag set, then the RESP parser/writer, then close the stale-insert design. Details in section 9.4.

---

## 2. What Firebreak is meant to be

A hot-key-aware caching proxy in Go, standard library only. It sits in front of a backend, speaks RESP (Redis protocol) and protects the backend from stampedes on hot keys. It is a portfolio project, so every decision has to be explainable (`notes.md` §1).

| Source | What it says |
|---|---|
| `bench/CONTRACT.md` (declares itself the single source of truth) | RESP proxy. 6 required flags, 5 feature flags, `GET/SET/DEL/PING`, `/stats` JSON, 7 cumulative benchmark configs |
| `CLAUDE.md` | RESP, std lib only, entry point `cmd/firebreak/main.go`, `bench/` is read-only |
| `decisions/decision-log.md` | 19 rows (18 distinct): cache structure, locking, RESP reading, timeouts, pool, sharding |
| `claude-notes/notes.md` | Blueprint and journal. §3–§6 and §10–§11 describe a *different* product, see below |

### 2.1 Documents that disagree

| Topic | `notes.md` | CONTRACT / CLAUDE.md / decision log | Effect |
|---|---|---|---|
| Protocol | HTTP reverse proxy (line 118). "Redis protocol proxying" is out of scope (line 138) | RESP | `notes.md` describes a different product |
| Feature scope | Cache, coalescing, hot key detection, failure handling, metrics. Anything else is out of scope (§5) | Adds TinyLFU, early refresh, hot-key replication, 7 configs | Contract scope is bigger than `notes.md` allows |
| Benchmark tooling | k6 + docker-compose, one command (lines 157-158, 239) | Go loadgen + Python runner, `python run.py all`, no Docker anywhere | Requirement unmet or superseded |
| Logging | `log/slog` (line 155) | "No per-request logs" (`CONTRACT.md:70`) | Compatible if logging stays minimal |
| Entry point | not mentioned | `cmd/firebreak/main.go` in `CLAUDE.md:7` and `run.py` default | File does not exist |

**Assumption:** CONTRACT, CLAUDE.md and the decision log are current, because the harness and the November design work are built on them. **Recommendation (owner):** update `notes.md` §3–§6 and §10–§11 so one scope statement exists. I did not edit any docs.

**Unverified:** `notes.md:57` mentions a "hidden v1 blueprint". It is not in the folder. This audit did not see it. If it defines milestones that are not in the repo, map them to the task IDs in section 6.

---

## 3. Repo map and architecture

```
Firebreak/
  CLAUDE.md                    rules for Claude Code (23 lines)
  go.mod                       module firebreak, go 1.24, zero dependencies
  claude-notes/notes.md        blueprint + journal (321 lines)
  decisions/decision-log.md    19 rows
  internal/cache/              cache.go 79, list.go 52, cache_test.go 301   DONE
  internal/stats/              stats.go 45, stats_test.go 136               DONE (counters only)
  bench/                       separate Go module (firebreak/bench, go 1.20)
    cmd/fakebackend/main.go    475   fake RESP backend + admin HTTP
    cmd/loadgen/               751 + cpu_unix.go + cpu_windows.go
    run.py 347, scenarios.py 78, report.py 233, plot.py 284
    CONTRACT.md, README.md, Makefile, .gitignore
  firebreak-bench/             EMPTY directory (stray)
  (no cmd/, no .git, no root README, no root .gitignore, no CI, no Dockerfile)
```

Intended request path and what exists today:

```
client --RESP--> [listener + RESP parser]        NOT BUILT (design in log, 2026-11-01)
                        |
                 [shard router]                  NOT BUILT (FNV-1a + fmix64 % shards, log 2026-11-13)
                        |
                 [cache.Cache: LRU+TTL, 1 mutex] BUILT + TESTED (internal/cache)
                        | miss
                 [backend pool + client]         NOT BUILT (design in log, 2026-11-01)
                        |
                 backend  (bench/cmd/fakebackend) BUILT

side path:  [stats counters] BUILT  -->  [GET /stats on --admin, contract JSON]  NOT BUILT
```

---

## 4. How I verified

Checks ran in my cloud Linux workspace (Go 1.24.7, 2 vCPU) on a copy of your files. They did **not** run on your Windows PC.

| Check | Result |
|---|---|
| `gofmt -l .` | clean |
| `go vet ./...`, `go build ./...` (root) | clean |
| `go test -race -count=1 ./...` | PASS, 18 tests (13 cache, 5 stats) |
| `go test -race -count=30 -shuffle=on ./...` | PASS, no flakes |
| Coverage | cache 98.1%, stats 100%, total 98.3%. Only uncovered statement: `list.go:46-48` (empty-list branch of `removeBack`) |
| `golangci-lint` v2.5.0, default linters, root module | 0 issues. No project lint config exists |
| `golangci-lint`, `bench` module | 25 `errcheck` findings (fakebackend 10, loadgen 15) |
| `bench`: `go vet`, `go build`, cross-build `GOOS=windows` | clean |
| Python syntax of `run.py scenarios.py report.py plot.py` | parses (no files written) |
| `python run.py all --configs 1 --quick --seeds 1` | 3 runs, 0 failed, 0 request errors. `results.md` and 4 graphs generated. Direct-to-backend at 20,000 rps: p99 15.8 ms |
| Throwaway probes of cache edge cases | results in 5.5. Not saved in your folder |

**Unverified**

- Anything on your Windows machine, including your Go version and a harness run there.
- Benchmark configs 2–7 and scenario B. Scenario B has no config 1, so my smoke test could not run it. Your folder has no `results/` directory, so no benchmark output exists there.
- `report.py` and `plot.py` with more than one config of data.
- Whether `go test -race` works on your machine. The race detector needs cgo and a C compiler on Windows.
- Anything about the proxy, because it does not exist.

File dates suggest the last code change was `stats.go` on Nov 11, and the only edits since are `notes.md` and `decision-log.md` on Nov 13. OneDrive can alter mtimes, so treat this as a hint.

---

## 5. Current progress

### 5.1 Completed (works as intended for its current scope)

| Item | Evidence | Verified how |
|---|---|---|
| LRU + TTL cache: map + doubly linked list with sentinels, one mutex, lazy expiry, injected clock | `internal/cache/cache.go`, `list.go` | 13 tests, race-clean, TTL boundary tested (exactly-at-expiry is a miss) |
| Atomic counters and independent-copy snapshot | `internal/stats/stats.go` | 5 tests incl. 50 goroutines × 2,000 increments |
| Fake backend: RESP, latency + jitter, concurrency cap, per-key counts, `/stats /reset /watch /timeline` | `bench/cmd/fakebackend/main.go` | Built, ran in config-1 smoke test |
| Load generator: zipf/uniform/single keys, open and closed loop, latency from intended send time, saturation warnings | `bench/cmd/loadgen/main.go` | Same smoke test |
| Runner, report, plots | `bench/run.py`, `report.py`, `plot.py` | Same smoke test, config 1 only |
| 18 distinct design decisions | `decisions/decision-log.md` | Design only, no code |

Note: "completed" for the cache means correct under unit tests with a fake clock. It has not run behind a real proxy.

### 5.2 Partially complete

| Item | Done | Missing |
|---|---|---|
| Stats | Counters + snapshot | No HTTP endpoint, wrong JSON names (B1), no `hot_keys`, nothing increments the counters |
| Cache | LRU + TTL | No eviction or fill counters, no `Len`, LRU is hard-wired (D1, D2) |
| Benchmark harness | Config 1 | Configs 2–7 need the proxy. Failure injection and hot-key-set shift scenarios are not built (`bench/README.md:42`) |
| Sharding | Fully decided (4 log rows, Nov 13) | No code |

### 5.3 In progress

- **Stale insert after SET or DEL** (`notes.md` §14): status Open, last touched 2026-11-13. Unresolved: what the per-shard notes map holds, who deletes a note and when, DEL handling, cost under the shard lock. No decision rows. No code. **OWNER DECISION.**
- Nothing else is in progress.

### 5.4 Not started: contract checklist

| Contract requirement | Count | Status |
|---|---|---|
| Flags `--listen --admin --backend --ttl --cache-size --shards` | 6 | Not started |
| Feature flags `--coalesce --tinylfu --hotkey-detect --early-refresh --replicate-hot`, accepted and ignored until built (`CONTRACT.md:30`) | 5 | Not started |
| Commands `GET SET DEL PING` | 4 | Not started |
| `/stats` fields `backend_calls hits misses coalesced_waiters per_shard_requests hot_keys` | 6 | Counters exist in memory for 5 of 6, none served, `hot_keys` absent |
| Process behaviour: listen within 15 s, exit on SIGTERM, no per-request logs | 3 | Not started |
| **Total met end to end** | **0 / 24** | |

Also not started: RESP parser, connection handling, backend pool, cache-aside path, coalescing, in-flight failure handling, hot key detection, any hot-key action, TinyLFU, graceful shutdown, integration tests, root README, benchmark results for any proxy config.

### 5.5 Bugs and known issues

| ID | Sev | Issue | Evidence | Impact |
|---|---|---|---|---|
| B1 | Medium | `Snapshot` has no JSON tags. Marshalling gives `{"BackendCalls":0,"Hits":0,...}`. The contract needs snake_case, and `hot_keys` is missing | `stats.go:25-31`. Probe output confirmed. Loadgen reads lowercase `hits`, `misses`, `per_shard_requests` (`loadgen/main.go:658,671-672`) | The harness would silently show `n/a` for every proxy stat. No error is raised |
| B2 | Low | `Set` on an existing key that has expired but not yet been removed does nothing. The dead entry stays and the new value is lost | `cache.go:51-54`. Probe: `Set(v2, 1m)` after v1 expired, then `Get` returns a miss | One extra miss and backend call. Your Oct 31 decision covers live keys. The expired case is not decided or tested |
| B3 | Low | Zero or negative TTL is accepted. A dead entry is inserted and can evict a live one | `cache.go:48,58`. Probe: capacity 1, `Set(live)` then `Set(dead, 0)`, both then miss | Matters once `--ttl` is parsed. Needs validation in `main` |
| B4 | Low, latent | `evictOldest` dereferences the result of `removeBack` with no nil check | `cache.go:76-79`, `list.go:45-52` | Unreachable today (capacity ≥ 1 is enforced, eviction only runs when full). Breaks if that invariant ever changes |

### 5.6 Technical debt and architectural weaknesses

| ID | Issue | Why it matters |
|---|---|---|
| D1 | Eviction is hard-wired to LRU inside `Set`. No policy abstraction | `--tinylfu` replaces admission and eviction, so the cache will need a refactor |
| D2 | No `Len()` and no eviction counter | `notes.md` §14 plans to measure per-shard fill and evictions. The hooks do not exist |
| D3 | Capacity counts entries, not bytes. Value size is bounded only by `--max-request-size`, which has no default yet | 10,000 entries × a large max size is an unbounded memory footprint |
| D4 | No cap on concurrent client connections in the decision log (idle timeout, request deadline and size limit are covered) | A connection flood can exhaust goroutines or file descriptors |
| D5 | Hit path takes an exclusive lock and writes the list. Decided and understood | Measured here: one `Get` on one hot key is about 26 ns single-threaded. Throughput drops about 33% at 2 goroutines and 51% at 4 (2 vCPU VM). Indicative only. The end-to-end ceiling is **Unverified**. Your 1 µs working figure was about 40× higher than the bare cache op, and parsing and network will dominate anyway |
| D6 | Stale-insert protection is undesigned (5.3). `loadgen` discards value bytes (`loadgen/main.go:150`) | The harness cannot catch stale or wrong values. Only Go tests can |
| D7 | Doc drift (section 2.1) | Wrong product described in `notes.md`. Risk of building or explaining the wrong thing |
| D8 | No `.git` in the folder, no root `.gitignore`, no root README, no CI | No history, no diffs, no review trail. `git status` reports "not a git repository". The home directory has a `.git`. Whether it tracks this folder is **Unverified** |
| D9 | Stray `firebreak-bench/` (empty), `bench/__pycache__/`, duplicate decision row (`decision-log.md:12` and `:13`, same decision) | Clutter |
| D10 | Bench has 25 `errcheck` findings. `bench/` is locked by `CLAUDE.md`, so left alone | Low. Tooling only. Conflicts with notes §7 "handle every error" if bench is held to the same bar |

### 5.7 Tests

| Covered | Not covered |
|---|---|
| Constructor validation, TTL boundary, lazy removal, LRU order, Set-on-existing (3 cases), Delete | Expired-existing `Set` (B2), non-positive TTL (B3) |
| 200 goroutines racing on one expired key, 50 × 2,000 mixed ops with a structural invariant checker (`assertConsistent`) | Everything proxy-related: parser, handler, pool, shard router, cache-aside, `/stats` |
| Counter correctness under concurrency, snapshot independence | Fuzz tests (needed for the RESP parser), integration tests, benchmarks, goroutine-leak checks |
| | Value correctness end to end (the harness does not check values) |

---

## 6. Remaining work

Sizes: Small / Medium / Large. Priorities: Critical / High / Medium / Low. "OD" = owner decision.
New package names are your call. Names below are placeholders.

### Phase 0: Housekeeping and decisions (before more code)

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P0-1 | Put the project under version control (OD, **Recommendation**) | No history today | root `.gitignore` (new) | none | Repo with a first commit, `bin/` `results/` ignored | High | Small |
| P0-2 | Decide the authoritative scope and fix the docs (OD) | Section 2.1 | `notes.md` §3–§6, §10–§11, `CLAUDE.md:7` | none | One scope statement | High | Small |
| P0-3 | Decide which of TinyLFU, early refresh, hot-key replication are in v1 (OD) | They are not in the `notes.md` v1 list. Cutting one means editing `bench/scenarios.py`, which is locked. Otherwise config labels like "+ TinyLFU" would be false | `bench/scenarios.py` (needs your OK), `bench/README.md` | P0-2 | Config list that matches what gets built | High | Small |
| P0-4 | Finish the stale-insert-after-SET/DEL design and log the decisions (OD) | Blocks a correct SET/DEL/GET path. The harness cannot catch it | `notes.md` §14, `decision-log.md` | none | Decision rows, including DEL | Critical | Medium |
| P0-5 | Remove the duplicate decision row, the empty `firebreak-bench/`, `bench/__pycache__/` | Clutter | as named | none | Clean tree | Low | Small |

### Phase 1: Baseline proxy (benchmark config 2)

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P1-1 | Entry point and flags. Declare 6 required + 5 feature flags (Go's `flag` exits on unknown flags, so declare all 5 even as no-ops) + flags from the log (`--max-request-size`, pool size, max wait, timeouts). Validate `ttl > 0`, `shards ≥ 1`, `cache-size ≥ shards`. Handle SIGTERM | The harness builds `./cmd/firebreak` and waits 15 s for the port | `cmd/firebreak/main.go` (new) | none | Binary starts, listens, exits cleanly | Critical | Small |
| P1-2 | RESP request parser and reply writer: partial reads, `*` and `$` rules, declared length checked against max size before allocating, error + close on invalid input (log rows 2026-11-01) | Everything depends on it | new package | none | Table-driven tests plus fuzz, split-at-every-byte reads | Critical | Medium |
| P1-3 | Connection handler: goroutine per connection, idle timeout, request deadline that closes the connection, `PING`. Decide a max-connections cap (D4) | Serves clients | `cmd/firebreak`, new package | P1-1, P1-2 | `redis-cli`-style round trip works (**Unverified** tool) | Critical | Medium |
| P1-4 | Backend client and bounded pool. Max wait then error. Timed-out connections are dropped, never reused (log rows 2026-11-01) | Cache misses need a backend | new package | P1-2 | Tests with a stub backend that delays and drops | Critical | Medium |
| P1-5 | Shard router and sharded cache: FNV-1a + fmix64 % shards, remainder-aware capacity split, reject `cache-size < shards`. Count per-shard requests. Add `Len` and eviction counter (D2) | `per_shard_requests` | new package, `internal/cache`, `internal/stats` | cache ✔, stats ✔ | Spread test with a/e/i/m/q keys, correct capacity totals | High | Small |
| P1-6 | Cache-aside `GET`, and `SET`/`DEL` forwarded to the backend with the cached copy invalidated. Lock released during the backend call, re-check after. Stale-insert protection per P0-4 | The core behaviour | new package | P1-3, P1-4, P1-5, **P0-4** | Correct hits, misses, invalidation | Critical | Large |
| P1-7 | `/stats` endpoint with the exact contract JSON: snake_case, `hot_keys: []`. Wire hits, misses, backend_calls (fixes B1) | The harness reads it | `internal/stats`, admin handler | P1-5, P1-6 | `curl` output matches `CONTRACT.md:47-56` | High | Small |
| P1-8 | Integration tests: proxy + backend, value-correctness checks, `-race` | The harness cannot detect wrong values (D6) | `*_test.go` | P1-6 | Green under `-race` | High | Medium |
| P1-9 | Graceful shutdown, no per-request logging, goroutine-leak checks | Contract + notes §7 | `cmd/firebreak` | P1-3 | No leaks after shutdown | Medium | Small |

### Phase 2: Coalescing (config 3)

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P2-1 | Decide how in-flight fetches are tracked and how waiters are released (OD) | Core of the project, and notes §9 says it is yours | `decision-log.md` | P1-6 | Logged decision | Critical | Medium |
| P2-2 | Implement `--coalesce`: one backend call per missing key, waiters share the result, count `coalesced_waiters`. Flag off must equal baseline | Config 3 | cache-aside path | P1-6, P2-1, P0-4 | Backend calls per expiry drop in scenario B | Critical | Large |
| P2-3 | Failure semantics: fetch error, timeout or hang releases all waiters with a defined outcome (OD) | Notes §3 item 4. Waiters must never hang | same | P2-2 | Tests with an injected failing backend | Critical | Medium |
| P2-4 | Concurrency tests proving exactly one backend call for N concurrent GETs, and for a SET arriving during a fetch | Notes §7 requires it | `*_test.go` | P2-2 | Passes under `-race` | Critical | Medium |

### Phase 3: Hot key detection and handling (configs 5, 6, 7)

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P3-1 | Decide thresholds, window and sizes for Count-Min Sketch + Space-Saving (OD). The contract names the algorithms | Notes §9 | `decision-log.md` | P2-2 | Logged decision | High | Medium |
| P3-2 | Implement `--hotkey-detect` and fill `hot_keys` in `/stats` | Config 5 | new package | P3-1, P1-7 | Detects `hot:0` in scenario B, memory-bounded | High | Large |
| P3-3 | At least one hot-key action: `--early-refresh` or `--replicate-hot`. Which one is P0-3. Both must stay correct under SET/DEL | Without an action, detection is only a label. Notes §3 item 3 | new code | P3-2 | Fewer backend calls or lower p99 vs config 5, no stale reads | High | Large |

### Phase 4: TinyLFU (config 4)

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P4-1 | Cache policy abstraction, then `--tinylfu` admission and eviction | Contract config 4. Not in `notes.md` v1 | `internal/cache` | P1-6, P0-3 | LRU stays the default | Medium (Optional) | Large |

### Phase 5: Benchmark, results, README

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P5-1 | Quick run, fix problems, then the full run (about 1.5–2 h per `bench/README.md`) on a quiet machine | Proof of the project | `bench/results/` | M1 at least | `results.md`, graphs, `hardware.json` | Critical | Medium |
| P5-2 | Failure-injection and hot-set-shift scenarios | Notes §10 wants a failure case. Not built | `bench/*` (needs your OK) | P2-3 | New scenarios | Medium (Optional) | Medium |
| P5-3 | Write up the results honestly, including regressions (notes §10) | Credibility | README | P5-1 | Analysis section | High | Small |
| P5-4 | README per notes §11: scenario, architecture diagram, decisions and trade-offs, results, limitations, related tools, reproduction | Notes "v1 done when" | `README.md` (new) | P5-3 | You can explain it without notes | Critical | Medium |

### Phase 6: Quality gates

| ID | Task | Why | Files | Depends on | Outcome | Pri | Size |
|---|---|---|---|---|---|---|---|
| P6-1 | Add a `golangci-lint` config and a root Makefile/script running gofmt, vet, lint, `go test -race ./...` | Notes §7 | root | P1-1 | One command, documented | Medium | Small |
| P6-2 | CI, Dockerfile/compose from notes §6 | Reproducibility. Already superseded by the Python runner | root | P0-1, P6-1 | Optional | Low | Medium |

---

## 7. Roadmap

Dependency order, with critical path in **bold**:

```
P0-1 (anytime, first)
P0-2 -> P0-3
**P0-4 -> P1-6 -> P2-2 -> P2-3 -> P3-2 -> P3-3 -> P5-1 -> P5-4**
P1-1, P1-2 -> P1-3 -+
P1-2 -> P1-4 -------+-> P1-6 -> P1-7 -> P1-8
P1-5 ---------------+
```

P1-1 through P1-5 can proceed in parallel while P0-4 is being resolved. That is the main way to save time.

| Milestone | Contents | Acceptance criteria | Validation gate before moving on |
|---|---|---|---|
| **M0** Decisions | P0-1..P0-5 | Scope stated once. Stale-insert decisions logged. Repo exists | Re-read `notes.md`, CONTRACT, log: no contradictions left |
| **M1** Baseline proxy | P1-1..P1-9 | (a) `go build ./cmd/firebreak` works with zero dependencies. (b) `/stats` output matches the contract field for field. (c) `python run.py all --configs 1,2 --quick --seeds 1` ends with "0 failed". (d) In `raw/A/zipf0.99/2-baseline/seed1.json`, `proxy` is present, `per_shard_requests` has length 4, and `hits + misses` is close to `reads`. (e) Zero loadgen errors. (f) `GET` after `SET` or `DEL` never returns the old value (Go test) | `go vet`, `gofmt -l`, `golangci-lint`, `go test -race -count=1 ./...` all green |
| **M2** Coalescing | P2-1..P2-4 | N concurrent misses give exactly 1 backend call (test). Scenario B, config 3: backend calls per expiry far below config 2, `coalesced_waiters > 0`, zero errors. Failed or hung fetch releases waiters within a bounded time | Same gates, plus a leak check |
| **M3** Hot keys | P3-1..P3-3 | `hot_keys` contains `hot:0` in scenario B and top Zipf keys in scenario A. Detection memory stays bounded. The chosen action improves a measured number over config 5 or you record that it did not | Same gates |
| **M4** Evidence | P5-1, P5-3, P5-4 | Full run completes with 0 failed runs. `results.md` "Checks" has no unexplained saturation. README complete | You explain each design choice without notes |
| **M5** Optional | P4-1, P5-2, P6-2, second hot-key action | Each only after M4 | Same gates |

**Essential for launch** (notes §5 "v1 is done when"): M0–M4, with one hot-key action. **Optional**: TinyLFU, second hot-key action, failure scenarios in bench, CI and Docker.

**Blockers and risks to watch early**

1. P0-4 blocks P1-6. Start it now, in parallel with P1-1..P1-5.
2. P0-3 blocks any change to `bench/scenarios.py`. It needs your explicit OK because `CLAUDE.md` locks `bench/`.
3. Cumulative configs are only honest if each earlier feature is real. Because unfinished flags are ignored (`CONTRACT.md:30`), "config 5" can run with a fake TinyLFU and its graph would still be labelled "+ TinyLFU". **Recommendation:** build in config order, or cut features explicitly (P0-3).

---

## 8. Health assessment

| Area | Rating | Evidence |
|---|---|---|
| Architecture and code quality | Good for what exists, but tiny | Small packages, clear names, no comments (rule met, zero comments in product code), no globals. Only 176 lines. The cache will need a refactor for TinyLFU (D1) |
| Reliability and error handling | Cannot judge the system. Cache is sound | Constructors return errors, no panics on normal paths. Latent nil deref (B4). No proxy failure handling exists |
| Performance and scalability | Unverified | Micro numbers only (D5). No end-to-end numbers exist |
| Security | Nothing exposed yet. Gaps are designed in | Parser DoS is covered by the log (size limit, deadlines). Not covered: connection cap (D4), memory by bytes (D3), unauthenticated `/stats` (only safe if bound to loopback, which the harness does) |
| Testing | Strong on the cache, absent elsewhere | 98.3% coverage, race-clean, 30 shuffled repeats. Zero tests of anything proxy-related. Harness cannot verify values (D6) |
| Maintainability | Fair | Good code, but docs contradict (2.1), no VCS (D8), duplicate log row |
| Deployment and production readiness | None | No binary, no CI, no README, no Dockerfile. Harness path on Windows is Unverified |

### Top risks to completion (ranked)

1. **Scope against effort.** The proxy is about 0% built and the contract wants 7 configs. Three of the five features are outside the `notes.md` v1 list. *Mitigation (Recommendation):* decide P0-3 now and treat the smallest honest set as v1.
2. **Silent correctness failures.** Stale values after writes (5.3) and the stats name mismatch (B1) would both produce clean-looking benchmark output with wrong content. *Mitigation:* value-checking integration tests (P1-8) and the M1 acceptance checks.
3. **Contradicting docs.** You could build, or explain in an interview, the wrong product. *Mitigation:* P0-2.
4. **No version control.** One bad edit or sync conflict has no recovery path beyond OneDrive history. *Mitigation:* P0-1.
5. **Benchmark validity.** Backend, proxy and loadgen share one machine (stated in `bench/README.md`). **Assumption:** the OneDrive-synced path may add noise or file locks in `bench/bin` and `bench/results`. *Mitigation:* pause sync or run from a non-synced copy for the final run.
6. **Memory behaviour (D3) and connection floods (D4)** are undecided and will surface only under load.
7. **Toolchain.** `go.mod` needs Go 1.24. Your installed version is Unverified.

---

## 9. Final project status

### 9.1 Status

**Early stage. Foundations only, nothing runnable.**

- **Working now (verified):** cache package, stats counters, fake backend, load generator, runner/report/plots for config 1.
- **Preventing completion:** no `cmd/firebreak`, no RESP stack, no backend pool, no cache-aside path, open stale-insert design, unresolved scope conflict.

### 9.2 Completion percentage and how it was calculated

I split the work into packages and weighted them by effort: Small = 1, Medium = 2, Large = 4. These weights are my judgement, not time estimates. A package counts only when it works and is verified. Partial work earns zero.

| # | Package | Pts | Done |
|---|---|---|---|
| W1 | Cache LRU+TTL | 2 | ✔ |
| W2 | Stats counters | 1 | ✔ |
| W3 | Benchmark harness core (config 1 verified) | 4 | ✔ |
| W4 | Entry point, flags, lifecycle | 1 | |
| W5 | RESP parser and writer | 2 | |
| W6 | Connection handling | 2 | |
| W7 | Backend client and pool | 2 | |
| W8 | Shard router, capacity split | 1 | |
| W9 | Cache-aside GET/SET/DEL, invalidation, stale-insert safety | 4 | |
| W10 | `/stats` endpoint and wiring | 1 | |
| W11 | Integration tests | 2 | |
| W12 | Coalescing | 4 | |
| W13 | In-flight failure handling | 2 | |
| W14 | Hot key detection | 4 | |
| W15 | One hot-key action | 4 | |
| W16 | Full benchmark run and analysis | 2 | |
| W17 | README | 2 | |
| W18 | Housekeeping (VCS, docs, cleanup) | 1 | |
| W19 | Lint and test gates | 1 | |
| | **Essential total** | **42** | **7** |

- **Essential scope: 7 / 42 = 16.7%, about 17%.** Without crediting the harness it is 3 / 38 = 8%.
- **Full contract scope:** add TinyLFU (4), the second hot-key action (4), bench failure/shift scenarios (2). That makes 52 points, so 7 / 52 = **13.5%, about 13%**.
- **Cross-check:** 0 / 24 contract requirements met. The percentage is low-to-moderate only because the harness and cache are real. As a proxy, the project does not exist yet.
- Design work (19 log rows, the sharding and stale-insert discussions) is real progress but earns no points because none of it is code.

### 9.3 What should NOT be worked on yet

- TinyLFU, early refresh, hot-key replication (until P0-3 and M1 are done).
- Failure-injection scenarios in `bench/`.
- Docker, k6, CI, README polish, graph styling.
- Tuning the cache mutex or measuring the "real lock ceiling". Measure after the proxy exists.
- A background expiry sweeper, a hash ring or virtual nodes. You already decided against all three (log, 2026-10-31 and 2026-11-13).
- An HTTP proxy mode. It contradicts the contract.
- Edits to `bench/` without your explicit OK.

### 9.4 Next three tasks

1. **P1-1** `cmd/firebreak/main.go` with all 11 flags (feature flags accepted as no-ops) and validation. Smallest step that lets `run.py` start something. (Small)
2. **P1-2** RESP parser and writer, with fuzz tests. Every other proxy piece depends on it and its design is fully logged. (Medium)
3. **P0-4** Close the stale-insert design and log it, while P1-2 is in progress. It blocks the GET/SET/DEL path. (Medium, OWNER DECISION)

Do P0-1 (version control) before any of them. It takes minutes.

### 9.5 Definition of "Project Complete"

All of the following, with evidence in the repo:

1. `go build ./cmd/firebreak` works with zero dependencies, and the proxy meets every item in `bench/CONTRACT.md` for the features you keep in scope.
2. `gofmt -l`, `go vet`, `golangci-lint` and `go test -race -count=1 ./...` all pass.
3. A test proves exactly one backend call under N concurrent misses. Another proves no stale value after SET or DEL.
4. `python run.py all` (5 seeds) finishes with 0 failed runs and 0 loadgen errors. `results.md` and graphs are generated, saturation warnings are explained, regressions are reported rather than hidden.
5. `README.md` covers every section in notes §11, including honest limitations.
6. You can explain every design decision without notes (the bar set in `notes.md` §1 and §5).
7. Scope is stated once, and the config list in `bench/scenarios.py` matches what was built.

---

## 10. Assumptions and open questions

**Assumptions**

- CONTRACT, CLAUDE.md and the decision log are the current intent, and `notes.md` §3–§6 and §10–§11 are stale.
- OneDrive sync may disturb benchmark runs.
- The effort weights in 9.2 are mine.

**Only you can answer**

1. Which features are v1: just coalescing and hot key detection, or all five?
2. Where is the "hidden v1 blueprint", and does it define milestones?
3. Does a git repo already track this folder from the home directory, or is there none?
4. Which Go version is installed on your PC?

## Appendix: re-running my checks (from the repo root)

```
gofmt -l .
go vet ./...
go test -race -count=1 ./...
go test -race -count=30 -shuffle=on ./...
go test -cover ./...
golangci-lint run ./...
cd bench && go vet ./... && python run.py all --configs 1 --quick --seeds 1
```
