# Firebreak benchmark results

Machine: AMD64 Family 23 Model 104 Stepping 1, AuthenticAMD, 12 logical cores, 5.8 GB RAM, Windows-11-10.0.26300-SP0, go version go1.27.4 windows/amd64.

Backend, proxy and load generator all ran on this one machine, so these numbers compare configurations against each other. They are not production figures.

Every cell is mean ± standard deviation over the seeds in column `n`. The change column is the mean relative to the baseline proxy (config 2).

## A. Steady Zipfian traffic

Fixed 20,000 requests/s from 500 clients, 100,000 keys, 95% reads, 20s measured after 8s warmup. Proxy cache of 10,000 entries over 4 shards, TTL 60s. Backend 10ms per call, capped at 256 concurrent calls.

### Zipf, skew 0.8

| Config | n | Backend calls | vs baseline | Hit ratio | p50 ms | p99 ms | Shard imbalance | Errors |
|---|---|---|---|---|---|---|---|---|
| 1-direct (no proxy) | 5 | 400,049 ± 68 | +72% | 0.00 ± 0.00 | 11.9 ± 0.1 | 43.4 ± 26.8 | n/a | 0 ± 0 |
| 2-baseline (baseline proxy) | 5 | 232,096 ± 413 |  | 0.44 ± 0.00 | 11.3 ± 0.0 | 14.2 ± 0.1 | 1.06 ± 0.00 | 0 ± 0 |
| 3-coalesce (+ coalescing) | 5 | 227,217 ± 329 | -2% | 0.45 ± 0.00 | 11.6 ± 0.3 | 17.5 ± 2.3 | 1.06 ± 0.00 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 208,025 ± 129 | -10% | 0.50 ± 0.00 | 11.1 ± 0.2 | 28.7 ± 30.6 | 1.06 ± 0.00 | 0 ± 0 |
| 5-hotkey (+ hot key detect) | 5 | 207,921 ± 292 | -10% | 0.51 ± 0.00 | 11.0 ± 0.0 | 14.4 ± 0.1 | 1.06 ± 0.00 | 0 ± 0 |
| 6-early (+ early refresh) | 5 | 207,977 ± 323 | -10% | 0.51 ± 0.00 | 10.9 ± 0.0 | 14.3 ± 0.2 | 1.06 ± 0.00 | 0 ± 0 |
| 7-full (+ replication) | 5 | 208,017 ± 294 | -10% | 0.50 ± 0.00 | 11.0 ± 0.1 | 37.0 ± 50.5 | 1.06 ± 0.00 | 0 ± 0 |

### Zipf, skew 0.99

| Config | n | Backend calls | vs baseline | Hit ratio | p50 ms | p99 ms | Shard imbalance | Errors |
|---|---|---|---|---|---|---|---|---|
| 1-direct (no proxy) | 5 | 400,029 ± 7 | +138% | 0.00 ± 0.00 | 11.8 ± 0.0 | 13.5 ± 0.0 | n/a | 0 ± 0 |
| 2-baseline (baseline proxy) | 5 | 167,738 ± 590 |  | 0.61 ± 0.00 | 1.0 ± 0.1 | 24.1 ± 22.9 | 1.15 ± 0.00 | 0 ± 0 |
| 3-coalesce (+ coalescing) | 5 | 135,989 ± 212 | -19% | 0.69 ± 0.00 | 1.0 ± 0.0 | 13.7 ± 0.0 | 1.15 ± 0.00 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 126,098 ± 283 | -25% | 0.72 ± 0.00 | 1.0 ± 0.0 | 15.9 ± 4.3 | 1.15 ± 0.00 | 0 ± 0 |
| 5-hotkey (+ hot key detect) | 5 | 126,084 ± 256 | -25% | 0.72 ± 0.00 | 1.0 ± 0.0 | 13.9 ± 0.1 | 1.15 ± 0.00 | 0 ± 0 |
| 6-early (+ early refresh) | 5 | 126,116 ± 216 | -25% | 0.72 ± 0.00 | 1.0 ± 0.0 | 13.8 ± 0.0 | 1.15 ± 0.00 | 0 ± 0 |
| 7-full (+ replication) | 5 | 102,145 ± 36,617 | -39% | 0.72 ± 0.01 | 7.1 ± 13.3 | 5,954.6 ± 10,312.3 | 1.14 ± 0.00 | 89 ± 198 |

