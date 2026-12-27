package app

import (
	"context"

	"lwclangd/internal/config"
	"lwclangd/internal/index"
	"lwclangd/internal/workspace"
)

// indexSummary is the machine-readable summary emitted by lwclangd index
// --json. Serve notifications use summaryCommon directly, omitting elapsed_ms
// and peak_rss_kb.
type indexSummary struct {
	summaryCommon
	ElapsedMS int64 `json:"elapsed_ms"`
	PeakRSSKB int64 `json:"peak_rss_kb,omitempty"`
}

// summaryCommon holds the fields shared by index --json and the
// lwclangd/indexSummary notification.
type summaryCommon struct {
	Files                   int            `json:"files"`
	IndexedFiles            int            `json:"indexed_files"`
	Symbols                 int64          `json:"symbols"`
	Generation              uint64         `json:"generation"`
	Failed                  int            `json:"failed"`
	FailedTimeout           int            `json:"failed_timeout"`
	FailedBudget            int            `json:"failed_budget"`
	FailedTooLarge          int            `json:"failed_too_large"`
	FailedOther             int            `json:"failed_other"`
	IncludesTotal           int64          `json:"includes_total"`
	IncludesUnresolved      int64          `json:"includes_unresolved"`
	IncludesUnresolvedRatio float64        `json:"includes_unresolved_ratio"`
	ScanLimitHits           []scanLimitHit `json:"scan_limit_hits"`
	MakefileCaveats         map[string]int `json:"makefile_caveats"`
	LastError               string         `json:"last_error"`
	Errors                  int            `json:"errors"`
}

// scanLimitHit is the JSON shape of one workspace.ScanLimitHit.
type scanLimitHit struct {
	Root  string `json:"root"`
	Path  string `json:"path"`
	Limit int    `json:"limit"`
}

func buildSummary(cfg *config.Config, ws workspace.Status, store index.Status) summaryCommon {
	hits := make([]scanLimitHit, 0, len(ws.ScanLimitHits))
	for _, h := range ws.ScanLimitHits {
		hits = append(hits, scanLimitHit{Root: h.Root, Path: h.Path, Limit: h.Limit})
	}
	caveats := make(map[string]int)
	if cfg != nil && cfg.Makefile != nil {
		for _, c := range cfg.Makefile.Caveats {
			caveats[c.Kind.String()]++
		}
	}
	var ratio float64
	if store.IncludesTotal > 0 {
		ratio = float64(store.IncludesUnresolved) / float64(store.IncludesTotal)
	}
	return summaryCommon{
		Files:                   ws.Files,
		IndexedFiles:            store.IndexedFiles,
		Symbols:                 store.Symbols,
		Generation:              store.Generation,
		Failed:                  ws.Pipeline.Failed,
		FailedTimeout:           ws.Pipeline.Timeout,
		FailedBudget:            ws.Pipeline.Budget,
		FailedTooLarge:          ws.Pipeline.TooLarge,
		FailedOther:             ws.Pipeline.OtherFailed,
		IncludesTotal:           store.IncludesTotal,
		IncludesUnresolved:      store.IncludesUnresolved,
		IncludesUnresolvedRatio: ratio,
		ScanLimitHits:           hits,
		MakefileCaveats:         caveats,
		LastError:               ws.LastError,
		Errors:                  ws.Errors,
	}
}

func buildServeSummary(ctx context.Context, env *indexEnv) (summaryCommon, error) {
	wsStatus := env.ws.Status()
	storeStatus, err := env.store.Status(ctx)
	if err != nil {
		return summaryCommon{}, err
	}
	return buildSummary(env.cfg, wsStatus, storeStatus), nil
}

// summaryLogArgs converts a summary into slog key/value arguments matching
// the JSON field names.
func summaryLogArgs(s summaryCommon) []any {
	return []any{
		"files", s.Files,
		"indexed_files", s.IndexedFiles,
		"symbols", s.Symbols,
		"generation", s.Generation,
		"failed", s.Failed,
		"failed_timeout", s.FailedTimeout,
		"failed_budget", s.FailedBudget,
		"failed_too_large", s.FailedTooLarge,
		"failed_other", s.FailedOther,
		"includes_total", s.IncludesTotal,
		"includes_unresolved", s.IncludesUnresolved,
		"includes_unresolved_ratio", s.IncludesUnresolvedRatio,
		"scan_limit_hits", s.ScanLimitHits,
		"makefile_caveats", s.MakefileCaveats,
		"last_error", s.LastError,
		"errors", s.Errors,
	}
}
