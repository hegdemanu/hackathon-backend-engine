package stream

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEvalTicksEndpoint(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewController(NewService(db, newAlerts(t, db))).Register(r)

	tests := []struct {
		name    string
		body    string
		status  int
		contain string
	}{
		{"public, no credentials", `{"ticks":[{"symbol":"EVAL:A","price":1.0849,"timestamp":"2026-12-12T15:00:00.120Z"}]}`, http.StatusOK, `{"accepted":1}`},
		{"broken json", `{"ticks":`, http.StatusBadRequest, `"error"`},
		{"bad timestamp", `{"ticks":[{"symbol":"EVAL:A","price":1,"timestamp":"noon"}]}`, http.StatusBadRequest, `ticks[0]`},
		{"missing price", `{"ticks":[{"symbol":"EVAL:A","timestamp":"2026-12-12T15:00:01Z"}]}`, http.StatusBadRequest, `price is required`},
		{"out of order", `{"ticks":[{"symbol":"EVAL:A","price":1,"timestamp":"2026-12-12T14:00:00Z"}]}`, http.StatusBadRequest, `before the previous tick`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.contain) {
				t.Fatalf("got %d %s, want %d containing %s", w.Code, w.Body.String(), tt.status, tt.contain)
			}
		})
	}
}
