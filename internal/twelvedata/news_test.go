package twelvedata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const testCredits = 100

func TestNewsDecodesPageAndSkipsBadDatetimes(t *testing.T) {
	var gotQuery map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+endpointPressReleases {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		gotQuery = map[string]string{paramSymbol: q.Get(paramSymbol), paramOutputSize: q.Get(paramOutputSize), paramPage: q.Get(paramPage)}
		_, _ = w.Write([]byte(`{"press_releases":[
			{"id":"20261203FL11710","datetime":"2026-12-03T14:57:00Z","title":"RFC 3339"},
			{"id":"b","datetime":"2026-12-02T10:00:00+01:00","title":"With offset"},
			{"id":"c","datetime":"2026-12-01 08:30:00","title":"Plain layout"},
			{"id":"d","datetime":"yesterday","title":"Unreadable"}
		],"status":"ok"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "test-key", NewLimiter(testCredits), time.Minute)
	items, err := c.News(context.Background(), "AAPL", 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{paramSymbol: "AAPL", paramOutputSize: "10", paramPage: "2"}
	for k, v := range want {
		if gotQuery[k] != v {
			t.Errorf("query %s = %q, want %q", k, gotQuery[k], v)
		}
	}
	wantTimes := []time.Time{
		time.Date(2026, 12, 3, 14, 57, 0, 0, time.UTC),
		time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC),
	}
	if len(items) != len(wantTimes) {
		t.Fatalf("got %d items, want %d (the unreadable datetime dropped)", len(items), len(wantTimes))
	}
	for i, at := range wantTimes {
		if !items[i].Datetime.Equal(at) {
			t.Errorf("items[%d].Datetime = %v, want %v", i, items[i].Datetime, at)
		}
	}
}
