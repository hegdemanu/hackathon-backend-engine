// Package stream evaluates rules on ticks: from the Twelve Data WebSocket
// and from POST /eval/ticks, through the same code path.
package stream

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
	bolt "go.etcd.io/bbolt"
)

// Buckets the stream persists to.
const (
	StateBucket  = "symbol_rule_state" // symbol + rule id -> active flag, present only while active
	SymbolBucket = "symbol_state"      // symbol -> last tick time and snapshot
)

// shardBuffer bounds the ticks queued per shard worker.
const shardBuffer = 1024

// Indicator warm-up retries: the API can publish a closed candle a few
// seconds after the first tick of the next interval arrives.
const (
	warmAttempts   = 3
	warmRetryDelay = 10 * time.Second
)

// maxClockSkew is how far ahead of our clock an eval tick for a real symbol
// may be dated. Real symbols run on the wall clock, and a tick far in the
// future would make every live tick look out of order and freeze the symbol.
const maxClockSkew = time.Minute

// EvalPrefix marks symbols that only get ticks from POST /eval/ticks.
const EvalPrefix = rule.EvalPrefix

// Tick is one price update.
type Tick struct {
	Symbol string
	Price  float64
	Time   time.Time
	// Received is when the engine got the tick, for latency metrics.
	Received time.Time
	// Minute is the provider's minute for a live price, which may be older
	// than Time; zero for eval ticks, whose Time is their own clock.
	Minute time.Time
}

// candleTime places the tick in its candles.
func (t Tick) candleTime() time.Time {
	if !t.Minute.IsZero() {
		return t.Minute
	}
	return t.Time
}

// Service holds the symbol -> rules index and the per-symbol market state.
// Every symbol has its own lock, so ticks for different symbols are
// evaluated in parallel and a tick only touches the rules of its symbol.
type Service struct {
	db     *bolt.DB
	alerts *alert.Repository

	symbols *symbolTable

	changed chan struct{} // signalled when the set of live symbols changes
	now     func() time.Time

	shards     []chan Tick         // live ticks, partitioned by symbol
	shardTicks []shardCounter      // ticks processed per shard, for metrics
	lastTick   atomic.Int64        // unix nanos of the last live tick processed
	commit     *committer          // the one writer of live ticks' alerts and state
	workers    sync.WaitGroup      // shard workers and the committer
	warmups    sync.WaitGroup      // indicator warm-ups in flight
	observe    func(time.Duration) // optional: receive-to-saved latency of a tick

	preloaded map[string]bool // active rule states read in one pass at startup

	history    HistorySource   // optional: warms stream indicators up
	historyCtx context.Context // bounds warm-up requests
}

// HistorySource returns recent candles of a symbol, oldest first.
type HistorySource interface {
	Bars(ctx context.Context, symbol, interval string, size int) ([]twelvedata.Bar, error)
}

// UseHistory makes new stream indicators on live symbols warm up from src.
// Call it before rules are loaded.
func (s *Service) UseHistory(ctx context.Context, src HistorySource) {
	s.history, s.historyCtx = src, ctx
}

type symbolState struct {
	mu      sync.Mutex
	symbol  string
	rules   *ruleSet
	series  *seriesSet
	slots   map[string]int // operand key -> index in curV and prevV
	keys    []string       // slot -> operand key
	curV    rule.Values    // values at the last tick, by slot
	prevV   rule.Values    // values at the tick before, by slot
	hasCur  bool           // curV holds a tick's values (or restored ones)
	last    time.Time
	hasTick bool
	minute  time.Time // newest provider minute seen, to tell corrections apart
	dirty   bool
}

// NewService returns a stream service on db that saves alerts to alerts.
func NewService(db *bolt.DB, alerts *alert.Repository) *Service {
	return &Service{
		db:      db,
		alerts:  alerts,
		symbols: newSymbolTable(),
		changed: make(chan struct{}, 1),
		now:     time.Now,
		commit:  newCommitter(db),
	}
}

// RuleAdded implements rule.Listener.
func (s *Service) RuleAdded(r *rule.Rule) {
	if r.Condition == nil || r.Daily() {
		return // an event rule, or needs daily data: never decided by ticks
	}
	newLive := false
	for _, sym := range r.Symbols {
		st, created := s.state(sym)
		st.mu.Lock()
		st.rules.add(r, s.isActive(r.ID, sym), st.slot)
		st.series.require(r)
		s.warmStale(st)
		st.mu.Unlock()
		newLive = newLive || (created && !strings.HasPrefix(sym, EvalPrefix))
	}
	if newLive {
		s.signal()
	}
}

