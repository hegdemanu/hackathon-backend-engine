// Package loadtest measures the stream evaluator at scale: it builds an
// in-process engine with many users and rules, pushes ticks through the same
// Submit path the WebSocket feed uses, and reports throughput, latency and
// memory, plus what those numbers imply for a target user count.
package loadtest

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/app/stream"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	bolt "go.etcd.io/bbolt"
)

// Config describes one run.
type Config struct {
	Users        int
	RulesPerUser int
	Symbols      int
	Ticks        int
	Producers    int     // goroutines offering ticks
	Shards       int     // tick workers, as in serve
	Rate         float64 // ticks per second to offer; 0 is as fast as possible
	Volatility   float64 // largest relative price move per tick
	HotShare     float64 // fraction of all rules on one symbol, 0 for none
	StormUsers   int     // users whose rule one tick fires at once, 0 to skip
}

// Report is the outcome of a run.
type Report struct {
	Config        Config
	CPUs          int
	Rules         int
	BuildTime     time.Duration
	BytesPerRule  float64
	HeapBytes     uint64
	WarmupAlerts  int
	Elapsed       time.Duration
	Alerts        int
	P50, P99, Max time.Duration
	StormAlerts   int           // alerts saved by the storm tick
	StormLatency  time.Duration // storm tick received to all its alerts saved
}

// TicksPerSecond is the measured throughput.
func (r Report) TicksPerSecond() float64 { return float64(r.Config.Ticks) / r.Elapsed.Seconds() }

// RulesPerSymbol is the index density of the run.
func (r Report) RulesPerSymbol() float64 { return float64(r.Rules) / float64(r.Config.Symbols) }

// RuleTicksPerSecond is how many (rule, tick) pairs the engine covered per
// second: the capacity that matters when every rule's symbol ticks.
func (r Report) RuleTicksPerSecond() float64 { return r.TicksPerSecond() * r.RulesPerSymbol() }

// Rule shapes the generator draws from: two plain thresholds, which the
// stream indexes by price, and two composites, which it checks on every tick.
var templates = []string{
	`{"symbols":["%s"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":%g}}}`,
	`{"symbols":["%s"],"condition":{"left":{"price":{}},"op":"lt","right":{"value":%g}}}`,
	`{"symbols":["%s"],"condition":{"all":[{"left":{"price":{}},"op":"gt","right":{"value":%g}},{"left":{"price":{}},"op":"lt","right":{"indicator":{"name":"sma","interval":"1min","time_period":20}}}]}}`,
	`{"symbols":["%s"],"condition":{"any":[{"left":{"price":{}},"op":"crosses_below","right":{"value":%g}},{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}}]}}`,
}

// hotSymbol is the index of the symbol that gets HotShare of the rules.
const hotSymbol = 0

// flushEvery is how often the run saves market state, as the server does.
const flushEvery = time.Second

