package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"

	"firebreak/internal/proxy"
)

func main() {
	cfg := proxy.DefaultConfig()
	listen := flag.String("listen", "127.0.0.1:6380", "RESP address clients connect to")
	admin := flag.String("admin", "127.0.0.1:9100", "HTTP address serving /stats")
	flag.StringVar(&cfg.Backend, "backend", "127.0.0.1:7000", "RESP address of the backend")
	flag.DurationVar(&cfg.TTL, "ttl", cfg.TTL, "cache entry lifetime")
	flag.IntVar(&cfg.CacheSize, "cache-size", cfg.CacheSize, "max cached entries across all shards")
	flag.IntVar(&cfg.Shards, "shards", cfg.Shards, "number of cache shards")
	flag.IntVar(&cfg.MaxRequestSize, "max-request-size", cfg.MaxRequestSize, "max bytes of one request")
	flag.DurationVar(&cfg.PoolMaxWait, "pool-max-wait", cfg.PoolMaxWait, "max wait for a free backend connection")
	flag.BoolVar(&cfg.Coalesce, "coalesce", false, "one backend call per key, other misses wait for it")
	flag.Bool("tinylfu", false, "not built yet, accepted and ignored")
	flag.Bool("hotkey-detect", false, "not built yet, accepted and ignored")
	flag.Bool("early-refresh", false, "not built yet, accepted and ignored")
	flag.Bool("replicate-hot", false, "not built yet, accepted and ignored")
	flag.Parse()

	p, err := proxy.New(cfg)
	if err != nil {
		fatal(err)
	}
	clients, err := net.Listen("tcp", *listen)
	if err != nil {
		fatal(err)
	}
	adminLn, err := net.Listen("tcp", *admin)
	if err != nil {
		fatal(err)
	}
	go func() {
		fatal(http.Serve(adminLn, p.StatsHandler()))
	}()
	fatal(p.Serve(clients))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "firebreak:", err)
	os.Exit(1)
}
