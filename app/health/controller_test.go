package health

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/app/stream"
)

type fakeStore struct{ err error }

func (s fakeStore) Ping() error { return s.err }

type fakeStream struct{ last time.Time }

func (fakeStream) Stats() (int, int)     { return 1, 2 }
func (s fakeStream) LastTick() time.Time { return s.last }

type fakeFeed struct{ up bool }

func (f fakeFeed) Status() stream.FeedStatus {
	return stream.FeedStatus{Connected: f.up, Since: time.Now()}
}

func TestReady(t *testing.T) {
	tests := []struct {
		name  string
		store Store
		feed  Feed
		want  int
	}{
		{"all up", fakeStore{}, fakeFeed{up: true}, http.StatusOK},
		{"feed off", fakeStore{}, nil, http.StatusOK},
		{"feed down", fakeStore{}, fakeFeed{}, http.StatusServiceUnavailable},
		{"store down", fakeStore{err: errors.New("database not open")}, fakeFeed{up: true}, http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(NewController(tt.store, fakeStream{}, tt.feed), PathReady)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestReadyReportsTickAge(t *testing.T) {
	rec := serve(NewController(fakeStore{}, fakeStream{last: time.Now().Add(-time.Minute)}, nil), PathReady)
	var resp readyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.LastTickAgeSeconds == nil || *resp.LastTickAgeSeconds < time.Minute.Seconds() {
		t.Errorf("last tick age = %v, want about 60", resp.LastTickAgeSeconds)
	}
}

func TestLiveIgnoresDependencies(t *testing.T) {
	rec := serve(NewController(fakeStore{err: errors.New("down")}, fakeStream{}, fakeFeed{}), PathLive)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func serve(h *Controller, path string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h.Register(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}
