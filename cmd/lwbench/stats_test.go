package main

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestComputeLatencyStats(t *testing.T) {
	stats := computeLatencyStats([]float64{1, 2, 3, 4, 100})
	if !almostEqual(stats.P50, 3) {
		t.Errorf("p50 = %v, want 3", stats.P50)
	}
	if !almostEqual(stats.P95, 80.8) {
		t.Errorf("p95 = %v, want 80.8", stats.P95)
	}
	if !almostEqual(stats.Max, 100) {
		t.Errorf("max = %v, want 100", stats.Max)
	}
	if !almostEqual(stats.Mean, 22) {
		t.Errorf("mean = %v, want 22", stats.Mean)
	}
	empty := computeLatencyStats(nil)
	if empty != (latencySummary{}) {
		t.Errorf("empty stats = %+v, want zero", empty)
	}
}

func TestMedian(t *testing.T) {
	if got := median([]float64{3, 1, 2}); got != 2 {
		t.Errorf("median odd = %v, want 2", got)
	}
	if got := median([]float64{4, 1, 3, 2}); got != 2.5 {
		t.Errorf("median even = %v, want 2.5", got)
	}
	if got := median(nil); got != 0 {
		t.Errorf("median empty = %v, want 0", got)
	}
}

func TestLeastSquaresSlope(t *testing.T) {
	if got := leastSquaresSlope([]float64{0, 1, 2}, []float64{0, 1, 2}); !almostEqual(got, 1) {
		t.Errorf("slope = %v, want 1", got)
	}
	if got := leastSquaresSlope([]float64{0, 2}, []float64{10, 14}); !almostEqual(got, 2) {
		t.Errorf("slope = %v, want 2", got)
	}
	if got := leastSquaresSlope([]float64{1, 1, 1}, []float64{1, 2, 3}); got != 0 {
		t.Errorf("zero variance slope = %v, want 0", got)
	}
	if got := leastSquaresSlope([]float64{0}, []float64{1}); got != 0 {
		t.Errorf("single point slope = %v, want 0", got)
	}
}

func TestSoakVerdict(t *testing.T) {
	cases := []struct {
		name     string
		slope    float64
		baseline float64
		last     float64
		want     string
	}{
		{"stable flat", 0, 100000, 100000, "stable"},
		{"stable at slope limit", 1000, 100000, 110000, "stable"},
		{"stable at absolute limit", 500, 100000, 100000 + 64*1024, "stable"},
		{"growing slope", 1001, 100000, 100000, "growing"},
		{"growing absolute", 0, 100000, 100000 + 64*1024 + 1, "growing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := soakVerdict(tc.slope, tc.baseline, tc.last); got != tc.want {
				t.Errorf("verdict = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSummarizeRuns(t *testing.T) {
	runs := []map[string]any{
		{"run": 1, "wall_ms": int64(100), "symbols": 10.0, "label": "a"},
		{"run": 2, "wall_ms": int64(300), "symbols": 30.0},
		{"run": 3, "wall_ms": int64(200), "symbols": 20.0},
	}
	summary := summarizeRuns(runs)
	if got, ok := summary["wall_ms"].(float64); !ok || got != 200 {
		t.Errorf("summary wall_ms = %v, want 200", summary["wall_ms"])
	}
	if got, ok := summary["symbols"].(float64); !ok || got != 20 {
		t.Errorf("summary symbols = %v, want 20", summary["symbols"])
	}
	if _, ok := summary["run"]; ok {
		t.Errorf("summary must not include run sequence")
	}
	if _, ok := summary["label"]; ok {
		t.Errorf("summary must not include non-numeric fields")
	}
	single := summarizeRuns(runs[:1])
	if got, ok := single["wall_ms"].(float64); !ok || got != 100 {
		t.Errorf("single-run summary wall_ms = %v, want 100", single["wall_ms"])
	}
}

func TestParseCPUCount(t *testing.T) {
	cases := []struct {
		spec    string
		want    int
		wantErr bool
	}{
		{"0-3", 4, false},
		{"0", 1, false},
		{"0,2,4", 3, false},
		{"0-3,8-9", 6, false},
		{" 1 - 2 ", 2, false},
		{"", 0, false},
		{"3-1", 0, true},
		{"-1", 0, true},
		{"a-b", 0, true},
		{"0,,1", 0, true},
	}
	for _, tc := range cases {
		got, err := parseCPUCount(tc.spec)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseCPUCount(%q) = %d, want error", tc.spec, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseCPUCount(%q) error: %v", tc.spec, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseCPUCount(%q) = %d, want %d", tc.spec, got, tc.want)
		}
	}
}