// RuleDeleted implements rule.Listener.
func (s *Service) RuleDeleted(r *rule.Rule) {
	emptied := false
	for _, sym := range r.Symbols {
		s.symbols.update(sym, func(st *symbolState) bool {
			if st == nil {
				return false
			}
			st.mu.Lock()
			defer st.mu.Unlock()
			st.rules.remove(r.ID)
			// Keep EVAL state: tick order must survive rule churn.
			remove := st.rules.len() == 0 && !strings.HasPrefix(sym, EvalPrefix)
			emptied = emptied || remove
			return remove
		})
	}
	// A write the committer has not saved yet can still put a state key back
	// after this. Such a key names a rule that no longer exists, so nothing
	// reads it; rule ids are never reused.
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(StateBucket))
		for _, sym := range r.Symbols {
			if err := b.Delete(stateKey(r.ID, sym)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpDeleteState).Inc()
		slog.Error("delete rule state", "rule", r.ID, "err", err)
	}
	if emptied {
		s.signal()
	}
}

// warmStale starts a warm-up for every stale candle series of a live
// symbol. EVAL symbols have no history by definition. Callers hold st.mu.
func (s *Service) warmStale(st *symbolState) {
	if s.history == nil || strings.HasPrefix(st.symbol, EvalPrefix) {
		return
	}
	for _, interval := range st.series.takeStale() {
		s.warmups.Go(func() { s.warmUp(st, interval) })
	}
}

// warmUp fetches closed candles for a series and merges them in. When the
// API has not published the last closed candle yet, it asks again a little
// later, a bounded number of times.
func (s *Service) warmUp(st *symbolState, interval string) {
	for attempt := 1; ; attempt++ {
		bars, err := s.history.Bars(s.historyCtx, st.symbol, interval, maxHistory+1)
		st.mu.Lock()
		if err != nil {
			st.series.warmFailed(interval)
			st.mu.Unlock()
			slog.Warn("indicator warm-up failed", "symbol", st.symbol, "interval", interval, "err", err)
			return
		}
		complete := st.series.warm(interval, bars, s.now())
		st.refreshIndicators()
		st.dirty = true
		st.mu.Unlock()
		if complete || attempt == warmAttempts {
			return
		}
		select {
		case <-s.historyCtx.Done():
			return
		case <-time.After(warmRetryDelay):
		}
		st.mu.Lock()
		retry := st.series.claim(interval)
		st.mu.Unlock()
		if !retry {
			return
		}
	}
}

func (s *Service) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Changed is signalled when LiveSymbols changes.
func (s *Service) Changed() <-chan struct{} { return s.changed }

// LiveSymbols returns the symbols that need prices from the WebSocket.
func (s *Service) LiveSymbols() []string {
	var out []string
	for _, st := range s.symbols.all() {
		if !strings.HasPrefix(st.symbol, EvalPrefix) {
			out = append(out, st.symbol)
		}
	}
	sort.Strings(out)
	return out
}

// state returns the symbol's state, loading or creating it.
func (s *Service) state(sym string) (*symbolState, bool) {
	return s.symbols.getOrCreate(sym, func() *symbolState {
		st := newSymbolState(sym)
		s.loadSymbol(st)
		return st
	})
}

func (s *Service) lookup(sym string) *symbolState { return s.symbols.get(sym) }

// Ingest applies one live tick. Ticks older than the symbol's last tick are
// dropped: the provider can resend after a reconnect. Every tick is reported
// to the latency observer once: right away if it saves nothing, otherwise
// by the committer after its alerts are saved.
func (s *Service) Ingest(t Tick) {
	if !s.apply(t) {
		s.observeSince(t.Received)
	}
}

// apply evaluates t and queues what it must save. It reports whether it
// queued a write.
func (s *Service) apply(t Tick) bool {
	st := s.lookup(t.Symbol)
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.hasTick && t.Time.Before(st.last) {
		return false
	}
	if st.isCorrection(t) {
		st.correct(t)
		return false
	}
	fired, changed := st.apply(t, s.now)
	s.warmStale(st)
	if len(fired) == 0 && len(changed) == 0 {
		return false // market state is left to Flush
	}
	s.commit.enqueue(write{
		apply:    func(tx *bolt.Tx) error { return s.persist(tx, fired, changed, nil) },
		received: t.Received,
		failed: func() {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.undo(changed)
		},
	})
	return true
}

