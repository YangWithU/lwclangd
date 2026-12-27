package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/pprof"
	"time"
)

// startPprofServer starts an HTTP server exposing net/http/pprof on addr when
// addr is non-empty. It returns the actual listen address (empty when not
// started) and a shutdown function. Listen failures only produce a warning so
// they never block serve.
func startPprofServer(addr string, stderr io.Writer) (string, func()) {
	if addr == "" {
		return "", func() {}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	for _, name := range []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"} {
		mux.Handle("/debug/pprof/"+name, pprof.Handler(name))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		warnf(stderr, "pprof listen %s: %v", addr, err)
		return "", func() {}
	}
	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			warnf(stderr, "pprof server: %v", err)
		}
	}()
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	return ln.Addr().String(), stop
}
