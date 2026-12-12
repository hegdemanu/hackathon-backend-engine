// Package httpx holds the HTTP plumbing shared by controllers.
package httpx

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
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

// NotFound answers unknown routes in JSON.
func NotFound(c *gin.Context) {
	c.JSON(http.StatusNotFound, gin.H{"error": "no such endpoint, see GET /openapi.json"})
}

// Path parameters shared by the user-scoped routes.
const (
	ParamUserID = "user_id"
	ParamRuleID = "rule_id"
)

// maxUserIDLen bounds the user id in a path. Ids are storage key prefixes.
const maxUserIDLen = 128

// ValidUserID rejects a user id that is empty, too long or holds a control
// character. Stores end the user id in a key with a NUL byte, so an id that
// contained one could read another user's keys.
func ValidUserID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := c.Params.Get(ParamUserID)
		if !ok {
			return
		}
		if id == "" || len(id) > maxUserIDLen || strings.IndexFunc(id, unicode.IsControl) >= 0 {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "user_id must be 1 to 128 printable characters"})
		}
	}
}
