package cache

import (
	"testing"
	"time"
)

func TestParseDuration(t *testing.T) {
	ok := map[string]time.Duration{
		"0":      0,
		"0d":     0,
		"90m":    90 * time.Minute,
		"12h":    12 * time.Hour,
		"30d":    30 * 24 * time.Hour,
		"1d":     24 * time.Hour,
		"1d12h":  36 * time.Hour,
		"1500ms": 1500 * time.Millisecond,
	}
	for in, want := range ok {
		got, err := ParseDuration(in)
		if err != nil {
			t.Errorf("ParseDuration(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseDuration(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"", "abc", "10x", "d", "1.2.3d", "30d-"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("ParseDuration(%q) succeeded, want error", in)
		}
	}
}

func TestParseSize(t *testing.T) {
	ok := map[string]int64{
		"0":    0,
		"512":  512,
		"512B": 512,
		"1KB":  1024,
		"2mb":  2 * 1024 * 1024,
		"3Mb":  3 * 1024 * 1024,
		"1GB":  1 << 30,
		"2gb":  2 << 30,
	}
	for in, want := range ok {
		got, err := ParseSize(in)
		if err != nil {
			t.Errorf("ParseSize(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseSize(%q) = %d, want %d", in, got, want)
		}
	}
	for _, in := range []string{"", "abc", "-1", "1XB", "1.5MB", "KB", "GB", "99999999999999999999GB"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) succeeded, want error", in)
		}
	}
}
