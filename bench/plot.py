import csv
import math
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
from matplotlib.ticker import FuncFormatter

import scenarios as sc

SURFACE = "#fcfcfb"
INK = "#0b0b0b"
INK2 = "#52514e"
MUTED = "#898781"
GRID = "#e1e0d9"
AXIS = "#c3c2b7"

CONFIG_COLORS = {
    "1-direct": "#898781",
    "2-baseline": "#2a78d6",
    "3-coalesce": "#eb6834",
    "4-tinylfu": "#1baf7a",
    "5-hotkey": "#eda100",
    "6-early": "#e87ba4",
    "7-full": "#008300",
}

VARIANT_TITLES = {
    "zipf0.8": "Zipf, skew 0.8",
    "zipf0.99": "Zipf, skew 0.99",
    "zipf1.2": "Zipf, skew 1.2",
    "uniform": "Uniform (control)",
    "stampede": "One hot key, TTL 3s",
}

TICK_LABELS = {
    "1-direct": "no proxy",
    "2-baseline": "baseline",
    "3-coalesce": "+ coalesce",
    "4-tinylfu": "+ TinyLFU",
    "5-hotkey": "+ hot key\ndetect",
    "6-early": "+ early\nrefresh",
    "7-full": "+ replicate",
}


def apply_style():
    plt.rcParams.update({
        "figure.facecolor": SURFACE,
        "axes.facecolor": SURFACE,
        "savefig.facecolor": SURFACE,
        "font.family": "sans-serif",
        "font.sans-serif": ["DejaVu Sans", "Arial", "Liberation Sans"],
        "text.color": INK,
        "axes.labelcolor": INK2,
        "axes.edgecolor": AXIS,
        "xtick.color": INK2,
        "ytick.color": MUTED,
        "axes.spines.top": False,
        "axes.spines.right": False,
        "axes.grid": True,
        "axes.axisbelow": True,
        "grid.color": GRID,
        "grid.linewidth": 0.6,
        "axes.titlesize": 11,
        "axes.titleweight": "regular",
        "axes.titlecolor": INK,
    })


def values(rows, scn, variant, config, metric):
    out = []
    for r in rows:
        if r["scenario"] == scn and r["variant"] == variant and r["config"] == config:
            v = r.get(metric)
            if v is not None and v != "":
                out.append(float(v))
    return out


def configs_present(rows, scn, variant):
    have = {r["config"] for r in rows if r["scenario"] == scn and r["variant"] == variant}
    return [c for c, _ in sc.CONFIGS if c in have]


def variants_present(rows, scn):
    have = {r["variant"] for r in rows if r["scenario"] == scn}
    return [v for v in sc.SCENARIOS[scn]["variants"] if v in have]


def fmt_count(v):
    if v >= 1e6:
        return f"{v / 1e6:.2f}M"
    if v >= 1e4:
        return f"{v / 1e3:.0f}k"
    if v >= 1e3:
        return f"{v / 1e3:.1f}k"
    return f"{v:.0f}"


def fmt_ms(v):
    return f"{v:.1f}" if v < 100 else f"{v:.0f}"


def fmt_ratio(v):
    out = f"{v:.2f}"
    return "0.00" if out == "-0.00" else out


def axis_number(v, _pos=None):
    if abs(v) >= 1e6:
        return f"{v / 1e6:g}M"
    if abs(v) >= 1e3:
        return f"{v / 1e3:g}k"
    return f"{v:g}"


def bar_panel(ax, rows, scn, variant, metric, fmt, log=False):
    configs = configs_present(rows, scn, variant)
    means, stds, ok = [], [], []
    for c in configs:
        v = values(rows, scn, variant, c, metric)
        if v:
            means.append(float(np.mean(v)))
            stds.append(float(np.std(v, ddof=1)) if len(v) > 1 else 0.0)
            ok.append(c)
    if not ok:
        ax.set_visible(False)
        return False
    x = np.arange(len(ok))
    colors = [CONFIG_COLORS[c] for c in ok]
    bottom = 0.5 if log else 0
    heights = [max(m, bottom) - bottom for m in means]
    ax.bar(x, heights, bottom=bottom, color=colors, width=0.62, zorder=3, linewidth=0)
    if any(s > 0 for s in stds):
        ax.errorbar(x, means, yerr=stds, fmt="none", ecolor=INK2, elinewidth=1, capsize=3, zorder=4)
    top = max(m + s for m, s in zip(means, stds))
    for xi, m, s in zip(x, means, stds):
        ax.annotate(fmt(m), (xi, m + s), xytext=(0, 4), textcoords="offset points",
                    ha="center", va="bottom", fontsize=8.5, color=INK)
    ax.set_xticks(x)
    ax.set_xticklabels([TICK_LABELS[c] for c in ok], fontsize=8.5)
    ax.tick_params(axis="x", length=0)
    ax.grid(axis="x", visible=False)
    if log:
        ax.set_yscale("log")
        ax.set_ylim(bottom, top * 4)
    else:
        ax.set_ylim(0, top * 1.15 if top > 0 else 1)
    ax.yaxis.set_major_formatter(FuncFormatter(axis_number))
    ax.yaxis.set_minor_formatter(FuncFormatter(lambda v, p: ""))
    return True


