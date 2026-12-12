package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestValidUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ValidUserID())
	r.GET("/users/:"+ParamUserID+"/alerts", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })

	tests := []struct {
		path   string
		status int
	}{
		{"/users/trader-7/alerts", http.StatusOK},
		{"/users/a%00b/alerts", http.StatusBadRequest},
		{"/users/a%0Ab/alerts", http.StatusBadRequest},
		{"/users/" + strings.Repeat("x", maxUserIDLen+1) + "/alerts", http.StatusBadRequest},
		{"/healthz", http.StatusOK},
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
		if w.Code != tt.status {
			t.Errorf("%s: got %d, want %d", tt.path, w.Code, tt.status)
		}
	}
}
