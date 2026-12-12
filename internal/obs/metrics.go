// Package obs is the engine's observability: Prometheus metrics, structured
// logging with request ids, a periodic summary log line and the admin
// listener that serves /metrics and, when enabled, pprof.
//
// Metrics live in one package-level registry, the usual client_golang
// pattern: events happen in many packages (alerts in alert, 429s in
// twelvedata, reconnects in stream) and a package-level counter is one
// atomic add with no wiring through constructors. Instance state such as
// queue depths is read at scrape time through collectors (see Watch*), so
// the hot path pays nothing for it.
package obs

import (
	"runtime/debug"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// namespace prefixes every engine metric.
const namespace = "alertengine"

// Label names.
const (
	LabelShard    = "shard"
	LabelOp       = "op"
	LabelEndpoint = "endpoint"
	LabelOutcome  = "outcome"
	LabelPriority = "priority"
	LabelMethod   = "method"
	LabelRoute    = "route"
	LabelStatus   = "status"
	labelVersion  = "version"
	labelRevision = "revision"
	labelGo       = "go_version"
)

// Outcomes of a Twelve Data request.
const (
	OutcomeOK          = "ok"
	OutcomeError       = "error"
	OutcomeRateLimited = "rate_limited"
	OutcomeCacheHit    = "cache_hit"
)

// Store operations counted in StoreErrors.
const (
	OpPersistTick   = "persist_tick"
	OpFlush         = "flush"
	OpEvalTicks     = "eval_ticks"
	OpDeleteState   = "delete_state"
	OpDailyState    = "daily_state"
	OpNewsState     = "news_state"
	OpReadinessPing = "readiness_ping"
)

// Histogram buckets. A tick is evaluated in tens of microseconds and saved
// in about a millisecond (one fsync), so the buckets span 25 µs to ~3 s.
const (
	latencyStart  = 25e-6
	latencyFactor = 2
	latencyCount  = 18
	httpStart     = 1e-4
	httpFactor    = 4
	httpCount     = 9
)

// Version is the build version, set with
// -ldflags "-X github.com/hegdemanu/hackathon-backend/internal/obs.Version=v1".
var Version = "dev"

// Registry holds every engine metric. It is not the client_golang default
// registry, so nothing a dependency registers leaks into /metrics.
var Registry = prometheus.NewRegistry()

var (
	factory   = promauto.With(Registry)
	startTime = time.Now()
)

// Stream and alert metrics.
var (
	// TickLatency is tick received to alerts saved, per live tick.
	TickLatency = factory.NewHistogram(prometheus.HistogramOpts{
		Namespace: namespace, Name: "tick_eval_seconds",
		Help:    "Time from a live tick's arrival to its alerts being saved.",
		Buckets: prometheus.ExponentialBuckets(latencyStart, latencyFactor, latencyCount),
	})
	// AlertsFired counts alerts committed to the store, from every source.
	AlertsFired = factory.NewCounter(prometheus.CounterOpts{
		Namespace: namespace, Name: "alerts_fired_total",
		Help: "Alerts committed to the store (stream, eval, daily and news).",
	})
	// StoreErrors counts failed database writes by operation.
	StoreErrors = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Name: "store_errors_total",
		Help: "Failed bbolt transactions by operation.",
	}, []string{LabelOp})
)

// WebSocket metrics.
var (
	WSConnected = factory.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace, Name: "ws_connected",
		Help: "1 while the Twelve Data WebSocket is connected.",
	})
	WSReconnects = factory.NewCounter(prometheus.CounterOpts{
		Namespace: namespace, Name: "ws_reconnects_total",
		Help: "WebSocket sessions that ended and were retried.",
	})
	WSSubscribed = factory.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace, Name: "ws_subscribed_symbols",
		Help: "Symbols subscribed on the WebSocket.",
	})
)

// Twelve Data REST metrics.
var (
	TDRequests = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Name: "twelvedata_requests_total",
		Help: "Twelve Data REST lookups by endpoint and outcome (cache_hit spends no credit).",
	}, []string{LabelEndpoint, LabelOutcome})
	TDRateLimited = factory.NewCounter(prometheus.CounterOpts{
		Namespace: namespace, Name: "twelvedata_rate_limited_total",
		Help: "429 answers from Twelve Data.",
	})
	CreditsSpent = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Name: "credits_spent_total",
		Help: "Twelve Data credits taken from the limiter, by priority.",
	}, []string{LabelPriority})
	CreditWaits = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Name: "credit_waits_total",
		Help: "Calls that found the minute's budget spent and waited, by priority.",
	}, []string{LabelPriority})
)

// HTTP metrics.
var (
	HTTPRequests = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Name: "http_requests_total",
		Help: "HTTP requests by method, route template and status.",
	}, []string{LabelMethod, LabelRoute, LabelStatus})
	HTTPDuration = factory.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace, Name: "http_request_duration_seconds",
		Help:    "HTTP request duration by route template.",
		Buckets: prometheus.ExponentialBuckets(httpStart, httpFactor, httpCount),
	}, []string{LabelRoute})
)

func init() {
	Registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "uptime_seconds",
		Help: "Seconds since the process started.",
	}, func() float64 { return Uptime().Seconds() })
	factory.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace, Name: "build_info",
		Help:        "Always 1; labels carry the build.",
		ConstLabels: prometheus.Labels{labelVersion: Version, labelRevision: revision(), labelGo: goVersion()},
	}).Set(1)
}

// Uptime is how long the process has run.
func Uptime() time.Duration { return time.Since(startTime) }

// unknown fills build labels the binary does not carry.
const unknown = "unknown"

func revision() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return unknown
}

func goVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.GoVersion
	}
	return unknown
}
