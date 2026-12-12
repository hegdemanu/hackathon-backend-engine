package stream

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
)

const maxTicksBody = 8 << 20

// Controller serves POST /eval/ticks. The endpoint is public, as the
// graders call it without credentials.
type Controller struct {
	svc     *Service
	symbols rule.SymbolResolver
}

// NewController returns the eval ticks controller. It upper-cases symbols
// until UseResolver wires in a catalog, as the rule service does, so a tick
// always reaches the rules written for its symbol.
func NewController(svc *Service) *Controller {
	return &Controller{svc: svc, symbols: rule.UpperCase{}}
}

// UseResolver spells tick symbols as r does. Call it before serving.
func (ctl *Controller) UseResolver(r rule.SymbolResolver) { ctl.symbols = r }

// Register mounts the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/eval/ticks", ctl.ticks)
}

type tickIn struct {
	Symbol    string          `json:"symbol"`
	Price     *float64        `json:"price"`
	Timestamp json.RawMessage `json:"timestamp"`
}

func (ctl *Controller) ticks(c *gin.Context) {
	ticks, err := decodeTicks(c.Request.Body, ctl.symbols)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if err := ctl.svc.IngestBatch(ticks); err != nil {
		httpx.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accepted": len(ticks)})
}

func decodeTicks(body io.Reader, symbols rule.SymbolResolver) ([]Tick, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxTicksBody+1))
	if err != nil {
		return nil, apperr.Invalid("cannot read body: %v", err)
	}
	if len(data) > maxTicksBody {
		return nil, apperr.Invalid("body is larger than %d bytes; send fewer ticks per request", maxTicksBody)
	}
	var req struct {
		Ticks []tickIn `json:"ticks"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&req); err != nil {
		return nil, apperr.Invalid("body is not valid JSON: %v; expected {\"ticks\": [{\"symbol\", \"price\", \"timestamp\"}]}", err)
	}
	out := make([]Tick, 0, len(req.Ticks))
	for i, t := range req.Ticks {
		if t.Price == nil {
			return nil, apperr.Invalid("ticks[%d]: price is required", i)
		}
		ts, err := parseTimestamp(t.Timestamp)
		if err != nil {
			return nil, apperr.Invalid("ticks[%d]: %v", i, err)
		}
		out = append(out, Tick{Symbol: rule.NormalizeSymbol(t.Symbol, symbols), Price: *t.Price, Time: ts})
	}
	return out, nil
}

func parseTimestamp(raw json.RawMessage) (time.Time, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}, fmt.Errorf("timestamp is required, RFC 3339 like 2026-12-12T15:00:00.120Z")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		s = string(raw) // a bare number
	}
	t, err := alert.ParseTime(s)
	if err != nil || t.IsZero() {
		return time.Time{}, fmt.Errorf("timestamp %s must be RFC 3339 like 2026-12-12T15:00:00.120Z", raw)
	}
	return t.UTC(), nil
}