### Zipf, skew 1.2

| Config | n | Backend calls | vs baseline | Hit ratio | p50 ms | p99 ms | Shard imbalance | Errors |
|---|---|---|---|---|---|---|---|---|
| 1-direct (no proxy) | 5 | 404,873 ± 4,414 | +106% | 0.00 ± 0.00 | 386.5 ± 657.5 | 985.7 ± 996.1 | n/a | 0 ± 0 |
| 2-baseline (baseline proxy) | 5 | 196,177 ± 5,479 |  | 0.53 ± 0.02 | 210.4 ± 376.2 | 1,680.4 ± 1,199.8 | 1.40 ± 0.00 | 0 ± 0 |
| 3-coalesce (+ coalescing) | 5 | 67,652 ± 284 | -66% | 0.87 ± 0.00 | 6.4 ± 2.6 | 97.0 ± 46.6 | 1.40 ± 0.00 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 66,243 ± 244 | -66% | 0.88 ± 0.00 | 6.8 ± 1.9 | 135.4 ± 43.7 | 1.40 ± 0.00 | 0 ± 0 |
| 5-hotkey (+ hot key detect) | 5 | 66,197 ± 224 | -66% | 0.88 ± 0.00 | 5.4 ± 2.5 | 109.4 ± 95.3 | 1.40 ± 0.00 | 0 ± 0 |
| 6-early (+ early refresh) | 5 | 66,418 ± 532 | -66% | 0.88 ± 0.00 | 16.9 ± 16.5 | 306.7 ± 182.2 | 1.40 ± 0.00 | 0 ± 0 |
| 7-full (+ replication) | 5 | 65,749 ± 1,068 | -66% | 0.88 ± 0.00 | 12.2 ± 4.1 | 257.0 ± 238.7 | 1.40 ± 0.00 | 0 ± 0 |

### Uniform (control)

| Config | n | Backend calls | vs baseline | Hit ratio | p50 ms | p99 ms | Shard imbalance | Errors |
|---|---|---|---|---|---|---|---|---|
| 1-direct (no proxy) | 5 | 285,946 ± 84,602 | +21% | -0.01 ± 0.01 | 5,748.4 ± 5,563.6 | 13,050.3 ± 8,455.9 | n/a | 32 ± 53 |
| 2-baseline (baseline proxy) | 5 | 236,878 ± 98,888 |  | 0.09 ± 0.00 | 9,204.2 ± 6,883.4 | 12,433.1 ± 7,902.4 | 1.01 ± 0.00 | 62 ± 76 |
| 3-coalesce (+ coalescing) | 5 | 318,719 ± 4,554 | +35% | 0.10 ± 0.00 | 2,740.2 ± 280.1 | 4,671.3 ± 441.8 | 1.01 ± 0.00 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 237,352 ± 127,006 | +0% | 0.10 ± 0.00 | 2,583.2 ± 1,499.9 | 8,262.3 ± 3,593.2 | 1.01 ± 0.00 | 45 ± 101 |
| 5-hotkey (+ hot key detect) | 5 | 119,758 ± 55,826 | -49% | 0.08 ± 0.02 | 8,294.0 ± 6,508.8 | 18,153.9 ± 7,494.8 | 1.01 ± 0.00 | 100 ± 95 |
| 6-early (+ early refresh) | 5 | 170,096 ± 33,424 | -28% | 0.09 ± 0.02 | 7,978.3 ± 3,836.9 | 17,803.4 ± 6,200.4 | 1.01 ± 0.00 | 48 ± 90 |
| 7-full (+ replication) | 5 | 147,097 ± 71,840 | -38% | 0.09 ± 0.01 | 6,634.9 ± 4,255.6 | 15,399.1 ± 7,617.0 | 1.01 ± 0.00 | 69 ± 104 |

## T. Max throughput

Closed loop with 256 clients, Zipf skew 0.99, as fast as the system allows.

