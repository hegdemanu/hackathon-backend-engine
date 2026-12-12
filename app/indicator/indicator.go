// Package indicator computes price indicators incrementally, one closed
// candle at a time, with the same definitions as the Twelve Data API.
package indicator

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Calculator consumes closes and reports the latest value.
type Calculator interface {
	Update(close float64)
	Value() (float64, bool)
}

// Name is an indicator name as the Twelve Data API spells it.
type Name string

// Indicators the engine computes from ticks: price-based only, since the
// forex stream has no volume.
const (
	SMA    Name = "sma"
	EMA    Name = "ema"
	RSI    Name = "rsi"
	ROC    Name = "roc"
	MACD   Name = "macd"
	BBands Name = "bbands"
)

// Parameter names, as the API spells them.
const (
	ParamTimePeriod   = "time_period"
	ParamFastPeriod   = "fast_period"
	ParamSlowPeriod   = "slow_period"
	ParamSignalPeriod = "signal_period"
	ParamSD           = "sd"
	ParamSeriesType   = "series_type"
	ParamMAType       = "ma_type"
)

// Output series of multi-output indicators, as the API names them.
const (
	OutputMACD       = "macd"
	OutputMACDSignal = "macd_signal"
	OutputMACDHist   = "macd_hist"
	OutputUpperBand  = "upper_band"
	OutputMiddleBand = "middle_band"
	OutputLowerBand  = "lower_band"
)

// Parameter defaults of the API.
const (
	defaultPeriod       = 9
	defaultRSIPeriod    = 14
	defaultMACDFast     = 12
	defaultMACDSlow     = 26
	defaultMACDSignal   = 9
	defaultBBandsPeriod = 20
	defaultBBandsSD     = 2.0
)

// MaxPeriod is the longest period the stream accepts. Recursive indicators
// (ema, rsi, macd) need history several times their period to converge to
// the API's values, and the stream keeps a bounded history per series.
const MaxPeriod = 200

// Parameters the API accepts that the stream supports only at their default:
// candles are built from tick prices, so only closes exist, and Bollinger
// bands are around a simple moving average.
const (
	seriesTypeClose = "close"
	maTypeSMA       = "sma"
)

// Spec selects an indicator's parameters and output series.
type Spec struct {
	// Output picks a series of a multi-output indicator; empty is the main one.
	Output string
	// Params are the rule's parameters as the API spells them.
	Params map[string]string
}

func (s Spec) period(name string, def int) int {
	if v, err := strconv.Atoi(s.Params[name]); err == nil {
		return v
	}
	return def
}

func (s Spec) number(name string, def float64) float64 {
	if v, err := strconv.ParseFloat(s.Params[name], 64); err == nil {
		return v
	}
	return def
}

// paramKind says how a parameter is validated.
type paramKind int

const (
	periodParam paramKind = iota // a positive whole number of candles
	numberParam                  // a positive number
)

// definition is everything the engine knows about one stream indicator.
type definition struct {
	params  map[string]paramKind
	fixed   map[string]string // parameters accepted only at this value
	outputs []string          // output series; the first is the default
	build   func(Spec) Calculator
}

var closesOnly = map[string]string{ParamSeriesType: seriesTypeClose}

func singlePeriod(name Name, def int, build func(int) Calculator) definition {
	return definition{
		params:  map[string]paramKind{ParamTimePeriod: periodParam},
		fixed:   closesOnly,
		outputs: []string{string(name)},
		build:   func(s Spec) Calculator { return build(s.period(ParamTimePeriod, def)) },
	}
}

// constructors is the one place a stream indicator is registered.
var constructors = map[Name]definition{
	SMA: singlePeriod(SMA, defaultPeriod, func(n int) Calculator { return newSMA(n) }),
	EMA: singlePeriod(EMA, defaultPeriod, func(n int) Calculator { return newEMA(n) }),
	RSI: singlePeriod(RSI, defaultRSIPeriod, func(n int) Calculator { return newRSI(n) }),
	ROC: singlePeriod(ROC, defaultPeriod, func(n int) Calculator { return newROC(n) }),
	MACD: {
		params:  map[string]paramKind{ParamFastPeriod: periodParam, ParamSlowPeriod: periodParam, ParamSignalPeriod: periodParam},
		fixed:   closesOnly,
		outputs: []string{OutputMACD, OutputMACDSignal, OutputMACDHist},
		build: func(s Spec) Calculator {
			return newMACD(s.period(ParamFastPeriod, defaultMACDFast), s.period(ParamSlowPeriod, defaultMACDSlow),
				s.period(ParamSignalPeriod, defaultMACDSignal), s.Output)
		},
	},
	BBands: {
		params:  map[string]paramKind{ParamTimePeriod: periodParam, ParamSD: numberParam},
		fixed:   map[string]string{ParamSeriesType: seriesTypeClose, ParamMAType: maTypeSMA},
		outputs: []string{OutputUpperBand, OutputMiddleBand, OutputLowerBand},
		build: func(s Spec) Calculator {
			return newBBands(s.period(ParamTimePeriod, defaultBBandsPeriod), s.number(ParamSD, defaultBBandsSD), s.Output)
		},
	},
}

