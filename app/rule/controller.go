package rule

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
)

// Controller serves the rules API.
type Controller struct{ svc *Service }

// NewController returns a rules controller.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// Register mounts the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user_id/rules", ctl.create)
	r.GET("/users/:user_id/rules", ctl.list)
	r.GET("/users/:user_id/rules/:rule_id", ctl.get)
	r.DELETE("/users/:user_id/rules/:rule_id", ctl.delete)
}

func (ctl *Controller) create(c *gin.Context) {
	r, err := ctl.svc.Create(c.Param(httpx.ParamUserID), c.Request.Body)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"rule_id": r.ID, "rule": r})
}

func (ctl *Controller) list(c *gin.Context) {
	rules, err := ctl.svc.List(c.Param(httpx.ParamUserID))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if rules == nil {
		rules = []*Rule{}
	}
	c.JSON(http.StatusOK, gin.H{"rules": rules})
}

func (ctl *Controller) get(c *gin.Context) {
	r, err := ctl.svc.Get(c.Param(httpx.ParamUserID), c.Param(httpx.ParamRuleID))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, r)
}

func (ctl *Controller) delete(c *gin.Context) {
	if err := ctl.svc.Delete(c.Param(httpx.ParamUserID), c.Param(httpx.ParamRuleID)); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": c.Param(httpx.ParamRuleID)})
}
