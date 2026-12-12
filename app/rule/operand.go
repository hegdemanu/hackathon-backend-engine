package rule

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/indicator"
)

// Snapshot is the market state an operand is resolved against: the latest
// tick on the stream, or one daily candle in a backtest. It maps operand keys
// to values, so a new operand kind never has to touch the snapshot types.
type Snapshot interface {
	Value(key string) (float64, bool)
}

// MapSnapshot is the plain Snapshot used by the stream engine and backtests.
type MapSnapshot map[string]float64

// Value returns the value stored under key.
func (m MapSnapshot) Value(key string) (float64, bool) {
	v, ok := m[key]
	return v, ok
}

// Operand is one side of a comparison.
type Operand interface {
	// Key identifies the value in a Snapshot. Equal operands have equal keys.
	Key() string
	// Resolve returns the operand's value in s, or false when it is unknown.
	Resolve(s Snapshot) (float64, bool)
}

// Interval is a candle interval the engine supports.
type Interval struct {
	Name     string
	Duration time.Duration
	Daily    bool
}

// Interval names, as the API spells them.
const (
	Interval1Min  = "1min"
	Interval5Min  = "5min"
	Interval15Min = "15min"
	Interval30Min = "30min"
	Interval1Hour = "1h"
	Interval1Day  = "1day"
)

// Intervals lists every candle interval a rule may use.
var Intervals = map[string]Interval{
	Interval1Min:  {Interval1Min, time.Minute, false},
	Interval5Min:  {Interval5Min, 5 * time.Minute, false},
	Interval15Min: {Interval15Min, 15 * time.Minute, false},
	Interval30Min: {Interval30Min, 30 * time.Minute, false},
	Interval1Hour: {Interval1Hour, time.Hour, false},
	Interval1Day:  {Interval1Day, 24 * time.Hour, true},
}

// Operand kinds: the JSON key that selects an operand.
const (
	KindValue     = "value"
	KindPrice     = "price"
	KindIndicator = "indicator"
	KindField     = "field"
)

// Keys of an indicator operand that are not API parameters.
const (
	indicatorKeyName     = "name"
	indicatorKeyInterval = "interval"
	indicatorKeyOutput   = "output"
)

// operandParsers is the one place an operand kind is registered: the JSON key
// that selects it and how its body is parsed and validated.
var operandParsers = map[string]func(json.RawMessage) (Operand, error){
	KindValue:     parseConst,
	KindPrice:     parsePrice,
	KindIndicator: parseIndicator,
	KindField:     parseField,
}

func operandKinds() string {
	kinds := make([]string, 0, len(operandParsers))
	for k := range operandParsers {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return strings.Join(kinds, ", ")
}

func parseOperand(raw json.RawMessage) (Operand, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("must be an object with one of: %s", operandKinds())
	}
	if len(obj) != 1 {
		return nil, fmt.Errorf("must have exactly one key, one of: %s", operandKinds())
	}
	for kind, body := range obj {
		parse, ok := operandParsers[kind]
		if !ok {
			return nil, fmt.Errorf("unknown operand %q, expected one of: %s", kind, operandKinds())
		}
		op, err := parse(body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", kind, err)
		}
		return op, nil
	}
	return nil, fmt.Errorf("empty operand")
}

// Const is a constant number.
type Const float64

func parseConst(raw json.RawMessage) (Operand, error) {
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("must be a number, for example {\"value\": 1.085}")
	}
	return Const(v), nil
}

// Key implements Operand.
func (c Const) Key() string { return fmt.Sprintf("%s:%g", KindValue, float64(c)) }

// Resolve implements Operand.
func (c Const) Resolve(Snapshot) (float64, bool) { return float64(c), true }

// Price is the latest tick price on the stream, or the close of a daily candle.
type Price struct{}

// PriceKey is the snapshot key of the price.
const PriceKey = KindPrice

func parsePrice(raw json.RawMessage) (Operand, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("must be an empty object: {\"price\": {}}")
	}
	if len(obj) != 0 {
		return nil, fmt.Errorf("takes no parameters: {\"price\": {}}")
	}
	return Price{}, nil
}

// Key implements Operand.
func (Price) Key() string { return PriceKey }

// Resolve implements Operand.
func (p Price) Resolve(s Snapshot) (float64, bool) { return s.Value(PriceKey) }

