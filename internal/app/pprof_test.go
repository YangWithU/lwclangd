package app

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStartPprofServerServesIndex(t *testing.T) {
	var stderr bytes.Buffer
	addr, stop := startPprofServer("127.0.0.1:0", &stderr)
	if addr == "" {
		t.Fatalf("pprof server did not start: %s", stderr.String())
	}
	defer stop()

	resp, err := http.Get("http://" + addr + "/debug/pprof/")
	if err != nil {
		t.Fatalf("GET /debug/pprof/: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read pprof index: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "goroutine") {
		t.Fatalf("pprof index body missing profiles: %q", string(body))
	}
}

func TestStartPprofServerListenFailureWarns(t *testing.T) {
	var stderr bytes.Buffer
	addr, stop := startPprofServer("127.0.0.1:-1", &stderr)
	defer stop()
	if addr != "" {
		t.Fatalf("addr = %q, want empty on listen failure", addr)
	}
	if !strings.Contains(stderr.String(), "pprof listen") {
		t.Fatalf("stderr = %q, want pprof listen warning", stderr.String())
	}
}