func (s *Service) observeSince(received time.Time) {
	if s.observe != nil && !received.IsZero() {
		s.observe(time.Since(received))
	}
}

// Sync waits until every live tick queued so far is saved.
func (s *Service) Sync() error {
	return s.commit.save(func(*bolt.Tx) error { return nil })
}

// Start starts the committer, n shard workers for live ticks and the
// market-state flusher. A symbol always maps to the same worker, so its
// ticks stay in order, and different symbols are evaluated in parallel.
// Queues are bounded: a slow disk slows the feed instead of growing memory.
// When ctx ends the workers stop, market state is flushed and the committer
// saves what is queued; Wait returns after that.
func (s *Service) Start(ctx context.Context, n int, flushEvery time.Duration) {
	var producers sync.WaitGroup
	s.shards = make([]chan Tick, n)
	s.shardTicks = make([]shardCounter, n)
	for i := range s.shards {
		ch := make(chan Tick, shardBuffer)
		s.shards[i] = ch
		processed := &s.shardTicks[i].n
		producers.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case t := <-ch:
					s.Ingest(t)
					processed.Add(1)
					if !t.Received.IsZero() {
						s.lastTick.Store(t.Received.UnixNano())
					}
				}
			}
		})
	}
	producers.Go(func() { s.runFlusher(ctx, flushEvery) })
	s.workers.Go(s.commit.run)
	s.workers.Go(func() {
		producers.Wait()
		s.flushOrLog()
		s.commit.close()
	})
}

// runFlusher saves symbol market state every interval until ctx ends.
func (s *Service) runFlusher(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.flushOrLog()
		}
	}
}

func (s *Service) flushOrLog() {
	if err := s.Flush(); err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpFlush).Inc()
		slog.Error("flush", "err", err)
	}
}

// Wait blocks until the workers started by Start and every indicator
// warm-up have stopped. Warm-ups end when the UseHistory context does.
func (s *Service) Wait() {
	s.workers.Wait()
	s.warmups.Wait()
}

// Submit hands a live tick to its symbol's worker, waiting while that
// worker's queue is full. It gives up when ctx ends, since the workers stop
// then too.
func (s *Service) Submit(ctx context.Context, t Tick) {
	select {
	case s.shards[symbolHash(t.Symbol)%uint32(len(s.shards))] <- t:
	case <-ctx.Done():
	}
}

// Observe sets a callback for each live tick's receive-to-saved latency.
// Call it before Start.
func (s *Service) Observe(fn func(time.Duration)) { s.observe, s.commit.observe = fn, fn }

// IngestBatch applies eval ticks all or nothing: every tick is validated
// before any is applied, and the call returns after alerts are saved.
func (s *Service) IngestBatch(ticks []Tick) error {
	if len(ticks) == 0 {
		return nil
	}
	// Lock every symbol of the request in a fixed order.
	names := make([]string, 0, 4)
	seen := map[string]bool{}
	for i, t := range ticks {
		if t.Symbol == "" {
			return apperr.Invalid("ticks[%d]: symbol is required", i)
		}
		if math.IsNaN(t.Price) || math.IsInf(t.Price, 0) || t.Price <= 0 {
			return apperr.Invalid("ticks[%d]: price must be a positive number", i)
		}
		if !strings.HasPrefix(t.Symbol, EvalPrefix) && t.Time.After(s.now().Add(maxClockSkew)) {
			return apperr.Invalid("ticks[%d]: %s runs on the wall clock, so its timestamp cannot be in the future", i, t.Symbol)
		}
		if !seen[t.Symbol] {
			seen[t.Symbol] = true
			names = append(names, t.Symbol)
		}
	}
	sort.Strings(names)
	states := make(map[string]*symbolState, len(names))
	locked := make([]*symbolState, 0, len(names))
	for _, n := range names {
		st, _ := s.state(n)
		st.mu.Lock()
		states[n] = st
		locked = append(locked, st)
	}
	defer func() {
		for _, st := range locked {
			st.mu.Unlock()
		}
	}()

	lastSeen := make(map[string]time.Time, len(names))
	for n, st := range states {
		if st.hasTick {
			lastSeen[n] = st.last
		}
	}
	for i, t := range ticks {
		if prev, ok := lastSeen[t.Symbol]; ok && t.Time.Before(prev) {
			return apperr.Invalid("ticks[%d]: %s timestamp %s is before the previous tick at %s",
				i, t.Symbol, t.Time.UTC().Format(time.RFC3339Nano), prev.UTC().Format(time.RFC3339Nano))
		}
		lastSeen[t.Symbol] = t.Time
	}

	var fired []*alert.Alert
	var changed []stateChange
	for _, t := range ticks {
		f, c := states[t.Symbol].apply(t, s.now)
		fired = append(fired, f...)
		changed = append(changed, c...)
	}
	err := s.db.Update(func(tx *bolt.Tx) error {
		return s.persist(tx, fired, changed, locked)
	})
	if err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpEvalTicks).Inc()
		for _, st := range locked {
			st.undo(changed)
		}
		return fmt.Errorf("save eval ticks: %w", err)
	}
	return nil
}

