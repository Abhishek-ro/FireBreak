#!/usr/bin/env python3
import argparse
import ctypes
import json
import os
import platform
import shutil
import socket
import subprocess
import sys
import time
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

import scenarios as sc

BENCH_DIR = Path(__file__).resolve().parent
REPO_DIR = BENCH_DIR.parent
EXE = ".exe" if os.name == "nt" else ""


def raise_fd_limit():
    try:
        import resource
        soft, hard = resource.getrlimit(resource.RLIMIT_NOFILE)
        target = hard if hard != resource.RLIM_INFINITY else 65536
        resource.setrlimit(resource.RLIMIT_NOFILE, (target, hard))
    except Exception:
        pass


def cpu_name():
    try:
        with open("/proc/cpuinfo") as f:
            for line in f:
                if line.lower().startswith("model name"):
                    return line.split(":", 1)[1].strip()
    except Exception:
        pass
    if sys.platform == "darwin":
        try:
            return subprocess.check_output(["sysctl", "-n", "machdep.cpu.brand_string"], text=True).strip()
        except Exception:
            pass
    return os.environ.get("PROCESSOR_IDENTIFIER") or platform.processor() or None


def total_ram_gb():
    try:
        with open("/proc/meminfo") as f:
            for line in f:
                if line.startswith("MemTotal"):
                    return round(int(line.split()[1]) / 1024 / 1024, 1)
    except Exception:
        pass
    if sys.platform == "darwin":
        try:
            return round(int(subprocess.check_output(["sysctl", "-n", "hw.memsize"], text=True)) / 1024 ** 3, 1)
        except Exception:
            pass
    if os.name == "nt":
        try:
            class MEMSTAT(ctypes.Structure):
                _fields_ = [("dwLength", ctypes.c_ulong), ("dwMemoryLoad", ctypes.c_ulong),
                            ("ullTotalPhys", ctypes.c_ulonglong), ("ullAvailPhys", ctypes.c_ulonglong),
                            ("ullTotalPageFile", ctypes.c_ulonglong), ("ullAvailPageFile", ctypes.c_ulonglong),
                            ("ullTotalVirtual", ctypes.c_ulonglong), ("ullAvailVirtual", ctypes.c_ulonglong),
                            ("ullAvailExtendedVirtual", ctypes.c_ulonglong)]
            m = MEMSTAT()
            m.dwLength = ctypes.sizeof(MEMSTAT)
            ctypes.windll.kernel32.GlobalMemoryStatusEx(ctypes.byref(m))
            return round(m.ullTotalPhys / 1024 ** 3, 1)
        except Exception:
            pass
    return None


def go_version():
    try:
        return subprocess.check_output(["go", "version"], text=True).strip()
    except Exception:
        return None


def write_hardware(results_dir):
    info = {
        "cpu": cpu_name(),
        "logical_cores": os.cpu_count(),
        "ram_gb": total_ram_gb(),
        "os": platform.platform(),
        "go": go_version(),
        "python": platform.python_version(),
        "recorded_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
        "note": "backend, proxy and load generator all ran on this one machine",
    }
    results_dir.mkdir(parents=True, exist_ok=True)
    (results_dir / "hardware.json").write_text(json.dumps(info, indent=2))
    return info


def go_build(out, pkg, cwd):
    if shutil.which("go") is None:
        sys.exit("go is not installed or not on PATH")
    out.parent.mkdir(parents=True, exist_ok=True)
    r = subprocess.run(["go", "build", "-o", str(out), pkg], cwd=cwd)
    if r.returncode != 0:
        sys.exit(f"go build failed for {pkg}")


def wait_port(addr, timeout, proc=None):
    host, port = addr.rsplit(":", 1)
    deadline = time.time() + timeout
    while time.time() < deadline:
        if proc is not None and proc.poll() is not None:
            return False
        try:
            with socket.create_connection((host, int(port)), timeout=0.5):
                return True
        except OSError:
            time.sleep(0.1)
    return False


def http_ok(url, timeout):
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=1) as r:
                if r.status == 200:
                    return True
        except Exception:
            time.sleep(0.1)
    return False


def http_post(url):
    req = urllib.request.Request(url, data=b"", method="POST")
    with urllib.request.urlopen(req, timeout=5) as r:
        r.read()


def stop(proc):
    if proc is None or proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()