// Run executes one load test.
func Run(ctx context.Context, cfg Config) (*Report, error) {
	dir, err := os.MkdirTemp("", "alertengine-load")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db, err := store.Open(filepath.Join(dir, "load.db"), rule.Bucket, alert.Bucket, stream.StateBucket, stream.SymbolBucket)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	rep := &Report{Config: cfg, CPUs: runtime.NumCPU()}
	alerts, err := alert.NewRepository(db)
	if err != nil {
		return nil, err
	}
	svc := stream.NewService(db, alerts)
	syms := make([]string, cfg.Symbols)
	for i := range syms {
		syms[i] = liveSymbolName(i)
	}
	if err := buildIndex(svc, cfg, syms, rep); err != nil {
		return nil, err
	}

	// One observer for the whole run, set before Start; each phase points
	// it at its own handler.
	var sink atomic.Pointer[func(time.Duration)]
	setSink := func(fn func(time.Duration)) { sink.Store(&fn) }
	svc.Observe(func(d time.Duration) { (*sink.Load())(d) })
	var warm sync.WaitGroup
	setSink(func(time.Duration) { warm.Done() })

	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		svc.Wait()
	}()
	svc.Start(ctx, cfg.Shards, flushEvery)
	m := newMarket(syms)

	// Warm-up: one tick per symbol, so every rule has been evaluated once and
	// rules that are already true have fired their one alert.
	warm.Add(len(syms))
	for i := range syms {
		svc.Submit(ctx, m.next(i, nil, 0))
	}
	warm.Wait()
	rep.WarmupAlerts = countAlerts(db)

	lat := make([]time.Duration, cfg.Ticks)
	var seen atomic.Int64
	var done sync.WaitGroup
	done.Add(cfg.Ticks)
	setSink(func(d time.Duration) {
		lat[seen.Add(1)-1] = d
		done.Done()
	})

	var offered atomic.Int64
	var producers sync.WaitGroup
	start := time.Now()
	for p := 0; p < cfg.Producers; p++ {
		producers.Add(1)
		go func(seed uint64) {
			defer producers.Done()
			rng := rand.New(rand.NewPCG(seed, seed+1))
			for {
				n := offered.Add(1)
				if n > int64(cfg.Ticks) {
					return
				}
				if cfg.Rate > 0 {
					time.Sleep(time.Until(start.Add(time.Duration(float64(n) / cfg.Rate * float64(time.Second)))))
				}
				svc.Submit(ctx, m.next(rng.IntN(len(syms)), rng, cfg.Volatility))
			}
		}(uint64(p + 1))
	}
	producers.Wait()
	done.Wait()
	rep.Elapsed = time.Since(start)
	rep.Alerts = countAlerts(db) - rep.WarmupAlerts

	sort.Slice(lat, func(a, b int) bool { return lat[a] < lat[b] })
	rep.P50, rep.P99, rep.Max = lat[len(lat)/2], lat[len(lat)*99/100], lat[len(lat)-1]

	if cfg.StormUsers > 0 {
		if err := storm(ctx, svc, db, cfg.StormUsers, setSink, rep); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

// Storm parameters: every storm rule crosses above stormLevel, and the
// storm symbol ticks from just below it to just above it.
const (
	stormSymbol = "EVAL:STORM"
	stormLevel  = 100.0
	stormBelow  = 99.0
	stormAbove  = 101.0
	stormRule   = `{"symbols":["%s"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":%g}}}`
)

// storm gives n users a rule on one symbol and then sends the one tick that
// fires all of them, measuring how long until every alert is saved.
func storm(ctx context.Context, svc *stream.Service, db *bolt.DB, n int, setSink func(func(time.Duration)), rep *Report) error {
	body := []byte(fmt.Sprintf(stormRule, stormSymbol, stormLevel))
	for u := range n {
		r, err := rule.Parse(fmt.Sprintf("storm-%d", u), bytes.NewReader(body))
		if err != nil {
			return err
		}
		r.ID = fmt.Sprintf("storm-r-%d", u)
		svc.RuleAdded(r)
	}
	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	tick := func(price float64) time.Duration {
		got := make(chan time.Duration, 1)
		setSink(func(d time.Duration) { got <- d })
		at = at.Add(time.Second)
		svc.Submit(ctx, stream.Tick{Symbol: stormSymbol, Price: price, Time: at, Received: time.Now()})
		return <-got
	}
	tick(stormBelow) // gives the crossing its previous price
	before := countAlerts(db)
	rep.StormLatency = tick(stormAbove)
	rep.StormAlerts = countAlerts(db) - before
	return nil
}

func buildIndex(svc *stream.Service, cfg Config, syms []string, rep *Report) error {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	rng := rand.New(rand.NewPCG(1, 2))
	for u := 0; u < cfg.Users; u++ {
		uid := fmt.Sprintf("user-%d", u)
		for k := 0; k < cfg.RulesPerUser; k++ {
			sym := syms[rng.IntN(len(syms))]
			if rng.Float64() < cfg.HotShare {
				sym = syms[hotSymbol]
			}
			body := fmt.Sprintf(templates[rng.IntN(len(templates))], sym, 90+rng.Float64()*20)
			r, err := rule.Parse(uid, bytes.NewReader([]byte(body)))
			if err != nil {
				return err
			}
			r.ID = fmt.Sprintf("r-%d-%d", u, k)
			svc.RuleAdded(r)
		}
	}
	rep.BuildTime = time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	rep.Rules = cfg.Users * cfg.RulesPerUser
	rep.HeapBytes = after.HeapAlloc
	rep.BytesPerRule = float64(after.HeapAlloc-before.HeapAlloc) / float64(rep.Rules)
	return nil
}

// market is a random walk per symbol around 100, so threshold rules cross
// back and forth. Ticks of one symbol are produced in time order.
type market struct {
	mu     []sync.Mutex
	prices []float64
	clocks []time.Time
	syms   []string
}

func newMarket(syms []string) *market {
	m := &market{mu: make([]sync.Mutex, len(syms)), prices: make([]float64, len(syms)),
		clocks: make([]time.Time, len(syms)), syms: syms}
	for i := range syms {
		m.prices[i] = 100
		m.clocks[i] = time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	}
	return m
}

// next moves symbol i and returns its tick. The caller must submit ticks of
// one symbol from one goroutine at a time, which next guarantees by holding
// the symbol's lock until the tick is built; Submit keeps per-symbol order.
func (m *market) next(i int, rng *rand.Rand, vol float64) stream.Tick {
	m.mu[i].Lock()
	defer m.mu[i].Unlock()
	if rng != nil {
		m.prices[i] *= 1 + (rng.Float64()-0.5)*2*vol
		m.clocks[i] = m.clocks[i].Add(time.Duration(1+rng.IntN(3000)) * time.Millisecond)
	} else {
		m.clocks[i] = m.clocks[i].Add(time.Second)
	}
	return stream.Tick{Symbol: m.syms[i], Price: m.prices[i], Time: m.clocks[i], Received: time.Now()}
}

func countAlerts(db *bolt.DB) int {
	n := 0
	_ = db.View(func(tx *bolt.Tx) error {
		n = tx.Bucket([]byte(alert.Bucket)).Stats().KeyN
		return nil
	})
	return n
}

// Projection is what a run implies for a target number of users, assuming
// symbols are sharded across identical nodes.
type Projection struct {
	TargetUsers  float64
	TargetRules  float64
	IndexBytes   float64
	MemoryNodes  float64 // nodes needed to hold the rule index
	CPUNodes     float64 // nodes needed if every rule's symbol ticks once a second
	IndexPerNode float64
}

// Nodes is the larger of the memory and CPU bounds.
func (p Projection) Nodes() float64 { return max(p.MemoryNodes, p.CPUNodes) }

// Project extrapolates r linearly. Memory is linear in rules; tick cost is
// linear in the rules of the ticking symbol; nodes share nothing, because a
// tick only ever reads its own symbol's state.
func Project(r *Report, targetUsers, indexBytesPerNode float64) Projection {
	rules := targetUsers * float64(r.Config.RulesPerUser)
	return Projection{
		TargetUsers:  targetUsers,
		TargetRules:  rules,
		IndexBytes:   rules * r.BytesPerRule,
		MemoryNodes:  rules * r.BytesPerRule / indexBytesPerNode,
		CPUNodes:     rules / r.RuleTicksPerSecond(),
		IndexPerNode: indexBytesPerNode,
	}
}
