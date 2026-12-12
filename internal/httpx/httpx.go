// Package httpx holds the HTTP plumbing shared by controllers.
package httpx

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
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
		slog.ErrorContext(c.Request.Context(), "request failed", "path", c.FullPath(), obs.KeyErr, err)
	}
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

// HeaderRequestID carries the request id in and out.
const HeaderRequestID = "X-Request-ID"

// maxRequestIDLen bounds a caller-supplied request id.
const maxRequestIDLen = 128

// unmatchedRoute labels requests that hit no route, which keeps the route
// label bounded whatever paths clients try.
const unmatchedRoute = "unmatched"

// RequestID reuses the caller's X-Request-ID or makes one, echoes it in the
// response and puts it in the request context, so every slog *Context call
// made while serving the request logs it.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(HeaderRequestID)
		if id == "" || len(id) > maxRequestIDLen {
			id = obs.NewRequestID()
		}
		c.Header(HeaderRequestID, id)
		c.Request = c.Request.WithContext(obs.WithRequestID(c.Request.Context(), id))
		c.Next()
	}
}

// Logger logs one line per request, with its request id.
func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		slog.InfoContext(c.Request.Context(), "http", "method", c.Request.Method, "path", c.Request.URL.Path,
			"route", c.FullPath(), "status", c.Writer.Status(), "dur_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP())
	}
}

// Metrics counts requests and times them by route template, never by raw
// path, so ids in URLs do not create new series.
func Metrics() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = unmatchedRoute
		}
		obs.HTTPRequests.WithLabelValues(c.Request.Method, route, strconv.Itoa(c.Writer.Status())).Inc()
		obs.HTTPDuration.WithLabelValues(route).Observe(time.Since(start).Seconds())
	}
}

// Recovery turns a panic into a JSON 500.
func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, rec any) {
		slog.ErrorContext(c.Request.Context(), "panic", "path", c.Request.URL.Path, "panic", rec)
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
