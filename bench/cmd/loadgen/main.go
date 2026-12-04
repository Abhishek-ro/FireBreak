package main

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	singleKey      = "hot:0"
	lagTick        = 10 * time.Millisecond
	lagWarnMs      = 5.0
	cpuWarnFrac    = 0.75
	redialBackoff  = 50 * time.Millisecond
	statsHTTPLimit = 5 * time.Second
)

type options struct {
	target       string
	clients      int
	duration     time.Duration
	warmup       time.Duration
	keys         int
	dist         string
	skew         float64
	readRatio    float64
	valueSize    int
	seed         int64
	rate         float64
	timeout      time.Duration
	out          string
	label        string
	backendAdmin string
	proxyAdmin   string
}

type keySpace struct {
	dist     string
	n        int
	cdf      []float64
	total    float64
	keyBulks [][]byte
}

func buildKeySpace(o options) *keySpace {
	n := o.keys
	if o.dist == "single" {
		n = 1
	}
	ks := &keySpace{dist: o.dist, n: n, keyBulks: make([][]byte, n)}
	for i := 0; i < n; i++ {
		name := singleKey
		if o.dist != "single" {
			name = "key:" + strconv.Itoa(i)
		}
		ks.keyBulks[i] = []byte("$" + strconv.Itoa(len(name)) + "\r\n" + name + "\r\n")
	}
	if o.dist == "zipf" {
		ks.cdf = make([]float64, n)
		sum := 0.0
		for i := 0; i < n; i++ {
			sum += 1.0 / math.Pow(float64(i+1), o.skew)
			ks.cdf[i] = sum
		}
		ks.total = sum
	}
	return ks
}

func (ks *keySpace) pick(rng *rand.Rand) int {
	switch ks.dist {
	case "zipf":
		i := sort.SearchFloat64s(ks.cdf, rng.Float64()*ks.total)
		if i >= ks.n {
			i = ks.n - 1
		}
		return i
	case "uniform":
		return rng.Intn(ks.n)
	}
	return 0
}

type clientStats struct {
	lat    [][]uint32
	errs   []uint32
	reads  int64
	writes int64
}

type runState struct {
	opts       options
	ks         *keySpace
	valueBulk  []byte
	measStart  atomic.Int64
	measEnd    atomic.Int64
	stopAt     atomic.Int64
	nsec       int
	lagMu      sync.Mutex
	lagSamples []float64
}

func readLineSlice(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(line, "\r\n"), nil
}

func readReply(r *bufio.Reader) (bool, error) {
	t, err := r.ReadByte()
	if err != nil {
		return false, err
	}
	switch t {
	case '+', ':':
		_, err = readLineSlice(r)
		return false, err
	case '-':
		_, err = readLineSlice(r)
		return true, err
	case '$':
		line, err := readLineSlice(r)
		if err != nil {
			return false, err
		}
		n, err := strconv.Atoi(string(line))
		if err != nil {
			return false, err
		}
		if n >= 0 {
			if _, err := r.Discard(n + 2); err != nil {
				return false, err
			}
		}
		return false, nil
	case '*':
		line, err := readLineSlice(r)
		if err != nil {
			return false, err
		}
		n, err := strconv.Atoi(string(line))
		if err != nil {
			return false, err
		}
		anyErr := false
		for i := 0; i < n; i++ {
			e, err := readReply(r)
			if err != nil {
				return false, err
			}
			anyErr = anyErr || e
		}
		return anyErr, nil
	}
	return false, fmt.Errorf("unexpected reply type %q", t)
}

