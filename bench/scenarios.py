BACKEND_RESP = "127.0.0.1:7000"
BACKEND_ADMIN = "http://127.0.0.1:7001"
PROXY_RESP = "127.0.0.1:6380"
PROXY_ADMIN = "http://127.0.0.1:9100"
HOT_KEY = "hot:0"

CONFIGS = [
    ("1-direct", None),
    ("2-baseline", []),
    ("3-coalesce", ["--coalesce"]),
    ("4-tinylfu", ["--coalesce", "--tinylfu"]),
    ("5-hotkey", ["--coalesce", "--tinylfu", "--hotkey-detect"]),
    ("6-early", ["--coalesce", "--tinylfu", "--hotkey-detect", "--early-refresh"]),
    ("7-full", ["--coalesce", "--tinylfu", "--hotkey-detect", "--early-refresh", "--replicate-hot"]),
]

CONFIG_LABELS = {
    "1-direct": "no proxy",
    "2-baseline": "baseline proxy",
    "3-coalesce": "+ coalescing",
    "4-tinylfu": "+ TinyLFU",
    "5-hotkey": "+ hot key detect",
    "6-early": "+ early refresh",
    "7-full": "+ replication",
}

ZIPF_VARIANTS = {
    "zipf0.8": {"dist": "zipf", "skew": 0.8},
    "zipf0.99": {"dist": "zipf", "skew": 0.99},
    "zipf1.2": {"dist": "zipf", "skew": 1.2},
    "uniform": {"dist": "uniform", "skew": 0.0},
}

SCENARIOS = {
    "A": {
        "title": "Steady Zipfian traffic",
        "configs": [c[0] for c in CONFIGS],
        "variants": ZIPF_VARIANTS,
        "quick_variants": ["zipf0.99", "uniform"],
        "backend": {"latency": "10ms", "jitter": "2ms", "max_concurrency": 256},
        "proxy": {"ttl": "60s", "cache_size": 10000, "shards": 4},
        "load": {"keys": 100000, "clients": 500, "rate": 20000, "read_ratio": 0.95,
                 "duration": 20, "warmup": 8},
        "quick_load": {"duration": 8, "warmup": 4},
        "watch": False,
    },
    "T": {
        "title": "Max throughput (closed loop)",
        "configs": [c[0] for c in CONFIGS],
        "variants": {"zipf0.99": ZIPF_VARIANTS["zipf0.99"]},
        "quick_variants": ["zipf0.99"],
        "backend": {"latency": "10ms", "jitter": "2ms", "max_concurrency": 256},
        "proxy": {"ttl": "60s", "cache_size": 10000, "shards": 4},
        "load": {"keys": 100000, "clients": 256, "rate": 0, "read_ratio": 0.95,
                 "duration": 15, "warmup": 5},
        "quick_load": {"duration": 6, "warmup": 3},
        "watch": False,
    },
    "B": {
        "title": "Stampede on one hot key",
        "configs": [c[0] for c in CONFIGS if c[0] != "1-direct"],
        "variants": {"stampede": {"dist": "single", "skew": 0.0}},
        "quick_variants": ["stampede"],
        "backend": {"latency": "50ms", "jitter": "5ms", "max_concurrency": 256},
        "proxy": {"ttl": "3s", "cache_size": 10000, "shards": 4},
        "load": {"keys": 1, "clients": 1000, "rate": 20000, "read_ratio": 1.0,
                 "duration": 30, "warmup": 5},
        "quick_load": {"duration": 15, "warmup": 4},
        "watch": True,
    },
}


def config_flags(name):
    for n, flags in CONFIGS:
        if n == name:
            return flags
    raise KeyError(name)