def bar_figure(rows, scn, metric, ylabel, title, fname, fmt, outdir, variants=None, log=False):
    variants = variants or variants_present(rows, scn)
    if not variants:
        return None
    n = len(variants)
    cols = 2 if n > 1 else 1
    nrows = math.ceil(n / cols)
    fig, axes = plt.subplots(nrows, cols, figsize=(6.4 * cols, 3.9 * nrows), squeeze=False)
    drew = False
    for ax, variant in zip(axes.flat, variants):
        if bar_panel(ax, rows, scn, variant, metric, fmt, log):
            drew = True
            if n > 1:
                ax.set_title(VARIANT_TITLES.get(variant, variant), loc="left")
            ax.set_ylabel(ylabel)
    for ax in list(axes.flat)[n:]:
        ax.set_visible(False)
    if not drew:
        plt.close(fig)
        return None
    fig.suptitle(title, x=0.01, ha="left", fontsize=13, color=INK)
    fig.tight_layout(rect=(0, 0, 1, 0.96))
    path = outdir / fname
    fig.savefig(path, dpi=160)
    plt.close(fig)
    return path


def read_csv_cols(path):
    with open(path, newline="") as f:
        r = csv.DictReader(f)
        rows = list(r)
    return rows


def first_seed_file(results_dir, scn, variant, config, suffix):
    d = results_dir / "raw" / scn / variant / config
    files = sorted(d.glob(f"seed*{suffix}"), key=lambda p: int(p.name.split(".")[0][4:]))
    return files[0] if files else None


def timeline_figure(rows, results_dir, outdir, kind):
    scn, variant = "B", "stampede"
    configs = configs_present(rows, scn, variant)
    if not configs:
        return None
    n = len(configs)
    cols = 3 if n > 3 else n
    nrows = math.ceil(n / cols)
    fig, axes = plt.subplots(nrows, cols, figsize=(4.6 * cols, 2.9 * nrows), squeeze=False, sharex=True, sharey=True)
    drew = False
    for ax, config in zip(axes.flat, configs):
        color = CONFIG_COLORS[config]
        if kind == "calls":
            f = first_seed_file(results_dir, scn, variant, config, ".backend_timeline.csv")
            if not f:
                continue
            data = read_csv_cols(f)
            t = np.array([float(r["t_ms"]) / 1000 for r in data])
            y = np.array([float(r["watch_calls"]) for r in data])
            ax.step(t, y, where="post", color=color, linewidth=1.4)
        else:
            f = first_seed_file(results_dir, scn, variant, config, ".timeline.csv")
            if not f:
                continue
            data = read_csv_cols(f)
            t = np.array([float(r["second"]) for r in data])
            y = np.array([float(r["p99_ms"]) for r in data])
            ax.plot(t, y, color=color, linewidth=1.4)
        drew = True
        ax.set_title(TICK_LABELS[config].replace("\n", " "), loc="left", fontsize=10)
        if kind == "calls":
            ax.set_yscale("symlog", linthresh=1)
            ax.set_ylim(0, None)
        else:
            ax.set_yscale("log")
        ax.yaxis.set_major_formatter(FuncFormatter(axis_number))
        ax.yaxis.set_minor_formatter(FuncFormatter(lambda v, p: ""))
    for ax in list(axes.flat)[n:]:
        ax.set_visible(False)
    if not drew:
        plt.close(fig)
        return None
    for ax in axes[-1]:
        ax.set_xlabel("seconds into the measured window")
    for ax in axes[:, 0]:
        ax.set_ylabel("calls to backend per 100ms" if kind == "calls" else "p99 latency, ms")
    title = ("Backend calls for the hot key over time (symlog scale)" if kind == "calls"
             else "Client p99 latency per second (log scale)")
    fig.suptitle(title + ", seed 1", x=0.01, ha="left", fontsize=13, color=INK)
    fig.tight_layout(rect=(0, 0, 1, 0.95))
    name = "B_backend_calls_over_time.png" if kind == "calls" else "B_p99_over_time.png"
    path = outdir / name
    fig.savefig(path, dpi=160)
    plt.close(fig)
    return path


def make_plots(rows, results_dir):
    apply_style()
    outdir = results_dir / "graphs"
    outdir.mkdir(parents=True, exist_ok=True)
    made = []

    def add(p):
        if p:
            made.append(p)

    add(bar_figure(rows, "A", "backend_calls", "backend calls in measured window",
                   "Scenario A: backend calls (lower is better)", "A_backend_calls.png", fmt_count, outdir))
    add(bar_figure(rows, "A", "p99_ms", "p99 latency, ms",
                   "Scenario A: p99 latency at a fixed rate (lower is better)", "A_p99.png", fmt_ms, outdir))
    add(bar_figure(rows, "A", "effective_hit_ratio", "1 - backend GETs / client GETs",
                   "Scenario A: effective hit ratio (higher is better)", "A_hit_ratio.png", fmt_ratio, outdir))
    add(bar_figure(rows, "A", "shard_imbalance", "busiest shard / mean shard",
                   "Scenario A: shard load imbalance (1.0 is even)", "A_shard_imbalance.png", fmt_ratio, outdir))
    add(bar_figure(rows, "T", "throughput_rps", "requests per second",
                   "Scenario T: max throughput (higher is better)", "T_throughput.png", fmt_count, outdir))
    add(bar_figure(rows, "B", "watch_calls", "backend calls for the hot key (log scale)",
                   "Scenario B: hot key backend calls (lower is better)",
                   "B_hotkey_backend_calls.png", fmt_count, outdir, log=True))
    add(bar_figure(rows, "B", "watch_max_inflight", "peak concurrent requests (log scale)",
                   "Scenario B: peak concurrent hot key requests at the backend (lower is better)",
                   "B_hotkey_peak_inflight.png", fmt_count, outdir, log=True))
    add(timeline_figure(rows, results_dir, outdir, "calls"))
    add(timeline_figure(rows, results_dir, outdir, "p99"))
    return made
