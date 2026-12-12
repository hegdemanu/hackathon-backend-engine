package obs

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// Families summarized by the reporter.
const (
	famTicks       = namespace + "_ticks_total"
	famAlerts      = namespace + "_alerts_fired_total"
	famRateLimited = namespace + "_twelvedata_rate_limited_total"
	famReconnects  = namespace + "_ws_reconnects_total"
	famStoreErrors = namespace + "_store_errors_total"
	famCredits     = namespace + "_credits_spent_total"
	famQueue       = namespace + "_shard_queue_depth"
	famConnected   = namespace + "_ws_connected"
	famSymbols     = namespace + "_stream_symbols"
	famRules       = namespace + "_stream_rules"
	famGoroutines  = "go_goroutines"
)

// counterFamilies are logged as the change since the previous line.
var counterFamilies = []string{famTicks, famAlerts, famCredits, famRateLimited, famReconnects, famStoreErrors}

// RunReporter logs one "engine stats" line every interval until ctx ends:
// what happened since the last line (ticks, alerts, credits, 429s,
// reconnects, store errors) and the current state (deepest shard queue,
// WebSocket, symbols, rules, goroutines). It reads the same registry as
// /metrics, so `fly logs` and Grafana never disagree.
func RunReporter(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	prev := snapshot()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := snapshot()
		attrs := make([]any, 0, 2*(len(counterFamilies)+len(gaugeFamilies)))
		for _, f := range counterFamilies {
			attrs = append(attrs, shortName(f), int64(cur[f].sum-prev[f].sum))
		}
		for _, f := range gaugeFamilies {
			attrs = append(attrs, shortName(f), int64(cur[f].max))
		}
		slog.Info("engine stats", attrs...)
		prev = cur
	}
}

// gaugeFamilies are logged as their current value (max across labels).
var gaugeFamilies = []string{famQueue, famConnected, famSymbols, famRules, famGoroutines}

type summary struct{ sum, max float64 }

// snapshot sums each family's samples and keeps the largest one.
func snapshot() map[string]summary {
	out := map[string]summary{}
	families, err := Registry.Gather()
	if err != nil {
		slog.Warn("gather metrics", KeyErr, err)
	}
	for _, f := range families {
		var s summary
		for _, m := range f.GetMetric() {
			v := m.GetCounter().GetValue() + m.GetGauge().GetValue() + m.GetUntyped().GetValue()
			s.sum += v
			s.max = max(s.max, v)
		}
		out[f.GetName()] = s
	}
	return out
}

// shortName drops the namespace prefix and _total suffix for log keys.
func shortName(family string) string {
	return strings.TrimSuffix(strings.TrimPrefix(family, namespace+"_"), "_total")
}
