// Package health serves liveness and readiness probes.
//
// GET /healthz answers 200 while the process can serve HTTP; Fly's health
// check uses it, so a WebSocket blip never gets the machine restarted.
// GET /readyz says whether the engine is doing its job: the store answers
// and the market feed is connected. It also reports the age of the last
// live tick, without failing on it: stock symbols do not tick outside
// market hours, and the feed already reconnects when it goes quiet.
package health

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/app/stream"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
)

// Routes.
const (
	PathLive  = "/healthz"
	PathReady = "/readyz"
)

// Probe outcomes.
const (
	statusOK       = "ok"
	statusReady    = "ready"
	statusNotReady = "not_ready"
	feedDisabled   = "disabled: no API key"
)

// Store is the database as a probe sees it.
type Store interface {
	Ping() error
}

// Stream is the stream service as a probe sees it.
type Stream interface {
	Stats() (symbols, rules int)
	LastTick() time.Time
}

// Feed is the WebSocket feed as a probe sees it.
type Feed interface {
	Status() stream.FeedStatus
}

// Controller serves the probes. feed is nil when no API key is set.
type Controller struct {
	store  Store
	stream Stream
	feed   Feed
}

// NewController returns probes over store, the stream service and feed
// (nil when the live feed is off).
func NewController(store Store, s Stream, feed Feed) *Controller {
	return &Controller{store: store, stream: s, feed: feed}
}

// Register mounts the probes on r.
func (h *Controller) Register(r gin.IRouter) {
	r.GET(PathLive, h.live)
	r.GET(PathReady, h.ready)
}

type liveResponse struct {
	Status        string  `json:"status"`
	Version       string  `json:"version"`
	UptimeSeconds float64 `json:"uptime_seconds"`
	StreamSymbols int     `json:"stream_symbols"`
	StreamRules   int     `json:"stream_rules"`
}

func (h *Controller) live(c *gin.Context) {
	symbols, rules := h.stream.Stats()
	c.JSON(http.StatusOK, liveResponse{
		Status: statusOK, Version: obs.Version, UptimeSeconds: obs.Uptime().Seconds(),
		StreamSymbols: symbols, StreamRules: rules,
	})
}

type check struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type readyResponse struct {
	Status string           `json:"status"`
	Checks map[string]check `json:"checks"`
	// LastTickAgeSeconds is informational; nil before the first live tick.
	LastTickAgeSeconds *float64 `json:"last_tick_age_seconds"`
}

// Check names in the readiness answer.
const (
	checkStore     = "store"
	checkWebSocket = "websocket"
)

func (h *Controller) ready(c *gin.Context) {
	resp := readyResponse{Status: statusReady, Checks: map[string]check{
		checkStore:     h.storeCheck(),
		checkWebSocket: h.feedCheck(),
	}}
	if t := h.stream.LastTick(); !t.IsZero() {
		age := time.Since(t).Seconds()
		resp.LastTickAgeSeconds = &age
	}
	code := http.StatusOK
	for _, ch := range resp.Checks {
		if !ch.OK {
			resp.Status, code = statusNotReady, http.StatusServiceUnavailable
		}
	}
	c.JSON(code, resp)
}

func (h *Controller) storeCheck() check {
	if err := h.store.Ping(); err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpReadinessPing).Inc()
		return check{Detail: err.Error()}
	}
	return check{OK: true}
}

func (h *Controller) feedCheck() check {
	if h.feed == nil {
		return check{OK: true, Detail: feedDisabled}
	}
	st := h.feed.Status()
	state := "disconnected"
	if st.Connected {
		state = "connected"
	}
	return check{OK: st.Connected, Detail: state + " for " + time.Since(st.Since).Round(time.Second).String()}
}