type stateChange struct {
	ruleID, symbol string
	active         bool
}

// isCorrection reports whether a live price is for an older minute than
// the newest seen: the provider correcting a closed candle's close, not a
// new price. Callers hold st.mu.
func (st *symbolState) isCorrection(t Tick) bool {
	return !t.Minute.IsZero() && t.Minute.Before(st.minute)
}

// correct applies a provider correction to the closed candles and their
// indicators. It is not a tick: no rule is evaluated and the price is not
// the symbol's latest. The corrected indicator values replace both the last
// and the previous tick's, so the next tick cannot see a crossing that only
// a correction made: indicators cross only on the tick that closes a
// candle. Callers hold st.mu.
func (st *symbolState) correct(t Tick) {
	if st.series.correct(t.Minute, t.Price) {
		st.refreshIndicators()
	}
}

// refreshIndicators writes indicator values recomputed between ticks (a
// correction or a warm-up) into the last and the previous tick's values.
// The change then reads as no change on the next tick, so it cannot fake a
// crossing: an indicator crosses only on the tick that closes a candle.
// Callers hold st.mu.
func (st *symbolState) refreshIndicators() {
	if !st.hasCur {
		return
	}
	st.series.values(refreshSink{st})
	st.dirty = true
}

// refreshSink writes recomputed indicator values into both ticks' values.
type refreshSink struct{ st *symbolState }

func (r refreshSink) setValue(key string, v float64) {
	i := r.st.slot(key)
	r.st.curV[i], r.st.prevV[i] = v, v
}

// apply runs one tick through the symbol's candles and rules. Callers hold
// st.mu.
func (st *symbolState) apply(t Tick, now func() time.Time) ([]*alert.Alert, []stateChange) {
	hadCur := st.hasCur
	prevPrice := st.curV[priceSlot]
	hasPrev := hadCur && !math.IsNaN(prevPrice)
	st.prevV, st.curV = st.curV, st.prevV
	for i := range st.curV {
		st.curV[i] = rule.Unknown
	}
	st.series.update(t, st)
	st.curV[priceSlot] = t.Price
	st.hasCur = true
	var prevV rule.Values // nil before the first tick: nothing crosses
	if hadCur {
		prevV = st.prevV
	}
	if t.Minute.After(st.minute) {
		st.minute = t.Minute
	}
	st.last, st.hasTick = t.Time, true
	st.dirty = true

	var fired []*alert.Alert
	var changed []stateChange
	rs := st.rules
	rs.visit(prevPrice, t.Price, hasPrev, func(i int32) {
		ok := rs.eval(i, st.curV, prevV)
		h := &rs.hot[i]
		switch {
		case ok && !h.active:
			r := rs.cold[i]
			values := make(map[string]float64, alertValuesHint)
			rs.program(i).Record(st.curV, st.slotKey, values)
			fired = append(fired, &alert.Alert{
				UserID:      r.UserID,
				RuleID:      r.ID,
				RuleName:    r.Name,
				Symbol:      st.symbol,
				TriggeredAt: t.Time.UTC(),
				DetectedAt:  now().UTC(),
				Values:      values,
			})
			h.active = true
			changed = append(changed, stateChange{r.ID, st.symbol, true})
		case !ok && h.active:
			h.active = false
			changed = append(changed, stateChange{rs.cold[i].ID, st.symbol, false})
		}
	})
	return fired, changed
}

