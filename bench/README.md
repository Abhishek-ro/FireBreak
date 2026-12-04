# Firebreak benchmark

Measures a hot-key-aware caching proxy before and after each feature. Needs Go, Python 3 and matplotlib + numpy for the graphs (`pip install matplotlib numpy`).

## Run it

```
python run.py all --quick
python run.py all
python run.py run --configs 1
python run.py report
```

- `--quick`: short runs, one seed, two workloads. About 10 minutes with every config. Use it to check things work.
- Default: 5 seeds per config. Roughly 1.5 to 2 hours with every config. `--seeds 3` makes it shorter.
- `--configs 1,2,3` runs only those configs. Config 1 needs no proxy, so it works today.
- `--scenarios A,T,B` picks scenarios. `--variants zipf0.99,uniform` picks workloads for A.
- Finished runs are skipped when you rerun, `--force` redoes them.
- `make bench` and `make quick` are the same commands. On Windows without make, use the python commands.
- The proxy is built from `./cmd/firebreak` in the repo root. Use `--proxy-pkg` for another package or `--proxy-bin` for a prebuilt binary.

## Configs

Each config adds one thing on top of the previous one.

| Config | Flags |
|---|---|
| 1-direct | no proxy, load goes straight to the backend |
| 2-baseline | none |
| 3-coalesce | `--coalesce` |
| 4-tinylfu | + `--tinylfu` |
| 5-hotkey | + `--hotkey-detect` |
| 6-early | + `--early-refresh` |
| 7-full | + `--replicate-hot` |

## Scenarios

- **A**: steady Zipfian traffic at a fixed rate, skew 0.8, 0.99, 1.2 plus a uniform control. Backend calls, hit ratio, p99, shard imbalance.
- **T**: closed loop, as fast as possible. Throughput.
- **B**: all traffic on one key with a 3s TTL and a slow backend. Backend calls and peak concurrency for that key at each expiry.

Failure injection (shard down, backend slowed mid-run) and a mid-run shift of the hot key set are not built yet. They need proxy features that do not exist, so they come later.

## Output

Everything lands in `results/`:

- `results.md`: tables to paste into the README
- `graphs/*.png`: the graphs
- `runs.csv`: one row per run
- `summary.csv`: mean and standard deviation per config
- `hardware.json`: machine details
- `raw/`: per-run JSON plus per-second latency and 100ms backend call timelines

## Reading the numbers honestly

- Backend, proxy and load generator share one machine. Compare configs with each other only.
- Fixed rate runs measure latency from the intended send time, so stalls show up in the tail.
- Each run starts a cold backend and proxy. Warmup is excluded from the numbers.
- The load generator warns when it looks saturated. Those runs are listed in `results.md` under Checks.
- If a feature makes a number worse, the graph shows it. Do not tune the harness to hide that.
- Hit ratio is `1 - backend GETs / client GETs`, taken from the fake backend. It goes below zero if the proxy makes extra backend calls, like refreshes.

See `CONTRACT.md` for what the proxy has to implement.
