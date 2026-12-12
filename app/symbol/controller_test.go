package symbol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSearchEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewController(testCatalog()).Register(r)

	tests := []struct {
		name, query string
		status      int
		first       string
	}{
		{"ticker", "?q=aapl", http.StatusOK, "AAPL"},
		{"kind filter", "?q=usd&kind=forex", http.StatusOK, "EUR/USD"},
		{"popular", "", http.StatusOK, "BTC/USD"},
		{"bad kind", "?q=a&kind=bond", http.StatusBadRequest, ""},
		{"bad limit", "?q=a&limit=0", http.StatusBadRequest, ""},
		{"limit too big", "?q=a&limit=51", http.StatusBadRequest, ""},
		{"long query", "?q=" + strings.Repeat("a", maxQueryBytes+1), http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/symbols"+tt.query, nil))
			if w.Code != tt.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body.String(), tt.status)
			}
			if tt.status != http.StatusOK {
				return
			}
			var body searchResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if !body.Loaded || len(body.Symbols) == 0 || body.Symbols[0].Symbol != tt.first {
				t.Fatalf("body = %+v, want loaded with %s first", body, tt.first)
			}
		})
	}
}
