package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// latencySummary is the latency block stored in query reports under
// summary.latency_ms. Values are milliseconds.
type latencySummary struct {
	P50  float64 `json:"p50"`
	P95  float64 `json:"p95"`
	Max  float64 `json:"max"`
	Mean float64 `json:"mean"`
}

// percentile returns the p-quantile (0..1) of an ascending slice using linear
// interpolation between neighbouring ranks.
func percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	pos := p * float64(n-1)
	lo := int(pos)
	hi := lo + 1
	if hi >= n {
		return sorted[n-1]
	}
	frac := pos - float64(lo)
	return sorted[lo] + (sorted[hi]-sorted[lo])*frac
}

// computeLatencyStats computes p50/p95/max/mean over values (milliseconds).
// An empty slice yields the zero summary.
func computeLatencyStats(values []float64) latencySummary {
	if len(values) == 0 {
		return latencySummary{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	return latencySummary{
		P50:  percentile(sorted, 0.50),
		P95:  percentile(sorted, 0.95),
		Max:  sorted[len(sorted)-1],
		Mean: sum / float64(len(sorted)),
	}
}

// median returns the median of values; an empty slice yields 0.
func median(values []float64) float64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// leastSquaresSlope returns the ordinary least-squares slope of ys over xs.
// Fewer than two points, mismatched lengths or zero x variance yield 0.
func leastSquaresSlope(xs, ys []float64) float64 {
	n := len(xs)
	if n < 2 || len(ys) != n {
		return 0
	}
	var sumX, sumY, sumXY, sumXX float64
	for i := range xs {
		sumX += xs[i]
		sumY += ys[i]
		sumXY += xs[i] * ys[i]
		sumXX += xs[i] * xs[i]
	}
	fn := float64(n)
	denom := fn*sumXX - sumX*sumX
	if denom == 0 {
		return 0
	}
	return (fn*sumXY - sumX*sumY) / denom
}

const (
	// soakSlopeDivisor bounds the allowed growth rate to baseline/100 KB/hour.
	soakSlopeDivisor = 100.0
	// soakMaxGrowthKB bounds the absolute RSS growth over a soak run (64 MB).
	soakMaxGrowthKB = 64 * 1024
)

// soakVerdict returns "stable" when the hourly RSS slope stays at or below
// baseline/100 KB and the final RSS stays within baseline + 64 MB; otherwise
// it returns "growing".
func soakVerdict(slopeKBPerHour, baselineRSSKB, lastRSSKB float64) string {
	if slopeKBPerHour <= baselineRSSKB/soakSlopeDivisor && lastRSSKB <= baselineRSSKB+soakMaxGrowthKB {
		return "stable"
	}
	return "growing"
}

// toFloat64 converts JSON-decoded or in-memory numeric values to float64.
func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case uint:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// summarizeRuns computes the median of every numeric metric found in runs.
// The sequence field "run" is excluded; non-numeric fields are ignored. The
// returned map is never nil so a single-run report still has a summary.
func summarizeRuns(runs []map[string]any) map[string]any {
	values := make(map[string][]float64)
	for _, run := range runs {
		for key, raw := range run {
			if key == "run" {
				continue
			}
			if f, ok := toFloat64(raw); ok {
				values[key] = append(values[key], f)
			}
		}
	}
	summary := make(map[string]any, len(values))
	for key, vals := range values {
		summary[key] = median(vals)
	}
	return summary
}

// parseCPUCount parses a taskset-style CPU list ("0-3", "0,2,4", "0-3,8")
// and returns the number of CPUs it denotes.
func parseCPUCount(spec string) (int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, nil
	}
	total := 0
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, fmt.Errorf("invalid cpu spec %q", spec)
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			a, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return 0, fmt.Errorf("invalid cpu range %q in %q", part, spec)
			}
			b, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return 0, fmt.Errorf("invalid cpu range %q in %q", part, spec)
			}
			if a < 0 || b < a {
				return 0, fmt.Errorf("invalid cpu range %q in %q", part, spec)
			}
			total += b - a + 1
			continue
		}
		a, err := strconv.Atoi(part)
		if err != nil || a < 0 {
			return 0, fmt.Errorf("invalid cpu %q in %q", part, spec)
		}
		total++
	}
	return total, nil
}
