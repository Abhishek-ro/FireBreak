import csv
import json
import statistics
from pathlib import Path

import plot
import scenarios as sc

FIELDS = [
    "scenario", "variant", "config", "seed", "requests", "throughput_rps", "target_rps", "errors",
    "p50_ms", "p95_ms", "p99_ms", "p999_ms", "max_ms", "mean_ms",
    "backend_calls", "backend_gets", "backend_sets", "backend_max_inflight",
    "watch_calls", "watch_max_inflight", "effective_hit_ratio", "backend_calls_per_request",
    "shard_imbalance", "proxy_hit_ratio", "coalesced_waiters",
    "generator_saturated", "lag_p99_ms", "loadgen_cpu_cores",
]

METRICS = [f for f in FIELDS if f not in ("scenario", "variant", "config", "seed", "generator_saturated")]


def flatten(scn, variant, config, seed, d):
    lat = d.get("latency_ms") or {}
    b = d.get("backend") or {}
    px = d.get("proxy") or {}
    der = d.get("derived") or {}
    gen = d.get("generator") or {}
    return {
        "scenario": scn, "variant": variant, "config": config, "seed": seed,
        "requests": d.get("requests"), "throughput_rps": d.get("throughput_rps"),
        "target_rps": d.get("target_rps"), "errors": d.get("errors"),
        "p50_ms": lat.get("p50"), "p95_ms": lat.get("p95"), "p99_ms": lat.get("p99"),
        "p999_ms": lat.get("p999"), "max_ms": lat.get("max"), "mean_ms": lat.get("mean"),
        "backend_calls": b.get("total_calls"), "backend_gets": b.get("gets"), "backend_sets": b.get("sets"),
        "backend_max_inflight": b.get("max_inflight"),
        "watch_calls": b.get("watch_calls") if b.get("watch_key") else None,
        "watch_max_inflight": b.get("watch_max_inflight") if b.get("watch_key") else None,
        "effective_hit_ratio": der.get("effective_hit_ratio"),
        "backend_calls_per_request": der.get("backend_calls_per_request"),
        "shard_imbalance": der.get("shard_imbalance"),
        "proxy_hit_ratio": der.get("proxy_hit_ratio"),
        "coalesced_waiters": px.get("coalesced_waiters"),
        "generator_saturated": gen.get("saturated"),
        "lag_p99_ms": gen.get("lag_p99_ms"),
        "loadgen_cpu_cores": gen.get("cpu_cores_used"),
    }


def collect(results_dir):
    rows = []
    raw = results_dir / "raw"
    if not raw.exists():
        return rows
    for f in sorted(raw.glob("*/*/*/seed*.json")):
        scn, variant, config = f.parent.parent.parent.name, f.parent.parent.name, f.parent.name
        seed = int(f.name.split(".")[0][4:])
        d = json.loads(f.read_text())
        rows.append(flatten(scn, variant, config, seed, d))
    return rows