def start_backend(bin_dir, scn, log_dir):
    b = scn["backend"]
    cmd = [str(bin_dir / f"fakebackend{EXE}"),
           "--listen", sc.BACKEND_RESP, "--admin", sc.BACKEND_ADMIN.replace("http://", ""),
           "--latency", b["latency"], "--jitter", b["jitter"],
           "--max-concurrency", str(b["max_concurrency"])]
    log = open(log_dir / "backend.log", "w")
    proc = subprocess.Popen(cmd, stdout=log, stderr=subprocess.STDOUT)
    if not http_ok(sc.BACKEND_ADMIN + "/healthz", 10):
        stop(proc)
        sys.exit("fake backend did not come up, see results/logs/backend.log")
    return proc


def start_proxy(proxy_bin, scn, flags, log_dir):
    p = scn["proxy"]
    cmd = [str(proxy_bin),
           "--listen", sc.PROXY_RESP, "--admin", sc.PROXY_ADMIN.replace("http://", ""),
           "--backend", sc.BACKEND_RESP, "--ttl", p["ttl"],
           "--cache-size", str(p["cache_size"]), "--shards", str(p["shards"])] + flags
    log = open(log_dir / "proxy.log", "w")
    proc = subprocess.Popen(cmd, stdout=log, stderr=subprocess.STDOUT)
    if not wait_port(sc.PROXY_RESP, 15, proc):
        stop(proc)
        sys.exit("proxy did not start listening on " + sc.PROXY_RESP + ", see results/logs/proxy.log\ncommand: " + " ".join(cmd))
    return proc


def run_one(scn_id, scn, config, variant, seed, args, bin_dir, proxy_bin, results_dir):
    raw = results_dir / "raw" / scn_id / variant / config
    prefix = raw / f"seed{seed}"
    if (raw / f"seed{seed}.json").exists() and not args.force:
        print(f"[skip] {scn_id}/{variant}/{config}/seed{seed}")
        return True
    raw.mkdir(parents=True, exist_ok=True)
    log_dir = results_dir / "logs"
    log_dir.mkdir(parents=True, exist_ok=True)

    load = dict(scn["load"])
    if args.quick:
        load.update(scn["quick_load"])
    if args.duration:
        load["duration"] = args.duration
    if args.warmup is not None:
        load["warmup"] = args.warmup
    if args.rate is not None and load["rate"] > 0:
        load["rate"] = args.rate
    if args.clients:
        load["clients"] = args.clients
    if args.keys and load["keys"] > 1:
        load["keys"] = args.keys

    (results_dir / "raw" / scn_id / "params.json").write_text(
        json.dumps({"load": load, "backend": scn["backend"], "proxy": scn["proxy"]}, indent=2))

    wl = scn["variants"][variant]
    flags = sc.config_flags(config)
    label = f"{scn_id}/{variant}/{config}/seed{seed}"

    backend = start_backend(bin_dir, scn, log_dir)
    proxy = None
    try:
        if flags is not None:
            proxy = start_proxy(proxy_bin, scn, flags, log_dir)
        if scn["watch"]:
            http_post(sc.BACKEND_ADMIN + f"/watch?key={sc.HOT_KEY}")
        target = sc.BACKEND_RESP if flags is None else sc.PROXY_RESP
        cmd = [str(bin_dir / f"loadgen{EXE}"),
               "--target", target, "--clients", str(load["clients"]),
               "--duration", f"{load['duration']}s", "--warmup", f"{load['warmup']}s",
               "--keys", str(load["keys"]), "--dist", wl["dist"], "--skew", str(wl["skew"]),
               "--read-ratio", str(load["read_ratio"]), "--rate", str(load["rate"]),
               "--seed", str(seed), "--label", label, "--out", str(prefix),
               "--backend-admin", sc.BACKEND_ADMIN]
        if flags is not None:
            cmd += ["--proxy-admin", sc.PROXY_ADMIN]
        r = subprocess.run(cmd)
        proxy_died = proxy is not None and proxy.poll() is not None
    finally:
        stop(proxy)
        stop(backend)

    if r.returncode != 0 or proxy_died:
        why = "proxy crashed during the run, see results/logs/proxy.log" if proxy_died else "load generator failed"
        print(f"[FAILED] {label}: {why}")
        for suffix in (".json", ".timeline.csv", ".backend_timeline.csv"):
            f = Path(str(prefix) + suffix)
            if f.exists():
                f.unlink()
        return False
    return True