| Config | n | Requests/s | vs baseline | p99 ms | Errors |
|---|---|---|---|---|---|
| 1-direct (no proxy) | 5 | 15,289 ± 5,492 | +28% | 54.2 ± 47.2 | 0 ± 0 |
| 2-baseline (baseline proxy) | 5 | 11,924 ± 1,294 |  | 68.8 ± 18.5 | 0 ± 0 |
| 3-coalesce (+ coalescing) | 5 | 13,432 ± 1,765 | +13% | 70.4 ± 25.2 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 17,359 ± 3,075 | +46% | 56.2 ± 16.5 | 0 ± 0 |
| 5-hotkey (+ hot key detect) | 5 | 18,333 ± 3,380 | +54% | 47.8 ± 12.4 | 0 ± 0 |
| 6-early (+ early refresh) | 5 | 15,435 ± 1,700 | +29% | 64.3 ± 13.4 | 0 ± 0 |
| 7-full (+ replication) | 5 | 15,004 ± 2,903 | +26% | 63.1 ± 15.2 | 0 ± 0 |

## B. Stampede on one hot key

All traffic goes to one key at 20,000 requests/s from 1,000 clients. Proxy TTL 3s, backend 50ms per call, capped at 256 concurrent calls. Backend calls and peak concurrency are counted by the fake backend for that key.

| Config | n | Hot key backend calls | vs baseline | Peak concurrent | p99 ms | Max ms | Errors |
|---|---|---|---|---|---|---|---|
| 2-baseline (baseline proxy) | 5 | 6,033 ± 4,882 |  | 180 ± 104 | 10,256.7 ± 7,538.6 | 16,681 ± 11,562 | 253 ± 327 |
| 3-coalesce (+ coalescing) | 5 | 10 ± 0 | -100% | 1 ± 0 | 6,459.9 ± 1,406.6 | 7,911 ± 1,426 | 0 ± 0 |
| 4-tinylfu (+ TinyLFU) | 5 | 10 ± 0 | -100% | 1 ± 0 | 6,724.9 ± 2,592.7 | 8,105 ± 2,649 | 0 ± 0 |
| 5-hotkey (+ hot key detect) | 5 | 10 ± 0 | -100% | 1 ± 0 | 26,678.3 ± 12,009.1 | 29,060 ± 12,576 | 405 ± 255 |
| 6-early (+ early refresh) | 5 | 12 ± 0 | -100% | 1 ± 0 | 8,001.5 ± 13,372.0 | 26,522 ± 11,390 | 235 ± 185 |
| 7-full (+ replication) | 5 | 51 ± 1 | -99% | 2 ± 1 | 13,163.3 ± 12,300.1 | 28,556 ± 6,306 | 379 ± 166 |

## Checks

The load generator reported saturation in these runs, so treat them with care:

