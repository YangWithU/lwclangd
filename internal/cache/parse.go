package cache

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ParseDuration parses Go duration syntax plus a "d" (24h) unit, e.g. "90m",
// "12h", "30d", or "0".
func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("cache: empty duration")
	}
	idx := strings.Index(s, "d")
	if idx < 0 {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("cache: invalid duration %q: %w", s, err)
		}
		return d, nil
	}
	days, err := strconv.ParseFloat(s[:idx], 64)
	if err != nil {
		return 0, fmt.Errorf("cache: invalid duration %q: %w", s, err)
	}
	dur := time.Duration(days * float64(24*time.Hour))
	rest := s[idx+1:]
	if rest == "" {
		return dur, nil
	}
	tail, err := time.ParseDuration(rest)
	if err != nil {
		return 0, fmt.Errorf("cache: invalid duration %q: %w", s, err)
	}
	return dur + tail, nil
}

// ParseSize parses a byte size with optional case-insensitive B/KB/MB/GB
// suffix (1024-based), or a plain byte count.
func ParseSize(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("cache: empty size")
	}
	upper := strings.ToUpper(s)
	var mult int64 = 1
	num := upper
	switch {
	case strings.HasSuffix(upper, "GB"):
		mult = 1 << 30
		num = strings.TrimSuffix(upper, "GB")
	case strings.HasSuffix(upper, "MB"):
		mult = 1 << 20
		num = strings.TrimSuffix(upper, "MB")
	case strings.HasSuffix(upper, "KB"):
		mult = 1 << 10
		num = strings.TrimSuffix(upper, "KB")
	case strings.HasSuffix(upper, "B"):
		num = strings.TrimSuffix(upper, "B")
	}
	if num == "" {
		return 0, fmt.Errorf("cache: invalid size %q", s)
	}
	v, err := strconv.ParseInt(num, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("cache: invalid size %q", s)
	}
	if mult > 1 && v > math.MaxInt64/mult {
		return 0, fmt.Errorf("cache: size %q overflows", s)
	}
	return v * mult, nil
}