// Supported reports whether name can be computed from ticks.
func Supported(name Name) bool {
	_, ok := constructors[name]
	return ok
}

// SupportedNames lists the indicators computed from ticks, sorted.
func SupportedNames() []string {
	names := make([]string, 0, len(constructors))
	for n := range constructors {
		names = append(names, string(n))
	}
	sort.Strings(names)
	return names
}

// DefaultOutput is the line a rule of a multi-line indicator uses when it
// names no output: the first line of the API response, macd for macd and
// upper_band for bbands. It is empty for single-line indicators, and for
// indicators the stream does not compute, where the API's own line applies.
func DefaultOutput(name Name) string {
	if def, ok := constructors[name]; ok && len(def.outputs) > 1 {
		return def.outputs[0]
	}
	return ""
}

// ValidateOutput checks a named output against the indicator's lines. It
// knows the lines of the indicators the stream computes and accepts any
// output for others, which only the API can check.
func ValidateOutput(name Name, output string) error {
	def, ok := constructors[name]
	if !ok || output == "" || slices.Contains(def.outputs, output) {
		return nil
	}
	return fmt.Errorf("%s has no output %q; outputs: %s", name, output, strings.Join(def.outputs, ", "))
}

// Validate checks that the stream computes exactly what the API would for
// spec, and says what to fix when it would not.
func Validate(name Name, spec Spec) error {
	def, ok := constructors[name]
	if !ok {
		return fmt.Errorf("indicator %q is not available on intraday intervals, which are computed on the stream; stream indicators: %s",
			name, strings.Join(SupportedNames(), ", "))
	}
	if err := ValidateOutput(name, spec.Output); err != nil {
		return err
	}
	for k, v := range spec.Params {
		if want, ok := def.fixed[k]; ok {
			if !strings.EqualFold(v, want) {
				return fmt.Errorf("%s on the stream supports only %s=%s", name, k, want)
			}
			continue
		}
		kind, ok := def.params[k]
		if !ok {
			return fmt.Errorf("%s on the stream has no parameter %q; parameters: %s", name, k, def.paramNames())
		}
		if err := kind.check(k, v); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func (k paramKind) check(name, v string) error {
	if k == periodParam {
		if n, err := strconv.Atoi(v); err != nil || n <= 0 || n > MaxPeriod {
			return fmt.Errorf("%s must be a whole number from 1 to %d, got %q", name, MaxPeriod, v)
		}
		return nil
	}
	if f, err := strconv.ParseFloat(v, 64); err != nil || f <= 0 {
		return fmt.Errorf("%s must be a positive number, got %q", name, v)
	}
	return nil
}

func (d definition) paramNames() string {
	names := make([]string, 0, len(d.params)+len(d.fixed))
	for k := range d.params {
		names = append(names, k)
	}
	for k := range d.fixed {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// New returns a calculator for a spec that passed Validate.
func New(name Name, spec Spec) Calculator { return constructors[name].build(spec) }

// smaCalc is a simple moving average over a ring buffer.
type smaCalc struct {
	n    int
	ring []float64
	pos  int
	full bool
	sum  float64
}

func newSMA(n int) *smaCalc { return &smaCalc{n: n, ring: make([]float64, n)} }

// Update implements Calculator.
func (s *smaCalc) Update(c float64) {
	s.sum += c - s.ring[s.pos]
	s.ring[s.pos] = c
	s.pos = (s.pos + 1) % s.n
	if s.pos == 0 {
		s.full = true
	}
}

// Value implements Calculator.
func (s *smaCalc) Value() (float64, bool) { return s.sum / float64(s.n), s.full }

// stddev is the population standard deviation of the window.
func (s *smaCalc) stddev() float64 {
	mean := s.sum / float64(s.n)
	var v float64
	for _, x := range s.ring {
		v += (x - mean) * (x - mean)
	}
	return math.Sqrt(v / float64(s.n))
}

// emaCalc is an exponential moving average seeded with the SMA of its first n
// values.
type emaCalc struct {
	n     int
	alpha float64
	seed  float64
	count int
	value float64
}

func newEMA(n int) *emaCalc { return &emaCalc{n: n, alpha: 2 / float64(n+1)} }

// Update implements Calculator.
func (e *emaCalc) Update(c float64) {
	e.count++
	switch {
	case e.count < e.n:
		e.seed += c
	case e.count == e.n:
		e.value = (e.seed + c) / float64(e.n)
	default:
		e.value += e.alpha * (c - e.value)
	}
}

// Value implements Calculator.
func (e *emaCalc) Value() (float64, bool) { return e.value, e.count >= e.n }

// rsiCalc is Wilder's relative strength index.
type rsiCalc struct {
	n                int
	prev             float64
	count            int
	avgGain, avgLoss float64
}

func newRSI(n int) *rsiCalc { return &rsiCalc{n: n} }

// Update implements Calculator.
func (r *rsiCalc) Update(c float64) {
	r.count++
	if r.count == 1 {
		r.prev = c
		return
	}
	d := c - r.prev
	r.prev = c
	gain, loss := math.Max(d, 0), math.Max(-d, 0)
	k := r.count - 1 // number of changes seen
	if k <= r.n {
		r.avgGain += gain / float64(r.n)
		r.avgLoss += loss / float64(r.n)
		return
	}
	r.avgGain = (r.avgGain*float64(r.n-1) + gain) / float64(r.n)
	r.avgLoss = (r.avgLoss*float64(r.n-1) + loss) / float64(r.n)
}

// Value implements Calculator.
func (r *rsiCalc) Value() (float64, bool) {
	if r.count-1 < r.n {
		return 0, false
	}
	if r.avgLoss == 0 {
		return 100, true
	}
	return 100 - 100/(1+r.avgGain/r.avgLoss), true
}

// rocCalc is the percentage change over n candles.
type rocCalc struct {
	n       int
	ring    []float64
	pos     int
	cnt     int
	last    float64
	lastOld float64
}

func newROC(n int) *rocCalc { return &rocCalc{n: n, ring: make([]float64, n)} }

// Update implements Calculator.
func (r *rocCalc) Update(c float64) {
	r.last = c
	r.cnt++
	if r.cnt > r.n {
		// ring[pos] holds the close n candles ago before we overwrite it.
		old := r.ring[r.pos]
		r.ring[r.pos] = c
		r.pos = (r.pos + 1) % r.n
		r.lastOld = old
		return
	}
	r.ring[r.pos] = c
	r.pos = (r.pos + 1) % r.n
}

// Value implements Calculator.
func (r *rocCalc) Value() (float64, bool) {
	if r.cnt <= r.n || r.lastOld == 0 {
		return 0, false
	}
	return (r.last - r.lastOld) / r.lastOld * 100, true
}

// macdCalc is the difference of a fast and a slow EMA, with its signal line.
// Like TA-Lib, both EMAs produce their first value on the same candle: the
// fast one skips the closes before its window ends with the slow one's, so
// the values match from the first one even without warm-up history.
type macdCalc struct {
	fast, slow, signal *emaCalc
	fastSkip           int // closes left before the fast EMA starts
	output             string
	line               float64
	ready              bool
}

func newMACD(fast, slow, signal int, output string) *macdCalc {
	return &macdCalc{
		fast: newEMA(fast), slow: newEMA(slow), signal: newEMA(signal),
		fastSkip: max(slow-fast, 0), output: output,
	}
}

// Update implements Calculator.
func (m *macdCalc) Update(c float64) {
	m.slow.Update(c)
	if m.fastSkip > 0 {
		m.fastSkip--
		return
	}
	m.fast.Update(c)
	f, okF := m.fast.Value()
	s, okS := m.slow.Value()
	if !okF || !okS {
		return
	}
	m.line = f - s
	m.signal.Update(m.line)
	_, m.ready = m.signal.Value()
}

// Value implements Calculator.
func (m *macdCalc) Value() (float64, bool) {
	if !m.ready {
		return 0, false
	}
	sig, _ := m.signal.Value()
	switch m.output {
	case OutputMACDSignal:
		return sig, true
	case OutputMACDHist:
		return m.line - sig, true
	default:
		return m.line, true
	}
}

// BBands are Bollinger bands around an SMA.
type bbandsCalc struct {
	sma    *smaCalc
	k      float64
	output string
}

func newBBands(n int, k float64, output string) *bbandsCalc {
	return &bbandsCalc{sma: newSMA(n), k: k, output: output}
}

// Update implements Calculator.
func (b *bbandsCalc) Update(c float64) { b.sma.Update(c) }

// Value implements Calculator.
func (b *bbandsCalc) Value() (float64, bool) {
	mid, ok := b.sma.Value()
	if !ok {
		return 0, false
	}
	switch b.output {
	case OutputMiddleBand:
		return mid, true
	case OutputLowerBand:
		return mid - b.k*b.sma.stddev(), true
	default: // upper_band, the first line
		return mid + b.k*b.sma.stddev(), true
	}
}