- A/uniform/1-direct/seed1
- A/uniform/1-direct/seed2
- A/uniform/1-direct/seed3
- A/uniform/1-direct/seed4
- A/uniform/1-direct/seed5
- A/uniform/2-baseline/seed1
- A/uniform/2-baseline/seed2
- A/uniform/2-baseline/seed3
- A/uniform/2-baseline/seed4
- A/uniform/3-coalesce/seed1
- A/uniform/3-coalesce/seed2
- A/uniform/3-coalesce/seed3
- A/uniform/3-coalesce/seed4
- A/uniform/3-coalesce/seed5
- A/uniform/4-tinylfu/seed1
- A/uniform/4-tinylfu/seed2
- A/uniform/4-tinylfu/seed3
- A/uniform/4-tinylfu/seed4
- A/uniform/4-tinylfu/seed5
- A/uniform/5-hotkey/seed1
- A/uniform/5-hotkey/seed2
- A/uniform/5-hotkey/seed3
- A/uniform/5-hotkey/seed4
- A/uniform/5-hotkey/seed5
- A/uniform/6-early/seed1
- A/uniform/6-early/seed2
- A/uniform/6-early/seed3
- A/uniform/6-early/seed4
- A/uniform/6-early/seed5
- A/uniform/7-full/seed1
- A/uniform/7-full/seed2
- A/uniform/7-full/seed3
- A/uniform/7-full/seed4
- A/uniform/7-full/seed5
- A/zipf0.99/7-full/seed4
- A/zipf0.99/7-full/seed5
- A/zipf1.2/1-direct/seed1
- A/zipf1.2/1-direct/seed2
- A/zipf1.2/1-direct/seed3
- A/zipf1.2/2-baseline/seed1
- A/zipf1.2/2-baseline/seed2
- A/zipf1.2/2-baseline/seed3
- A/zipf1.2/2-baseline/seed4
- A/zipf1.2/2-baseline/seed5
- A/zipf1.2/3-coalesce/seed5
- A/zipf1.2/4-tinylfu/seed2
- A/zipf1.2/4-tinylfu/seed3
- A/zipf1.2/4-tinylfu/seed5
- A/zipf1.2/5-hotkey/seed3
- A/zipf1.2/6-early/seed2
- A/zipf1.2/6-early/seed3
- A/zipf1.2/6-early/seed4
- A/zipf1.2/6-early/seed5
- A/zipf1.2/7-full/seed1
- A/zipf1.2/7-full/seed2
- A/zipf1.2/7-full/seed3
- A/zipf1.2/7-full/seed4
- A/zipf1.2/7-full/seed5
- B/stampede/2-baseline/seed1
- B/stampede/2-baseline/seed2
- B/stampede/2-baseline/seed3
- B/stampede/2-baseline/seed4
- B/stampede/3-coalesce/seed2
- B/stampede/3-coalesce/seed3
- B/stampede/3-coalesce/seed4
- B/stampede/3-coalesce/seed5
- B/stampede/4-tinylfu/seed1
- B/stampede/4-tinylfu/seed3
- B/stampede/4-tinylfu/seed4
- B/stampede/4-tinylfu/seed5
- B/stampede/5-hotkey/seed1
- B/stampede/5-hotkey/seed2
- B/stampede/5-hotkey/seed3
- B/stampede/5-hotkey/seed4
- B/stampede/5-hotkey/seed5
- B/stampede/6-early/seed1
- B/stampede/6-early/seed2
- B/stampede/6-early/seed3
- B/stampede/6-early/seed4
- B/stampede/6-early/seed5
- B/stampede/7-full/seed1
- B/stampede/7-full/seed2
- B/stampede/7-full/seed3
- B/stampede/7-full/seed4
- B/stampede/7-full/seed5
- T/zipf0.99/1-direct/seed3
- T/zipf0.99/1-direct/seed4
- T/zipf0.99/1-direct/seed5
- T/zipf0.99/2-baseline/seed1
- T/zipf0.99/2-baseline/seed2
- T/zipf0.99/2-baseline/seed3
- T/zipf0.99/2-baseline/seed4
- T/zipf0.99/2-baseline/seed5
- T/zipf0.99/3-coalesce/seed1
- T/zipf0.99/3-coalesce/seed2
- T/zipf0.99/3-coalesce/seed3
- T/zipf0.99/3-coalesce/seed4
- T/zipf0.99/3-coalesce/seed5
- T/zipf0.99/4-tinylfu/seed1
- T/zipf0.99/4-tinylfu/seed2
- T/zipf0.99/4-tinylfu/seed3
- T/zipf0.99/4-tinylfu/seed4
- T/zipf0.99/4-tinylfu/seed5
- T/zipf0.99/5-hotkey/seed1
- T/zipf0.99/5-hotkey/seed2
- T/zipf0.99/5-hotkey/seed3
- T/zipf0.99/5-hotkey/seed4
- T/zipf0.99/5-hotkey/seed5
- T/zipf0.99/6-early/seed1
- T/zipf0.99/6-early/seed2
- T/zipf0.99/6-early/seed3
- T/zipf0.99/6-early/seed4
- T/zipf0.99/6-early/seed5
- T/zipf0.99/7-full/seed1
- T/zipf0.99/7-full/seed2
- T/zipf0.99/7-full/seed3
- T/zipf0.99/7-full/seed4
- T/zipf0.99/7-full/seed5

## Method notes

- Open loop runs send at a fixed rate and measure latency from the intended send time, so a stalled system cannot hide its tail latency.
- Warmup is excluded. Backend counters are reset when measurement starts, and proxy counters are reported as a delta over the measured window.
- A request that returns an error or times out counts as an error and its latency is still included.
- Each run starts a fresh backend and a fresh proxy, so every run begins with a cold cache.
