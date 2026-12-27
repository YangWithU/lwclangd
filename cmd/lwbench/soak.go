package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// soakSample is one RSS/HWM sample in a soak report.
type soakSample struct {
	TS    float64 `json:"t_s"`
	RSSKB int64   `json:"rss_kb"`
	HWMKB int64   `json:"hwm_kb"`
}

// freeLocalPort returns an unused TCP port on 127.0.0.1.
func freeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected listener address %v", ln.Addr())
	}
	return addr.Port, nil
}

// fetchHeapProfile downloads the debug=1 heap profile from the serve pprof
// endpoint and writes it to path.
func fetchHeapProfile(port int, path string) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/debug/pprof/heap?debug=1", port)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// runSoak implements the soak mode: warm serve, continuous rotating navigation
// requests throttled to --qps, periodic RSS/HWM sampling and a growth verdict.
func runSoak(ctx context.Context, opts options, stdout, stderr io.Writer) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	corpus, err := resolveCorpus(opts.corpus)
	if err != nil {
		return err
	}
	cacheRoot, err := filepath.Abs(opts.cacheRoot)
	if err != nil {
		return err
	}
	opts.corpus = corpus
	opts.cacheRoot = cacheRoot
	samples, err := collectSamples(corpus, 200)
	if err != nil {
		return err
	}

	extraEnv := map[string]string{}
	pprofPort := 0
	if opts.heapProfile != "" {
		port, err := freeLocalPort()
		if err != nil {
			return fmt.Errorf("allocate pprof port: %w", err)
		}
		pprofPort = port
		extraEnv["LWCLANGD_PPROF_ADDR"] = fmt.Sprintf("127.0.0.1:%d", port)
	}

	started := time.Now()
	readyCtx, readyCancel := context.WithTimeout(ctx, opts.timeout)
	c, err := startServe(readyCtx, opts, extraEnv)
	readyCancel()
	if err != nil {
		return err
	}
	defer c.forceKill()
	pid := c.cmd.Process.Pid

	t0 := time.Now()
	stopSampling := make(chan struct{})
	sampled := make(chan []soakSample, 1)
	go func() {
		var out []soakSample
		take := func() {
			st, err := readProcStatus(pid)
			if err != nil {
				return
			}
			ts := math.Round(time.Since(t0).Seconds()*1000) / 1000
			out = append(out, soakSample{TS: ts, RSSKB: st.RSSKB, HWMKB: st.HWMKB})
		}
		take()
		ticker := time.NewTicker(opts.interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopSampling:
				take()
				sampled <- out
				return
			case <-ticker.C:
				take()
			}
		}
	}()

	opened := make(map[string]bool)
	deadline := t0.Add(opts.duration)
	requestGap := time.Duration(float64(time.Second) / opts.qps)
	next := t0
	total := 0
	errCount := 0
	latencies := make([]float64, 0, 64)
	firstErrLogged := false

loop:
	for i := 0; ; i++ {
		if !time.Now().Before(deadline) {
			break
		}
		if wait := time.Until(next); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				break loop
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		s := samples[i%len(samples)]
		kind := soakKinds[i%len(soakKinds)]
		reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
		start := time.Now()
		_, reqErr := executeQueryRequest(reqCtx, c, kind, s, opened)
		latencyMS := time.Since(start).Seconds() * 1000
		reqCancel()
		total++
		latencies = append(latencies, latencyMS)
		if reqErr != nil {
			errCount++
			if !firstErrLogged {
				firstErrLogged = true
				_, _ = fmt.Fprintf(stderr, "lwbench: soak request error: %v\n", reqErr)
			}
		}
		next = next.Add(requestGap)
		if next.Before(time.Now()) {
			next = time.Now()
		}
	}
	close(stopSampling)
	soakSamples := <-sampled

	if opts.heapProfile != "" {
		if err := fetchHeapProfile(pprofPort, opts.heapProfile); err != nil {
			_, _ = fmt.Fprintf(stderr, "lwbench: warning: heap profile: %v\n", err)
		}
	}
	c.shutdown(5 * time.Second)

	baseline := 0.0
	if len(soakSamples) > 0 {
		n := len(soakSamples)
		if n > 5 {
			n = 5
		}
		vals := make([]float64, 0, n)
		for _, s := range soakSamples[:n] {
			vals = append(vals, float64(s.RSSKB))
		}
		baseline = median(vals)
	}
	lastRSS := int64(0)
	peakRSS := int64(0)
	if len(soakSamples) > 0 {
		lastRSS = soakSamples[len(soakSamples)-1].RSSKB
	}
	for _, s := range soakSamples {
		if s.RSSKB > peakRSS {
			peakRSS = s.RSSKB
		}
		if s.HWMKB > peakRSS {
			peakRSS = s.HWMKB
		}
	}
	cutoff := opts.duration.Seconds() * 0.1
	xs := make([]float64, 0, len(soakSamples))
	ys := make([]float64, 0, len(soakSamples))
	for _, s := range soakSamples {
		if s.TS >= cutoff {
			xs = append(xs, s.TS)
			ys = append(ys, float64(s.RSSKB))
		}
	}
	if len(xs) < 2 {
		xs = xs[:0]
		ys = ys[:0]
		for _, s := range soakSamples {
			xs = append(xs, s.TS)
			ys = append(ys, float64(s.RSSKB))
		}
	}
	slopePerHour := leastSquaresSlope(xs, ys) * 3600
	verdict := soakVerdict(slopePerHour, baseline, float64(lastRSS))

	stats := computeLatencyStats(latencies)
	summary := map[string]any{
		"samples":           soakSamples,
		"baseline_rss_kb":   baseline,
		"last_rss_kb":       lastRSS,
		"peak_rss_kb":       peakRSS,
		"slope_kb_per_hour": slopePerHour,
		"verdict":           verdict,
		"requests":          total,
		"errors":            errCount,
		"latency_ms":        map[string]any{"p50": stats.P50, "p95": stats.P95},
	}
	// runs carries the per-request latencies in milliseconds under the
	// stable field name "latencies_ms".
	runs := []map[string]any{{
		"run":          1,
		"latencies_ms": latencies,
	}}
	rep, err := buildReport(opts, "soak", started, runs, summary)
	if err != nil {
		return err
	}
	if err := writeReport(opts.out, rep); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "report=%s\n", opts.out)
	return nil
}
