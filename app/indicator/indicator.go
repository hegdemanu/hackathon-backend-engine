// Package indicator computes price indicators incrementally, one closed
// candle at a time, with the same definitions as the Twelve Data API.
package indicator

import (
	"math"
	"sort"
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
	defaultBBandsSD     = 2
)

// Spec selects an indicator's parameters and output series.
type Spec struct {
	// Output picks a series of a multi-output indicator; empty is the main one.
	Output string
	// Param returns an integer parameter, or def when it is absent.
	Param func(name string, def int) int
}

// constructors is the one place a stream indicator is registered.
var constructors = map[Name]func(Spec) Calculator{
	SMA: func(s Spec) Calculator { return newSMA(s.Param(ParamTimePeriod, defaultPeriod)) },
	EMA: func(s Spec) Calculator { return newEMA(s.Param(ParamTimePeriod, defaultPeriod)) },
	RSI: func(s Spec) Calculator { return newRSI(s.Param(ParamTimePeriod, defaultRSIPeriod)) },
	ROC: func(s Spec) Calculator { return newROC(s.Param(ParamTimePeriod, defaultPeriod)) },
	MACD: func(s Spec) Calculator {
		return newMACD(s.Param(ParamFastPeriod, defaultMACDFast), s.Param(ParamSlowPeriod, defaultMACDSlow),
			s.Param(ParamSignalPeriod, defaultMACDSignal), s.Output)
	},
	BBands: func(s Spec) Calculator {
		return newBBands(s.Param(ParamTimePeriod, defaultBBandsPeriod), float64(s.Param(ParamSD, defaultBBandsSD)), s.Output)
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

// New returns a calculator for a supported indicator.
func New(name Name, spec Spec) Calculator { return constructors[name](spec) }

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
type macdCalc struct {
	fast, slow, signal *emaCalc
	output             string
	line               float64
	ready              bool
}

func newMACD(fast, slow, signal int, output string) *macdCalc {
	return &macdCalc{fast: newEMA(fast), slow: newEMA(slow), signal: newEMA(signal), output: output}
}

// Update implements Calculator.
func (m *macdCalc) Update(c float64) {
	m.fast.Update(c)
	m.slow.Update(c)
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
	case OutputUpperBand:
		return mid + b.k*b.sma.stddev(), true
	case OutputLowerBand:
		return mid - b.k*b.sma.stddev(), true
	default:
		return mid, true
	}
}
