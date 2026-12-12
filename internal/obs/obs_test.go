package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoggerAddsRequestIDFromContext(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf, slog.LevelInfo)
	ctx := WithRequestID(context.Background(), "req-1")
	log.InfoContext(ctx, "hello")
	log.Info("no context")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %q", buf.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if first[KeyRequestID] != "req-1" {
		t.Errorf("request id = %v, want req-1", first[KeyRequestID])
	}
	if _, ok := second[KeyRequestID]; ok {
		t.Errorf("line without context has a request id: %v", second)
	}
}

func TestLoggerWithAttrsKeepsRequestID(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf, slog.LevelInfo).With("component", "x")
	log.InfoContext(WithRequestID(context.Background(), "req-2"), "hello")
	if !strings.Contains(buf.String(), `"request_id":"req-2"`) {
		t.Errorf("request id lost after With: %s", buf.String())
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{"": slog.LevelInfo, "debug": slog.LevelDebug, "WARN": slog.LevelWarn} {
		got, err := ParseLevel(in)
		if err != nil || got != want {
			t.Errorf("ParseLevel(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Error("ParseLevel(loud) succeeded")
	}
}

func TestNewRequestIDIsUnique(t *testing.T) {
	a, b := NewRequestID(), NewRequestID()
	if a == b || len(a) != 2*requestIDBytes {
		t.Errorf("ids %q and %q", a, b)
	}
}

type fakeStream struct{}

func (fakeStream) Stats() (int, int)       { return 2, 5 }
func (fakeStream) ShardStats() []ShardStat { return []ShardStat{{Ticks: 7, Queued: 3}, {Ticks: 1}} }
func (fakeStream) LastTick() time.Time     { return time.Unix(100, 0) }

type fakeCredits struct{}

func (fakeCredits) Used() int      { return 10 }
func (fakeCredits) PerMinute() int { return 610 }

func TestMetricsEndpoint(t *testing.T) {
	WatchStream(fakeStream{})
	WatchCredits(fakeCredits{})
	AlertsFired.Inc()

	body := get(t, AdminHandler(false), PathMetrics, http.StatusOK)
	for _, want := range []string{
		`alertengine_ticks_total{shard="0"} 7`,
		`alertengine_shard_queue_depth{shard="0"} 3`,
		`alertengine_stream_rules 5`,
		`alertengine_last_tick_timestamp_seconds 100`,
		`alertengine_credits_remaining_this_minute 600`,
		`alertengine_alerts_fired_total 1`,
		`alertengine_build_info{`,
		`alertengine_uptime_seconds`,
		`go_goroutines`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}

	snap := snapshot()
	if got := snap[famTicks].sum; got != 8 {
		t.Errorf("ticks sum = %v, want 8", got)
	}
	if got := snap[famQueue].max; got != 3 {
		t.Errorf("queue max = %v, want 3", got)
	}
}

func TestPprofOnlyWhenEnabled(t *testing.T) {
	const index = "/debug/pprof/"
	get(t, AdminHandler(false), index, http.StatusNotFound)
	get(t, AdminHandler(true), index, http.StatusOK)
}

func TestShortName(t *testing.T) {
	if got := shortName(famRateLimited); got != "twelvedata_rate_limited" {
		t.Errorf("shortName = %q", got)
	}
	if got := shortName(famGoroutines); got != famGoroutines {
		t.Errorf("shortName = %q", got)
	}
}

func get(t *testing.T, h http.Handler, path string, wantStatus int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != wantStatus {
		t.Fatalf("GET %s = %d, want %d", path, rec.Code, wantStatus)
	}
	return rec.Body.String()
}
