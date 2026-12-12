package obs

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// StreamSource is what the stream service exposes for scraping. Every
// method is read when Prometheus scrapes, never on the tick path.
type StreamSource interface {
	Stats() (symbols, rules int)
	ShardStats() []ShardStat
	LastTick() time.Time
}

// ShardStat is one tick worker's counters.
type ShardStat struct {
	Ticks  uint64 // ticks processed since start
	Queued int    // ticks waiting in its channel
}

// WatchStream registers scrape-time metrics for src: ticks and queue depth
// per shard, symbols, rules and the age of the last live tick.
func WatchStream(src StreamSource) {
	Registry.MustRegister(&streamCollector{src: src})
}

var (
	shardTicksDesc = prometheus.NewDesc(namespace+"_ticks_total",
		"Live ticks processed, per shard worker; rate() gives ticks/s.", []string{LabelShard}, nil)
	shardQueueDesc = prometheus.NewDesc(namespace+"_shard_queue_depth",
		"Live ticks waiting for their shard worker.", []string{LabelShard}, nil)
	symbolsDesc = prometheus.NewDesc(namespace+"_stream_symbols",
		"Symbols with at least one stream rule.", nil, nil)
	rulesDesc = prometheus.NewDesc(namespace+"_stream_rules",
		"Stream rules indexed across all symbols.", nil, nil)
	lastTickDesc = prometheus.NewDesc(namespace+"_last_tick_timestamp_seconds",
		"Unix time of the last live tick processed, 0 before the first.", nil, nil)
)

type streamCollector struct{ src StreamSource }

func (c *streamCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{shardTicksDesc, shardQueueDesc, symbolsDesc, rulesDesc, lastTickDesc} {
		ch <- d
	}
}

func (c *streamCollector) Collect(ch chan<- prometheus.Metric) {
	for i, s := range c.src.ShardStats() {
		shard := strconv.Itoa(i)
		ch <- prometheus.MustNewConstMetric(shardTicksDesc, prometheus.CounterValue, float64(s.Ticks), shard)
		ch <- prometheus.MustNewConstMetric(shardQueueDesc, prometheus.GaugeValue, float64(s.Queued), shard)
	}
	symbols, rules := c.src.Stats()
	ch <- prometheus.MustNewConstMetric(symbolsDesc, prometheus.GaugeValue, float64(symbols))
	ch <- prometheus.MustNewConstMetric(rulesDesc, prometheus.GaugeValue, float64(rules))
	var last float64
	if t := c.src.LastTick(); !t.IsZero() {
		last = float64(t.UnixNano()) / float64(time.Second)
	}
	ch <- prometheus.MustNewConstMetric(lastTickDesc, prometheus.GaugeValue, last)
}

// CreditSource is the credit limiter as seen by a scrape.
type CreditSource interface {
	Used() int
	PerMinute() int
}

// WatchCredits registers the limiter's per-minute budget, credits used this
// minute and credits remaining.
func WatchCredits(src CreditSource) {
	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "credits_per_minute",
		Help: "Twelve Data credit budget per wall-clock minute.",
	}, func() float64 { return float64(src.PerMinute()) })
	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "credits_used_this_minute",
		Help: "Credits spent in the current wall-clock minute.",
	}, func() float64 { return float64(src.Used()) })
	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: "credits_remaining_this_minute",
		Help: "Credits left in the current wall-clock minute.",
	}, func() float64 { return float64(max(src.PerMinute()-src.Used(), 0)) })
}
