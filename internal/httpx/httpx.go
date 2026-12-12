// Package httpx holds the HTTP plumbing shared by controllers.
package httpx

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/gin-gonic/gin"
)

// Fail writes err as {"error": ...} with the status its kind maps to.
func Fail(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"
	switch apperr.KindOf(err) {
	case apperr.KindInvalid:
		status, msg = http.StatusBadRequest, err.Error()
	case apperr.KindNotFound:
		status, msg = http.StatusNotFound, err.Error()
	case apperr.KindUnauthorized:
		status, msg = http.StatusUnauthorized, err.Error()
	case apperr.KindUpstream:
		status, msg = http.StatusBadGateway, err.Error()
	default:
		slog.Error("request failed", "path", c.FullPath(), "err", err)
	}
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

// Logger logs one line per request.
func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		slog.Info("http", "method", c.Request.Method, "path", c.Request.URL.Path,
			"status", c.Writer.Status(), "dur_ms", time.Since(start).Milliseconds())
	}
}

// Recovery turns a panic into a JSON 500.
func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, rec any) {
		slog.Error("panic", "path", c.Request.URL.Path, "panic", rec)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	})
}

// BearerAuth rejects requests without "Authorization: Bearer <token>".
func BearerAuth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		got, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			Fail(c, apperr.Unauthorized("missing or wrong Authorization: Bearer <token>"))
			return
		}
		c.Next()
	}
}

// NotFound answers unknown routes in JSON.
func NotFound(c *gin.Context) {
	c.JSON(http.StatusNotFound, gin.H{"error": "no such endpoint, see GET /openapi.json"})
}

// Path parameters shared by the user-scoped routes.
const (
	ParamUserID = "user_id"
	ParamRuleID = "rule_id"
)