// undo puts back the rule flags that changed did not get saved: a rule
// whose alert was lost is inactive again, so the next tick that meets it
// fires. A flag a later tick already changed is left alone. Callers hold
// st.mu.
func (st *symbolState) undo(changed []stateChange) {
	for i := len(changed) - 1; i >= 0; i-- {
		c := changed[i]
		if c.symbol != st.symbol {
			continue
		}
		if j, ok := st.rules.byID[c.ruleID]; ok && st.rules.hot[j].active == c.active {
			st.rules.hot[j].active = !c.active
		}
	}
}

// alertValuesHint sizes an alert's values map: most rules compare one
// operand with a constant or with one other operand.
const alertValuesHint = 2

// slotKey returns the operand key of a value slot. Callers hold st.mu.
func (st *symbolState) slotKey(slot int32) string { return st.keys[slot] }

// priceSlot is the price's index in a symbol's values; newSymbolState
// claims it first.
const priceSlot = 0

func newSymbolState(sym string) *symbolState {
	st := &symbolState{symbol: sym, rules: newRuleSet(), series: newSeriesSet(), slots: map[string]int{}}
	st.slot(rule.PriceKey)
	return st
}

// slot returns the index of an operand key in the symbol's value slices,
// adding one for a new key. Callers hold st.mu.
func (st *symbolState) slot(key string) int {
	if i, ok := st.slots[key]; ok {
		return i
	}
	i := len(st.keys)
	st.slots[key] = i
	st.keys = append(st.keys, key)
	st.curV = append(st.curV, rule.Unknown)
	st.prevV = append(st.prevV, rule.Unknown)
	return i
}

// setValue records an indicator value of the tick being applied. It makes
// symbolState the sink of seriesSet.update. Callers hold st.mu.
func (st *symbolState) setValue(key string, v float64) { st.curV[st.slot(key)] = v }

// value returns the last tick's value of an operand key. Callers hold st.mu.
func (st *symbolState) value(key string) (float64, bool) {
	i, ok := st.slots[key]
	if !ok || math.IsNaN(st.curV[i]) {
		return 0, false
	}
	return st.curV[i], true
}

// snapshot returns v keyed by operand key, for the condition tree and for
// saving; nil v gives nil. Callers hold st.mu.
func (st *symbolState) snapshot(v rule.Values) rule.MapSnapshot {
	if v == nil {
		return nil
	}
	m := make(rule.MapSnapshot, len(v))
	for i, x := range v {
		if !math.IsNaN(x) {
			m[st.keys[i]] = x
		}
	}
	return m
}

// persist saves alerts, rule state and market state in tx. Alerts and rule
// state are written in key order: bbolt inserts into a sorted page, so a
// burst of keys in random order moves memory on every put, which is most of
// the cost of an alert storm.
func (s *Service) persist(tx *bolt.Tx, fired []*alert.Alert, changed []stateChange, symbols []*symbolState) error {
	slices.SortStableFunc(fired, func(a, b *alert.Alert) int {
		return cmp.Or(strings.Compare(a.UserID, b.UserID), a.DetectedAt.Compare(b.DetectedAt))
	})
	slices.SortStableFunc(changed, func(a, b stateChange) int {
		return cmp.Or(strings.Compare(a.symbol, b.symbol), strings.Compare(a.ruleID, b.ruleID))
	})
	for _, a := range fired {
		if err := s.alerts.Insert(tx, a); err != nil {
			return err
		}
	}
	rs := tx.Bucket([]byte(StateBucket))
	for _, c := range changed {
		var err error
		if c.active {
			err = rs.Put(stateKey(c.ruleID, c.symbol), []byte{1})
		} else {
			err = rs.Delete(stateKey(c.ruleID, c.symbol))
		}
		if err != nil {
			return err
		}
	}
	sb := tx.Bucket([]byte(SymbolBucket))
	for _, st := range symbols {
		if !st.dirty {
			continue
		}
		data, err := json.Marshal(st.saved())
		if err != nil {
			return err
		}
		if err := sb.Put([]byte(st.symbol), data); err != nil {
			return err
		}
		st.dirty = false
	}
	return nil
}

