package daily

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
)

const (
	queryDays   = "days"
	defaultDays = DefaultBacktestDays
)

// Controller serves backtests.
type Controller struct {
	rules *rule.Service
	svc   *Service
}

// NewController returns a backtest controller.
func NewController(rules *rule.Service, svc *Service) *Controller {
	return &Controller{rules: rules, svc: svc}
}

// Register mounts the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/rules/:rule_id/backtest", ctl.run)
}

func (ctl *Controller) run(c *gin.Context) {
	days := defaultDays
	if s := c.Query(queryDays); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			httpx.Fail(c, apperr.Invalid("days must be an integer, for example ?days=30"))
			return
		}
		days = n
	}
	r, err := ctl.rules.Get(c.Param(httpx.ParamUserID), c.Param(httpx.ParamRuleID))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	alerts, err := ctl.svc.Backtest(c.Request.Context(), r, days)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"alerts": alerts})
}
