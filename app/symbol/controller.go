package symbol

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
)

// Query parameters of GET /symbols.
const (
	paramQuery = "q"
	paramKind  = "kind"
	paramLimit = "limit"
)

// Result limits: a picker shows a screenful, and a bounded query keeps a
// search a bounded scan.
const (
	defaultLimit  = 10
	maxLimit      = 50
	maxQueryBytes = 64
)

// Controller serves symbol search.
type Controller struct{ catalog *Catalog }

// NewController returns a symbol search controller.
func NewController(catalog *Catalog) *Controller { return &Controller{catalog: catalog} }

// Register mounts the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/symbols", ctl.search)
}

// searchResponse is the body of GET /symbols. Loaded is false until the
// catalog's first load, when results are empty for that reason only.
type searchResponse struct {
	Symbols []Instrument `json:"symbols"`
	Loaded  bool         `json:"loaded"`
}

func (ctl *Controller) search(c *gin.Context) {
	q, kind, limit, err := parseSearch(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, searchResponse{Symbols: ctl.catalog.Search(q, kind, limit), Loaded: ctl.catalog.Len() > 0})
}

func parseSearch(c *gin.Context) (string, Kind, int, error) {
	q := c.Query(paramQuery)
	if len(q) > maxQueryBytes {
		return "", "", 0, apperr.Invalid("%s is longer than %d bytes", paramQuery, maxQueryBytes)
	}
	var kind Kind
	if raw := c.Query(paramKind); raw != "" {
		k, ok := kinds[raw]
		if !ok {
			return "", "", 0, apperr.Invalid("%s %q is not one of stock, forex, crypto", paramKind, raw)
		}
		kind = k
	}
	limit := defaultLimit
	if raw := c.Query(paramLimit); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxLimit {
			return "", "", 0, apperr.Invalid("%s must be 1 to %d, got %q", paramLimit, maxLimit, raw)
		}
		limit = n
	}
	return q, kind, limit, nil
}
