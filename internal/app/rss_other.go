//go:build !linux

package app

// peakRSSKB is only available on Linux; other platforms report 0 and omit the
// peak_rss_kb field from JSON output.
func peakRSSKB() int64 { return 0 }
