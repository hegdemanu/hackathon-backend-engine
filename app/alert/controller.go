package alert

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
)

const (
	querySince = "since"
	// maxAlerts caps one response; clients page with a later since.
	maxAlerts = 10000
	// unixMillisThreshold tells unix milliseconds from unix seconds.
	unixMillisThreshold = 1e11
)

// Controller serves the alerts API.
type Controller struct{ repo *Repository }

// NewController returns an alerts controller.
func NewController(repo *Repository) *Controller { return &Controller{repo: repo} }

// Register mounts the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/alerts", ctl.list)
}

func (ctl *Controller) list(c *gin.Context) {
	since, err := ParseTime(c.Query(querySince))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	alerts, err := ctl.repo.Since(c.Param(httpx.ParamUserID), since, maxAlerts)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"alerts": alerts})
}

// ParseTime accepts RFC 3339, unix seconds or unix milliseconds; empty is the
// zero time.
func ParseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		if n > unixMillisThreshold {
			return time.UnixMilli(int64(n)), nil
		}
		return time.Unix(int64(n), 0), nil
	}
	return time.Time{}, apperr.Invalid("since %q must be RFC 3339 like 2026-12-12T15:00:00Z, or unix seconds", s)
}