// Indicator is a technical indicator on candles of one interval.
type Indicator struct {
	Name     string
	Interval Interval
	// Output picks one series of a multi-output indicator, such as
	// macd_signal or upper_band. Empty means the series named like the
	// indicator, or the first one.
	Output string
	// Params are passed to the Twelve Data indicator endpoint as they are.
	Params map[string]string
	key    string
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func parseIndicator(raw json.RawMessage) (Operand, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("must be an object like {\"name\": \"rsi\", \"interval\": \"5min\", \"time_period\": 14}")
	}
	name, _ := obj[indicatorKeyName].(string)
	name = strings.ToLower(name)
	if !nameRe.MatchString(name) {
		return nil, fmt.Errorf("name must be an indicator name such as \"rsi\", \"sma\" or \"macd\"")
	}
	ivName, _ := obj[indicatorKeyInterval].(string)
	iv, ok := Intervals[ivName]
	if !ok {
		return nil, fmt.Errorf("unsupported interval %q, supported: %s", ivName, intervalNames())
	}
	if !iv.Daily && !indicator.Supported(indicator.Name(name)) {
		return nil, fmt.Errorf("indicator %q is not available on intraday interval %s; stream indicators: %s",
			name, ivName, strings.Join(indicator.SupportedNames(), ", "))
	}
	ind := Indicator{Name: name, Interval: iv, Params: map[string]string{}}
	for k, v := range obj {
		switch k {
		case indicatorKeyName, indicatorKeyInterval:
			continue
		case indicatorKeyOutput:
			s, ok := v.(string)
			if !ok || !nameRe.MatchString(s) {
				return nil, fmt.Errorf("output must be a series name such as \"macd_signal\"")
			}
			ind.Output = s
			continue
		}
		if !nameRe.MatchString(k) {
			return nil, fmt.Errorf("parameter %q is not a valid parameter name", k)
		}
		switch t := v.(type) {
		case float64:
			if t <= 0 && strings.HasSuffix(k, "period") {
				return nil, fmt.Errorf("%s must be positive", k)
			}
			ind.Params[k] = fmt.Sprintf("%g", t)
		case string:
			ind.Params[k] = t
		default:
			return nil, fmt.Errorf("parameter %q must be a number or a string", k)
		}
	}
	ind.key = ind.buildKey()
	return ind, nil
}

func (i Indicator) buildKey() string {
	keys := make([]string, 0, len(i.Params))
	for k := range i.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(KindIndicator + ":" + i.Name + ":" + i.Interval.Name)
	for _, k := range keys {
		b.WriteString(":" + k + "=" + i.Params[k])
	}
	if i.Output != "" {
		b.WriteString(":" + indicatorKeyOutput + "=" + i.Output)
	}
	return b.String()
}

// Key implements Operand.
func (i Indicator) Key() string { return i.key }

// Resolve implements Operand.
func (i Indicator) Resolve(s Snapshot) (float64, bool) { return s.Value(i.key) }

// IntParam returns a numeric parameter, or def when it is absent.
func (i Indicator) IntParam(name string, def int) int {
	var n float64
	if _, err := fmt.Sscanf(i.Params[name], "%g", &n); err != nil || n <= 0 {
		return def
	}
	return int(n)
}

func intervalNames() string {
	names := make([]string, 0, len(Intervals))
	for k := range Intervals {
		names = append(names, k)
	}
	sort.Slice(names, func(a, b int) bool { return Intervals[names[a]].Duration < Intervals[names[b]].Duration })
	return strings.Join(names, ", ")
}

// Field is a value from a fundamentals endpoint: the first path segment is
// the endpoint, the rest is the path in its response.
type Field struct {
	Endpoint string
	Path     []string
	raw      string
}

func parseField(raw json.RawMessage) (Operand, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("must be a string path such as \"statistics.valuations_metrics.trailing_pe\"")
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("path %q needs an endpoint and a path in its response, such as \"earnings.earnings.0.surprise_prc\"", s)
	}
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("path %q has an empty segment", s)
		}
	}
	if !nameRe.MatchString(parts[0]) {
		return nil, fmt.Errorf("endpoint %q is not a valid endpoint name", parts[0])
	}
	return Field{Endpoint: parts[0], Path: parts[1:], raw: s}, nil
}

// Key implements Operand.
func (f Field) Key() string { return KindField + ":" + f.raw }

// Resolve implements Operand.
func (f Field) Resolve(s Snapshot) (float64, bool) { return s.Value(f.Key()) }
