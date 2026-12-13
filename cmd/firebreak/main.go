package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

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
	flag.BoolVar(&cfg.TinyLFU, "tinylfu", false, "TinyLFU admission and eviction instead of plain LRU")
	flag.BoolVar(&cfg.HotkeyDetect, "hotkey-detect", false, "Space-Saving heavy hitters")
	flag.Float64Var(&cfg.HotkeyShare, "hotkey-share", cfg.HotkeyShare, "share of recent requests that makes a key hot, above 0 and at most 1")
	flag.BoolVar(&cfg.EarlyRefresh, "early-refresh", false, "refresh hot keys before they expire")
	flag.BoolVar(&cfg.ReplicateHot, "replicate-hot", false, "replicate hot keys across shards")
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
	stop := make(chan struct{})
	go p.RunHotKeys(stop)

	adminSrv := &http.Server{Handler: p.StatsHandler()}
	go func() {
		if err := adminSrv.Serve(adminLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal(err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		close(stop)
		adminSrv.Close()
		clients.Close()
	}()

	if err := p.Serve(clients); err != nil && !errors.Is(err, net.ErrClosed) {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "firebreak:", err)
	os.Exit(1)
}