func (st *runState) runClient(id int, wg *sync.WaitGroup, out *clientStats) {
	defer wg.Done()
	o := st.opts
	rng := rand.New(rand.NewSource(o.seed*1000003 + int64(id)))
	out.lat = make([][]uint32, st.nsec)
	out.errs = make([]uint32, st.nsec)

	var interval time.Duration
	if o.rate > 0 {
		interval = time.Duration(float64(time.Second) * float64(o.clients) / o.rate)
	}
	next := time.Now()
	if interval > 0 {
		next = next.Add(time.Duration(float64(interval) * float64(id) / float64(o.clients)))
	}

	var conn net.Conn
	var rd *bufio.Reader
	buf := make([]byte, 0, 512)
	dial := func() bool {
		for time.Now().UnixNano() < st.stopAt.Load() {
			c, err := net.DialTimeout("tcp", o.target, time.Second)
			if err == nil {
				conn = c
				rd = bufio.NewReaderSize(c, 16<<10)
				return true
			}
			time.Sleep(redialBackoff)
		}
		return false
	}
	if !dial() {
		return
	}
	defer func() {
		if conn != nil {
			conn.Close()
		}
	}()

	for {
		var start time.Time
		if interval > 0 {
			intended := next
			next = next.Add(interval)
			if intended.UnixNano() >= st.stopAt.Load() {
				return
			}
			if wait := time.Until(intended); wait > 200*time.Microsecond {
				time.Sleep(wait)
			}
			start = intended
		} else {
			start = time.Now()
			if start.UnixNano() >= st.stopAt.Load() {
				return
			}
		}

		isRead := o.readRatio >= 1.0 || rng.Float64() < o.readRatio
		kb := st.ks.keyBulks[st.ks.pick(rng)]
		buf = buf[:0]
		if isRead {
			buf = append(buf, "*2\r\n$3\r\nGET\r\n"...)
			buf = append(buf, kb...)
		} else {
			buf = append(buf, "*3\r\n$3\r\nSET\r\n"...)
			buf = append(buf, kb...)
			buf = append(buf, st.valueBulk...)
		}

		failed := false
		conn.SetDeadline(time.Now().Add(o.timeout))
		if _, err := conn.Write(buf); err != nil {
			failed = true
		} else if isErr, err := readReply(rd); err != nil {
			failed = true
		} else if isErr {
			failed = true
		}
		done := time.Now()

		ms := st.measStart.Load()
		me := st.measEnd.Load()
		dn := done.UnixNano()
		if ms != 0 && dn >= ms && (me == 0 || dn < me) {
			sec := int((dn - ms) / int64(time.Second))
			if sec >= st.nsec {
				sec = st.nsec - 1
			}
			lat := done.Sub(start)
			if lat < 0 {
				lat = 0
			}
			us := lat.Microseconds()
			if us > math.MaxUint32 {
				us = math.MaxUint32
			}
			out.lat[sec] = append(out.lat[sec], uint32(us))
			if failed {
				out.errs[sec]++
			}
			if isRead {
				out.reads++
			} else {
				out.writes++
			}
		}

		if failed {
			conn.Close()
			conn = nil
			if !dial() {
				return
			}
		}
	}
}

func (st *runState) lagProbe(stop <-chan struct{}) {
	for {
		next := time.Now().Add(lagTick)
		select {
		case <-stop:
			return
		case <-time.After(time.Until(next)):
		}
		late := time.Since(next)
		ms := st.measStart.Load()
		me := st.measEnd.Load()
		now := time.Now().UnixNano()
		if ms != 0 && now >= ms && (me == 0 || now < me) {
			st.lagMu.Lock()
			st.lagSamples = append(st.lagSamples, float64(late.Microseconds())/1000.0)
			st.lagMu.Unlock()
		}
	}
}

var httpClient = &http.Client{Timeout: statsHTTPLimit}

func httpGetJSON(url string) (map[string]interface{}, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: status %d", url, resp.StatusCode)
	}
	var m map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %v", url, err)
	}
	return m, nil
}

func httpPost(url string) error {
	resp, err := httpClient.Post(url, "text/plain", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: status %d", url, resp.StatusCode)
	}
	return nil
}

func allNumbers(a []interface{}) bool {
	for _, v := range a {
		if _, ok := v.(float64); !ok {
			return false
		}
	}
	return true
}

func statsDelta(p0, p1 map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v1 := range p1 {
		v0, had := p0[k]
		switch t := v1.(type) {
		case float64:
			if f0, ok := v0.(float64); had && ok {
				out[k] = t - f0
			} else {
				out[k] = t
			}
		case []interface{}:
			a0, ok := v0.([]interface{})
			if had && ok && len(a0) == len(t) && allNumbers(t) && allNumbers(a0) {
				d := make([]interface{}, len(t))
				for i := range t {
					d[i] = t[i].(float64) - a0[i].(float64)
				}
				out[k] = d
			} else {
				out[k] = t
			}
		default:
			out[k] = v1
		}
	}
	return out
}

func pct(sorted []uint32, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx]) / 1000.0
}

func sortU32(a []uint32) {
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
}

