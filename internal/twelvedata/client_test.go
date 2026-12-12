package twelvedata

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/clock"
)

const (
	testCredits = 610
	testKey     = "test-key"
	// creditsUsedUp is Twelve Data's answer when the minute's credits are gone.
	creditsUsedUp = `{"code":429,"message":"You have run out of API credits for the current minute.","status":"error"}`
	seriesBody    = `{"meta":{"symbol":"BTC/USD"},"values":[{"datetime":"2026-12-11","close":"100.5"}],"status":"ok"}`
)

// fakeAPI answers 429 to its first rejects requests, a daily series after
// that, and records when each request arrived on the fake clock.
type fakeAPI struct {
	clk     *clock.Fake
	rejects int
	mu      sync.Mutex
	at      []time.Time
}

func (s *fakeAPI) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.at = append(s.at, s.clk.Now())
	reject := len(s.at) <= s.rejects
	s.mu.Unlock()
	if reject {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(creditsUsedUp))
		return
	}
	_, _ = w.Write([]byte(seriesBody))
}

func TestClientWaitsForNextMinuteOn429(t *testing.T) {
	start := time.Date(2026, 12, 12, 10, 0, 7, 0, time.UTC)
	clk := clock.NewFake(start)
	api := &fakeAPI{clk: clk, rejects: 1}
	c := newTestClient(t, api, clk)

	series, err := c.TimeSeries(context.Background(), "BTC/USD", intervalDaily, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Candles) != 1 {
		t.Fatalf("got %d candles, want the retried answer", len(series.Candles))
	}
	if len(api.at) != 2 {
		t.Fatalf("got %d requests, want one 429 and one retry", len(api.at))
	}
	if next := start.Truncate(time.Minute).Add(time.Minute); api.at[1].Before(next) {
		t.Fatalf("retried at %s, want no earlier than the next minute %s", api.at[1], next)
	}
}

func TestClientCachesUntilStale(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	api := &fakeAPI{clk: clk}
	c := newTestClient(t, api, clk)
	ctx := context.Background()
	get := func() {
		t.Helper()
		if _, err := c.TimeSeries(ctx, "BTC/USD", intervalDaily, 1); err != nil {
			t.Fatal(err)
		}
	}
	get()
	get()
	if calls := len(api.at); calls != 1 {
		t.Fatalf("got %d calls, want the second served from cache", calls)
	}
	clk.Set(time.Date(2026, 12, 13, 0, 20, 0, 0, time.UTC)) // past the midnight close
	get()
	if calls := len(api.at); calls != 2 {
		t.Fatalf("got %d calls, want a refetch after the close", calls)
	}
}

func newTestClient(t *testing.T, api http.Handler, clk clock.Clock) *Client {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	l, err := NewLimiter(testCredits, 0, clk)
	if err != nil {
		t.Fatal(err)
	}
	return NewClient(srv.URL, testKey, l, clk)
}

// The key travels in a header, so no URL, and no error quoting one, holds it.
func TestKeyNeverInURLOrErrors(t *testing.T) {
	var gotURL, gotAuth string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL, gotAuth = r.URL.String(), r.Header.Get(headerAuthorization)
		_, _ = w.Write([]byte(seriesBody))
	}), clock.System{})
	if _, err := c.Bars(context.Background(), "BTC/USD", "1day", 1); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotURL, testKey) || gotAuth != authScheme+testKey {
		t.Fatalf("url %q auth %q: want the key only in the Authorization header", gotURL, gotAuth)
	}

	l, err := NewLimiter(testCredits, 0, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	down := NewClient("http://127.0.0.1:1", testKey, l, clock.System{})
	_, err = down.Bars(context.Background(), "BTC/USD", "1day", 1)
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("error %v: want a failure that does not quote the key", err)
	}
}

func TestSharedRequestSurvivesTheFirstCallerLeaving(t *testing.T) {
	release := make(chan struct{})
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = w.Write([]byte(seriesBody))
	}), clock.System{})
	first, leave := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := c.Get(first, endpointTimeSeries, map[string]string{paramSymbol: "BTC/USD"})
		firstErr <- err
	}()
	second := make(chan error, 1)
	go func() {
		_, err := c.Get(context.Background(), endpointTimeSeries, map[string]string{paramSymbol: "BTC/USD"})
		second <- err
	}()

	leave()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: got %v, want context.Canceled", err)
	}
	close(release)
	if err := <-second; err != nil {
		t.Fatalf("second caller failed because the first left: %v", err)
	}
}
