package stream

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEvalTicksAuthAndErrors(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewController(NewService(db), "secret").Register(r)
	empty := NewController(NewService(db), "")
	r2 := gin.New()
	empty.Register(r2)

	tick := `{"ticks":[{"symbol":"EVAL:A","price":1.0849,"timestamp":"2026-12-12T15:00:00.120Z"}]}`
	tests := []struct {
		name    string
		router  *gin.Engine
		auth    string
		body    string
		status  int
		contain string
	}{
		{"no token", r, "", tick, http.StatusUnauthorized, `"error"`},
		{"wrong token", r, "Bearer nope", tick, http.StatusUnauthorized, `"error"`},
		{"unset token denies all", r2, "Bearer ", tick, http.StatusUnauthorized, `"error"`},
		{"ok", r, "Bearer secret", tick, http.StatusOK, `{"accepted":1}`},
		{"broken json", r, "Bearer secret", `{"ticks":`, http.StatusBadRequest, `"error"`},
		{"bad timestamp", r, "Bearer secret", `{"ticks":[{"symbol":"EVAL:A","price":1,"timestamp":"noon"}]}`, http.StatusBadRequest, `ticks[0]`},
		{"missing price", r, "Bearer secret", `{"ticks":[{"symbol":"EVAL:A","timestamp":"2026-12-12T15:00:01Z"}]}`, http.StatusBadRequest, `price is required`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(tt.body))
			if tt.auth != "" {
				req.Header.Set("Authorization", tt.auth)
			}
			w := httptest.NewRecorder()
			tt.router.ServeHTTP(w, req)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.contain) {
				t.Fatalf("got %d %s, want %d containing %s", w.Code, w.Body.String(), tt.status, tt.contain)
			}
		})
	}
}