type latencyOut struct {
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P90  float64 `json:"p90"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	P999 float64 `json:"p999"`
	Max  float64 `json:"max"`
}

type generatorOut struct {
	LagP99Ms    float64  `json:"lag_p99_ms"`
	LagMaxMs    float64  `json:"lag_max_ms"`
	CPUCores    float64  `json:"cpu_cores_used"`
	NumCPU      int      `json:"num_cpu"`
	CPUFraction float64  `json:"cpu_fraction"`
	Saturated   bool     `json:"saturated"`
	Warnings    []string `json:"warnings"`
}

type resultOut struct {
	Label      string                 `json:"label"`
	Params     map[string]interface{} `json:"params"`
	Requests   int                    `json:"requests"`
	Reads      int64                  `json:"reads"`
	Writes     int64                  `json:"writes"`
	Errors     int                    `json:"errors"`
	DurationS  float64                `json:"duration_s"`
	Throughput float64                `json:"throughput_rps"`
	TargetRate float64                `json:"target_rps"`
	Latency    latencyOut             `json:"latency_ms"`
	Generator  generatorOut           `json:"generator"`
	Backend    map[string]interface{} `json:"backend"`
	Proxy      map[string]interface{} `json:"proxy"`
	ProxyError string                 `json:"proxy_stats_error,omitempty"`
	BackendErr string                 `json:"backend_stats_error,omitempty"`
	Derived    map[string]interface{} `json:"derived"`
}

func num(m map[string]interface{}, k string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[k].(float64)
	return v, ok
}

func writeTimeline(path string, st *runState, stats []*clientStats, secDur float64) {
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "timeline: %v\n", err)
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"second", "requests", "errors", "p50_ms", "p99_ms", "max_ms"})
	for s := 0; s < st.nsec; s++ {
		var all []uint32
		var errs uint32
		for _, c := range stats {
			all = append(all, c.lat[s]...)
			errs += c.errs[s]
		}
		if len(all) == 0 {
			continue
		}
		sortU32(all)
		w.Write([]string{
			strconv.Itoa(s), strconv.Itoa(len(all)), strconv.Itoa(int(errs)),
			fmt.Sprintf("%.3f", pct(all, 0.50)), fmt.Sprintf("%.3f", pct(all, 0.99)),
			fmt.Sprintf("%.3f", float64(all[len(all)-1])/1000.0),
		})
	}
	w.Flush()
}

func writeBackendTimeline(path, adminURL string) {
	resp, err := httpClient.Get(adminURL + "/timeline")
	if err != nil {
		fmt.Fprintf(os.Stderr, "backend timeline: %v\n", err)
		return
	}
	defer resp.Body.Close()
	var tl struct {
		BucketMs int     `json:"bucket_ms"`
		All      []int64 `json:"all"`
		Watch    []int64 `json:"watch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tl); err != nil {
		fmt.Fprintf(os.Stderr, "backend timeline: %v\n", err)
		return
	}
	f, err := os.Create(path)
	if err != nil {
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"t_ms", "all_calls", "watch_calls"})
	for i := range tl.All {
		var wc int64
		if i < len(tl.Watch) {
			wc = tl.Watch[i]
		}
		w.Write([]string{strconv.Itoa(i * tl.BucketMs), strconv.FormatInt(tl.All[i], 10), strconv.FormatInt(wc, 10)})
	}
	w.Flush()
}

