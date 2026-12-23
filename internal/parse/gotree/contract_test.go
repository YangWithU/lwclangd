package gotree_test

import (
	"testing"

	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/parse/parsetest"
)

func newTestRuntime(t *testing.T, cfg parse.Config) parse.Runtime {
	t.Helper()
	rt := gotree.New(cfg)
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func TestRuntimeContract(t *testing.T) {
	parsetest.RunContract(t, func(_ *testing.T, cfg parse.Config) parse.Runtime {
		return gotree.New(cfg)
	})
}