def pick(arg, all_items, key=lambda x: x):
    if not arg:
        return list(all_items)
    wanted = [a.strip() for a in arg.split(",") if a.strip()]
    out = []
    for item in all_items:
        k = key(item)
        if any(k == w or k.startswith(w + "-") for w in wanted):
            out.append(item)
    return out


def do_run(args):
    raise_fd_limit()
    results_dir = (BENCH_DIR / args.out).resolve()
    bin_dir = BENCH_DIR / "bin"

    scn_ids = [s.strip() for s in args.scenarios.split(",") if s.strip()]
    for s in scn_ids:
        if s not in sc.SCENARIOS:
            sys.exit(f"unknown scenario {s}, choose from {', '.join(sc.SCENARIOS)}")

    plan = []
    for sid in scn_ids:
        scn = sc.SCENARIOS[sid]
        configs = pick(args.configs, scn["configs"])
        variants = list(scn["variants"])
        if args.quick:
            variants = scn["quick_variants"]
        if args.variants:
            variants = [v for v in scn["variants"] if v in args.variants.split(",")]
        for variant in variants:
            for config in configs:
                for seed in range(1, args.seeds + 1):
                    plan.append((sid, scn, config, variant, seed))
    if not plan:
        sys.exit("nothing to run with those filters")

    print("building load generator and fake backend")
    go_build(bin_dir / f"fakebackend{EXE}", "./cmd/fakebackend", BENCH_DIR)
    go_build(bin_dir / f"loadgen{EXE}", "./cmd/loadgen", BENCH_DIR)

    proxy_bin = None
    if any(sc.config_flags(p[2]) is not None for p in plan):
        if args.proxy_bin:
            proxy_bin = Path(args.proxy_bin).resolve()
            if not proxy_bin.exists():
                sys.exit(f"proxy binary not found: {proxy_bin}")
        else:
            pkg_dir = REPO_DIR / args.proxy_pkg
            if not pkg_dir.exists():
                sys.exit(f"proxy package {pkg_dir} does not exist yet. Build the proxy first, "
                         f"pass --proxy-pkg/--proxy-bin, or run only the direct config with --configs 1")
            proxy_bin = bin_dir / f"firebreak{EXE}"
            print(f"building proxy from {args.proxy_pkg}")
            go_build(proxy_bin, args.proxy_pkg, REPO_DIR)

    hw = write_hardware(results_dir)
    print(f"hardware: {hw['cpu']}, {hw['logical_cores']} logical cores, {hw['ram_gb']} GB RAM")
    print(f"{len(plan)} runs planned")

    failed = 0
    started = time.time()
    for i, (sid, scn, config, variant, seed) in enumerate(plan, 1):
        print(f"--- run {i}/{len(plan)}: {sid}/{variant}/{config}/seed{seed}")
        if not run_one(sid, scn, config, variant, seed, args, bin_dir, proxy_bin, results_dir):
            failed += 1
    print(f"finished in {(time.time() - started) / 60:.1f} min, {failed} failed")
    return failed


def main():
    ap = argparse.ArgumentParser(description="Firebreak benchmark runner")
    ap.add_argument("command", choices=["run", "report", "all"], nargs="?", default="all")
    ap.add_argument("--scenarios", default="A,T,B", help="comma list of A, T, B")
    ap.add_argument("--configs", default="", help="comma list of config numbers or names, e.g. 1,2,3")
    ap.add_argument("--variants", default="", help="comma list of variants, e.g. zipf0.99,uniform")
    ap.add_argument("--seeds", type=int, default=5)
    ap.add_argument("--quick", action="store_true", help="short runs, fewer variants, for smoke testing")
    ap.add_argument("--duration", type=int, default=0, help="override measured seconds")
    ap.add_argument("--warmup", type=int, default=None, help="override warmup seconds")
    ap.add_argument("--rate", type=float, default=None, help="override target rps for open loop scenarios")
    ap.add_argument("--clients", type=int, default=0)
    ap.add_argument("--keys", type=int, default=0)
    ap.add_argument("--proxy-pkg", default="./cmd/firebreak", help="proxy package, relative to the repo root")
    ap.add_argument("--proxy-bin", default="", help="prebuilt proxy binary, skips building")
    ap.add_argument("--out", default="results")
    ap.add_argument("--force", action="store_true", help="rerun even if a result already exists")
    args = ap.parse_args()

    failed = 0
    if args.command in ("run", "all"):
        failed = do_run(args)
    if args.command in ("report", "all"):
        import report
        report.main((BENCH_DIR / args.out).resolve())
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