func main() {
	var o options
	flag.StringVar(&o.target, "target", "127.0.0.1:6380", "address to send load to")
	flag.IntVar(&o.clients, "clients", 100, "concurrent connections")
	flag.DurationVar(&o.duration, "duration", 30*time.Second, "measured duration")
	flag.DurationVar(&o.warmup, "warmup", 10*time.Second, "warmup before measuring")
	flag.IntVar(&o.keys, "keys", 100000, "key space size")
	flag.StringVar(&o.dist, "dist", "zipf", "key distribution: zipf, uniform, single")
	flag.Float64Var(&o.skew, "skew", 0.99, "zipf exponent")
	flag.Float64Var(&o.readRatio, "read-ratio", 0.95, "fraction of GETs, the rest are SETs")
	flag.IntVar(&o.valueSize, "value-size", 128, "SET value size in bytes")
	flag.Int64Var(&o.seed, "seed", 1, "random seed")
	flag.Float64Var(&o.rate, "rate", 0, "total requests per second, 0 means closed loop at max speed")
	flag.DurationVar(&o.timeout, "timeout", 5*time.Second, "per request timeout")
	flag.StringVar(&o.out, "out", "", "output path prefix, writes <out>.json and CSV timelines")
	flag.StringVar(&o.label, "label", "", "free text label stored in the result")
	flag.StringVar(&o.backendAdmin, "backend-admin", "", "fake backend admin URL, used to reset counters and collect stats")
	flag.StringVar(&o.proxyAdmin, "proxy-admin", "", "proxy admin URL serving /stats")
	flag.Parse()

	if o.dist != "zipf" && o.dist != "uniform" && o.dist != "single" {
		fmt.Fprintln(os.Stderr, "dist must be zipf, uniform or single")
		os.Exit(2)
	}
	if o.clients < 1 || o.keys < 1 {
		fmt.Fprintln(os.Stderr, "clients and keys must be positive")
		os.Exit(2)
	}

	probe, err := net.DialTimeout("tcp", o.target, 2*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot reach target %s: %v\n", o.target, err)
		os.Exit(1)
	}
	probe.Close()

	st := &runState{opts: o, ks: buildKeySpace(o)}
	st.valueBulk = []byte("$" + strconv.Itoa(o.valueSize) + "\r\n" + strings.Repeat("v", o.valueSize) + "\r\n")
	st.nsec = int(math.Ceil(o.duration.Seconds())) + 1

	startNs := time.Now().UnixNano()
	st.stopAt.Store(startNs + int64(o.warmup) + int64(o.duration) + int64(2*time.Second))

	stats := make([]*clientStats, o.clients)
	var wg sync.WaitGroup
	for i := 0; i < o.clients; i++ {
		stats[i] = &clientStats{}
		wg.Add(1)
		go st.runClient(i, &wg, stats[i])
	}
	stopLag := make(chan struct{})
	go st.lagProbe(stopLag)

	time.Sleep(o.warmup)

	var p0 map[string]interface{}
	var proxyErr, backendErr string
	if o.backendAdmin != "" {
		if err := httpPost(o.backendAdmin + "/reset"); err != nil {
			backendErr = err.Error()
		}
	}
	if o.proxyAdmin != "" {
		p0, err = httpGetJSON(o.proxyAdmin + "/stats")
		if err != nil {
			proxyErr = err.Error()
		}
	}
	cpu0 := processCPUTime()
	measStartTime := time.Now()
	st.measStart.Store(measStartTime.UnixNano())
	st.measEnd.Store(measStartTime.Add(o.duration).UnixNano())
	st.stopAt.Store(measStartTime.Add(o.duration).UnixNano())

	time.Sleep(time.Until(measStartTime.Add(o.duration)))
	cpu1 := processCPUTime()
	wall := time.Since(measStartTime)

	var backend, p1 map[string]interface{}
	if o.backendAdmin != "" {
		backend, err = httpGetJSON(o.backendAdmin + "/stats")
		if err != nil {
			backendErr = err.Error()
		}
		if o.out != "" {
			os.MkdirAll(filepath.Dir(o.out), 0o755)
			writeBackendTimeline(o.out+".backend_timeline.csv", o.backendAdmin)
		}
	}
	if o.proxyAdmin != "" && p0 != nil {
		p1, err = httpGetJSON(o.proxyAdmin + "/stats")
		if err != nil {
			proxyErr = err.Error()
		}
	}

	wg.Wait()
	close(stopLag)

	var merged []uint32
	var reads, writes int64
	var errCount int
	var sum float64
	for _, c := range stats {
		reads += c.reads
		writes += c.writes
		for s := 0; s < st.nsec; s++ {
			merged = append(merged, c.lat[s]...)
			errCount += int(c.errs[s])
		}
	}
	for _, v := range merged {
		sum += float64(v)
	}
	sortU32(merged)
	n := len(merged)
	res := resultOut{
		Label:      o.label,
		Requests:   n,
		Reads:      reads,
		Writes:     writes,
		Errors:     errCount,
		DurationS:  wall.Seconds(),
		TargetRate: o.rate,
		Backend:    backend,
		BackendErr: backendErr,
		ProxyError: proxyErr,
		Derived:    map[string]interface{}{},
		Params: map[string]interface{}{
			"target": o.target, "clients": o.clients, "duration_s": o.duration.Seconds(),
			"warmup_s": o.warmup.Seconds(), "keys": o.keys, "dist": o.dist, "skew": o.skew,
			"read_ratio": o.readRatio, "value_size": o.valueSize, "seed": o.seed, "rate": o.rate,
		},
	}
	if n > 0 {
		res.Throughput = float64(n) / wall.Seconds()
		res.Latency = latencyOut{
			Mean: sum / float64(n) / 1000.0,
			P50:  pct(merged, 0.50), P90: pct(merged, 0.90), P95: pct(merged, 0.95),
			P99: pct(merged, 0.99), P999: pct(merged, 0.999),
			Max: float64(merged[n-1]) / 1000.0,
		}
	}

	if p0 != nil && p1 != nil {
		res.Proxy = statsDelta(p0, p1)
		if arr, ok := res.Proxy["per_shard_requests"].([]interface{}); ok && len(arr) > 0 && allNumbers(arr) {
			var total, mx float64
			for _, v := range arr {
				f := v.(float64)
				total += f
				if f > mx {
					mx = f
				}
			}
			if total > 0 {
				res.Derived["shard_imbalance"] = mx / (total / float64(len(arr)))
			}
		}
		h, okh := num(res.Proxy, "hits")
		m, okm := num(res.Proxy, "misses")
		if okh && okm && h+m > 0 {
			res.Derived["proxy_hit_ratio"] = h / (h + m)
		}
	}
	if backend != nil {
		if tc, ok := num(backend, "total_calls"); ok && n > 0 {
			res.Derived["backend_calls"] = tc
			res.Derived["backend_calls_per_request"] = tc / float64(n)
		}
		if g, ok := num(backend, "gets"); ok && reads > 0 {
			res.Derived["effective_hit_ratio"] = 1 - g/float64(reads)
		}
	}

	var lagSorted []uint32
	var lagMax float64
	st.lagMu.Lock()
	for _, l := range st.lagSamples {
		if l < 0 {
			l = 0
		}
		lagSorted = append(lagSorted, uint32(l*1000))
		if l > lagMax {
			lagMax = l
		}
	}
	st.lagMu.Unlock()
	sortU32(lagSorted)
	lagP99 := pct(lagSorted, 0.99)
	cpuCores := (cpu1 - cpu0).Seconds() / wall.Seconds()
	numCPU := runtime.NumCPU()
	frac := cpuCores / float64(numCPU)
	gen := generatorOut{LagP99Ms: lagP99, LagMaxMs: lagMax, CPUCores: cpuCores, NumCPU: numCPU, CPUFraction: frac, Warnings: []string{}}
	if lagP99 > lagWarnMs {
		gen.Saturated = true
		gen.Warnings = append(gen.Warnings, fmt.Sprintf("scheduler lag p99 %.1fms (limit %.0fms): load generator or machine is saturated", lagP99, lagWarnMs))
	}
	if frac > cpuWarnFrac {
		gen.Saturated = true
		gen.Warnings = append(gen.Warnings, fmt.Sprintf("load generator used %.2f of %d cores (%.0f%%): it may be the bottleneck", cpuCores, numCPU, frac*100))
	}
	if o.rate > 0 && res.Throughput < 0.95*o.rate {
		gen.Warnings = append(gen.Warnings, fmt.Sprintf("achieved %.0f rps, below 95%% of the %.0f rps target", res.Throughput, o.rate))
	}
	res.Generator = gen

	fmt.Printf("loadgen %s: %d requests, %.0f rps, errors=%d, p50=%.2fms p95=%.2fms p99=%.2fms max=%.2fms\n",
		o.label, n, res.Throughput, errCount, res.Latency.P50, res.Latency.P95, res.Latency.P99, res.Latency.Max)
	if bc, ok := res.Derived["backend_calls"]; ok {
		fmt.Printf("  backend calls=%.0f  effective hit ratio=%v\n", bc.(float64), res.Derived["effective_hit_ratio"])
	}
	if proxyErr != "" {
		fmt.Printf("  proxy stats unavailable: %s\n", proxyErr)
	}
	for _, w := range gen.Warnings {
		fmt.Printf("  WARNING: %s\n", w)
	}

	if o.out != "" {
		if err := os.MkdirAll(filepath.Dir(o.out), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "out dir: %v\n", err)
			os.Exit(1)
		}
		writeTimeline(o.out+".timeline.csv", st, stats, wall.Seconds())
		f, err := os.Create(o.out + ".json")
		if err != nil {
			fmt.Fprintf(os.Stderr, "result file: %v\n", err)
			os.Exit(1)
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		enc.Encode(res)
		f.Close()
	}
	if n == 0 {
		fmt.Fprintln(os.Stderr, "no requests completed in the measured window")
		os.Exit(1)
	}
}