def write_runs(rows, results_dir):
    with open(results_dir / "runs.csv", "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=FIELDS)
        w.writeheader()
        for r in rows:
            w.writerow({k: ("" if r[k] is None else r[k]) for k in FIELDS})


def aggregate(rows):
    groups = {}
    for r in rows:
        groups.setdefault((r["scenario"], r["variant"], r["config"]), []).append(r)
    out = []
    for (scn, variant, config), rs in groups.items():
        row = {"scenario": scn, "variant": variant, "config": config, "n": len(rs)}
        for m in METRICS:
            vals = [float(r[m]) for r in rs if r[m] is not None]
            row[m + "_mean"] = statistics.fmean(vals) if vals else None
            row[m + "_std"] = statistics.stdev(vals) if len(vals) > 1 else (0.0 if vals else None)
        out.append(row)
    return out


def write_summary(agg, results_dir):
    cols = ["scenario", "variant", "config", "n"] + [m + s for m in METRICS for s in ("_mean", "_std")]
    with open(results_dir / "summary.csv", "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=cols)
        w.writeheader()
        for r in agg:
            w.writerow({k: ("" if r.get(k) is None else r[k]) for k in cols})


def cell(row, metric, fmt):
    m, s = row.get(metric + "_mean"), row.get(metric + "_std")
    if m is None:
        return "n/a"
    if row["n"] > 1 and s is not None:
        return f"{fmt(m)} ± {fmt(s)}"
    return fmt(m)


def f0(v):
    return f"{v:,.0f}"


def f1(v):
    return f"{v:,.1f}"


def f2(v):
    out = f"{v:,.2f}"
    return "0.00" if out == "-0.00" else out


def delta_vs_baseline(row, base, metric):
    if base is None or row["config"] == base["config"]:
        return ""
    a, b = row.get(metric + "_mean"), base.get(metric + "_mean")
    if a is None or not b:
        return "n/a"
    pct = (a - b) / b * 100
    return f"{pct:+.0f}%"


def table(lines, header, body):
    lines.append("| " + " | ".join(header) + " |")
    lines.append("|" + "|".join(["---"] * len(header)) + "|")
    for r in body:
        lines.append("| " + " | ".join(r) + " |")
    lines.append("")


def build_markdown(agg, rows, results_dir):
    hw = {}
    hf = results_dir / "hardware.json"
    if hf.exists():
        hw = json.loads(hf.read_text())
    lines = ["# Firebreak benchmark results", ""]
    lines.append(f"Machine: {hw.get('cpu')}, {hw.get('logical_cores')} logical cores, {hw.get('ram_gb')} GB RAM, {hw.get('os')}, {hw.get('go')}.")
    lines.append("")
    lines.append("Backend, proxy and load generator all ran on this one machine, so these numbers compare configurations against each other. They are not production figures.")
    lines.append("")
    lines.append("Every cell is mean ± standard deviation over the seeds in column `n`. The change column is the mean relative to the baseline proxy (config 2).")
    lines.append("")

    def params(scn):
        f = results_dir / "raw" / scn / "params.json"
        return json.loads(f.read_text()) if f.exists() else None

    def sel(scn, variant):
        rs = [a for a in agg if a["scenario"] == scn and a["variant"] == variant]
        order = {c: i for i, (c, _) in enumerate(sc.CONFIGS)}
        return sorted(rs, key=lambda a: order[a["config"]])

    def label(c):
        return f"{c} ({sc.CONFIG_LABELS[c]})"

    pa = params("A")
    if pa:
        lines += ["## A. Steady Zipfian traffic", "",
                  f"Fixed {pa['load']['rate']:,.0f} requests/s from {pa['load']['clients']} clients, {pa['load']['keys']:,} keys, {int(pa['load']['read_ratio'] * 100)}% reads, "
                  f"{pa['load']['duration']}s measured after {pa['load']['warmup']}s warmup. "
                  f"Proxy cache of {pa['proxy']['cache_size']:,} entries over {pa['proxy']['shards']} shards, TTL {pa['proxy']['ttl']}. "
                  f"Backend {pa['backend']['latency']} per call, capped at {pa['backend']['max_concurrency']} concurrent calls.", ""]
    for variant in sc.SCENARIOS["A"]["variants"]:
        rs = sel("A", variant)
        if not rs:
            continue
        base = next((r for r in rs if r["config"] == "2-baseline"), None)
        lines += [f"### {plot.VARIANT_TITLES[variant]}", ""]
        body = []
        for r in rs:
            body.append([label(r["config"]), str(r["n"]), cell(r, "backend_calls", f0),
                         delta_vs_baseline(r, base, "backend_calls"),
                         cell(r, "effective_hit_ratio", f2), cell(r, "p50_ms", f1), cell(r, "p99_ms", f1),
                         cell(r, "shard_imbalance", f2), cell(r, "errors", f0)])
        table(lines, ["Config", "n", "Backend calls", "vs baseline", "Hit ratio", "p50 ms", "p99 ms", "Shard imbalance", "Errors"], body)

    rs = sel("T", "zipf0.99")
    if rs:
        base = next((r for r in rs if r["config"] == "2-baseline"), None)
        pt = params("T")
        desc = "Closed loop, Zipf skew 0.99, as fast as the system allows."
        if pt:
            desc = f"Closed loop with {pt['load']['clients']} clients, Zipf skew 0.99, as fast as the system allows."
        lines += ["## T. Max throughput", "", desc, ""]
        body = [[label(r["config"]), str(r["n"]), cell(r, "throughput_rps", f0),
                 delta_vs_baseline(r, base, "throughput_rps"), cell(r, "p99_ms", f1), cell(r, "errors", f0)] for r in rs]
        table(lines, ["Config", "n", "Requests/s", "vs baseline", "p99 ms", "Errors"], body)

    rs = sel("B", "stampede")
    if rs:
        base = next((r for r in rs if r["config"] == "2-baseline"), None)
        pb = params("B") or {"load": sc.SCENARIOS["B"]["load"], "proxy": sc.SCENARIOS["B"]["proxy"], "backend": sc.SCENARIOS["B"]["backend"]}
        lines += ["## B. Stampede on one hot key", "",
                  f"All traffic goes to one key at {pb['load']['rate']:,.0f} requests/s from {pb['load']['clients']:,} clients. "
                  f"Proxy TTL {pb['proxy']['ttl']}, backend {pb['backend']['latency']} per call, capped at {pb['backend']['max_concurrency']} concurrent calls. "
                  "Backend calls and peak concurrency are counted by the fake backend for that key.", ""]
        body = [[label(r["config"]), str(r["n"]), cell(r, "watch_calls", f0), delta_vs_baseline(r, base, "watch_calls"),
                 cell(r, "watch_max_inflight", f0), cell(r, "p99_ms", f1), cell(r, "max_ms", f0), cell(r, "errors", f0)] for r in rs]
        table(lines, ["Config", "n", "Hot key backend calls", "vs baseline", "Peak concurrent", "p99 ms", "Max ms", "Errors"], body)

    flagged = sorted({(r["scenario"], r["variant"], r["config"], r["seed"]) for r in rows if r["generator_saturated"]})
    lines += ["## Checks", ""]
    if flagged:
        lines.append("The load generator reported saturation in these runs, so treat them with care:")
        lines.append("")
        for s in flagged:
            lines.append(f"- {s[0]}/{s[1]}/{s[2]}/seed{s[3]}")
    else:
        lines.append("No run reported a saturated load generator.")
    lines.append("")
    lines += ["## Method notes", "",
              "- Open loop runs send at a fixed rate and measure latency from the intended send time, so a stalled system cannot hide its tail latency.",
              "- Warmup is excluded. Backend counters are reset when measurement starts, and proxy counters are reported as a delta over the measured window.",
              "- A request that returns an error or times out counts as an error and its latency is still included.",
              "- Each run starts a fresh backend and a fresh proxy, so every run begins with a cold cache.",
              ""]
    return "\n".join(lines)


def main(results_dir):
    rows = collect(results_dir)
    if not rows:
        print("no results found in", results_dir)
        return
    results_dir.mkdir(parents=True, exist_ok=True)
    write_runs(rows, results_dir)
    agg = aggregate(rows)
    write_summary(agg, results_dir)
    (results_dir / "results.md").write_text(build_markdown(agg, rows, results_dir))
    made = plot.make_plots(rows, results_dir)
    print(f"{len(rows)} runs -> runs.csv, summary.csv, results.md, {len(made)} graphs in {results_dir / 'graphs'}")