// Flush saves the market state of symbols that ticked since the last save.
// Rule state and alerts are saved on every change; this only keeps the
// previous price fresh for crossings after a restart. It goes through the
// committer, after the alerts and rule state of the same ticks.
func (s *Service) Flush() error {
	all := s.symbols.all()
	type item struct {
		sym  string
		data []byte
	}
	var items []item
	for _, st := range all {
		st.mu.Lock()
		if st.dirty {
			data, err := json.Marshal(st.saved())
			if err == nil {
				items = append(items, item{st.symbol, data})
				st.dirty = false
			}
		}
		st.mu.Unlock()
	}
	if len(items) == 0 {
		return nil
	}
	return s.commit.save(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(SymbolBucket))
		for _, it := range items {
			if err := b.Put([]byte(it.sym), it.data); err != nil {
				return err
			}
		}
		return nil
	})
}

type savedSymbol struct {
	Last   time.Time          `json:"last"`
	Values map[string]float64 `json:"values"`
	Series *savedSeries       `json:"series,omitempty"`
}

func (st *symbolState) saved() savedSymbol {
	var values rule.MapSnapshot
	if st.hasCur {
		values = st.snapshot(st.curV)
	}
	return savedSymbol{Last: st.last, Values: values, Series: st.series.save(strings.HasPrefix(st.symbol, EvalPrefix))}
}

func (s *Service) loadSymbol(st *symbolState) {
	_ = s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket([]byte(SymbolBucket)).Get([]byte(st.symbol))
		if v == nil {
			return nil
		}
		var saved savedSymbol
		if err := json.Unmarshal(v, &saved); err != nil {
			slog.Warn("bad saved symbol state", "symbol", st.symbol, "err", err)
			return nil
		}
		st.last, st.hasTick = saved.Last, true
		for key, v := range saved.Values {
			st.curV[st.slot(key)] = v
		}
		st.hasCur = len(saved.Values) > 0
		st.series.restore(saved.Series)
		return nil
	})
}

// PreloadStates reads every active rule state in one pass, so loading
// millions of rules at startup does not cost one read each. Call it before
// replaying rules, and DonePreload after.
func (s *Service) PreloadStates() error {
	s.preloaded = map[string]bool{}
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(StateBucket)).ForEach(func(k, _ []byte) error {
			s.preloaded[string(k)] = true
			return nil
		})
	})
}

// DonePreload drops the startup state cache.
func (s *Service) DonePreload() { s.preloaded = nil }

func (s *Service) isActive(ruleID, sym string) bool {
	if s.preloaded != nil {
		return s.preloaded[string(stateKey(ruleID, sym))]
	}
	return s.loadActive(ruleID, sym)
}

func (s *Service) loadActive(ruleID, sym string) bool {
	active := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		active = tx.Bucket([]byte(StateBucket)).Get(stateKey(ruleID, sym)) != nil
		return nil
	})
	return active
}

// stateKey orders rule state by symbol, so the flags one tick changes sit
// on the same pages: bbolt copies every page a commit touches.
func stateKey(ruleID, sym string) []byte { return []byte(sym + "\x00" + ruleID) }

// legacyStateBucket held rule state keyed by rule id, then symbol.
const legacyStateBucket = "rule_state"

// MigrateState moves rule state from the legacy bucket to StateBucket,
// rewriting keys to symbol-first order, so an upgrade keeps every active
// flag and no rule fires twice. It is a no-op once the legacy bucket is gone.
func MigrateState(db *bolt.DB) error {
	return db.Update(func(tx *bolt.Tx) error {
		old := tx.Bucket([]byte(legacyStateBucket))
		if old == nil {
			return nil
		}
		dst, err := tx.CreateBucketIfNotExists([]byte(StateBucket))
		if err != nil {
			return err
		}
		err = old.ForEach(func(k, v []byte) error {
			ruleID, sym, ok := strings.Cut(string(k), "\x00")
			if !ok {
				return nil
			}
			return dst.Put(stateKey(ruleID, sym), v)
		})
		if err != nil {
			return err
		}
		return tx.DeleteBucket([]byte(legacyStateBucket))
	})
}

// Stats reports index sizes, for health checks and the load test.
func (s *Service) Stats() (symbols, rules int) {
	all := s.symbols.all()
	for _, st := range all {
		st.mu.Lock()
		rules += st.rules.len()
		st.mu.Unlock()
	}
	return len(all), rules
}
