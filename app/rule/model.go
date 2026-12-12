// Package rule owns traders' rules: their schema, validation, evaluation and
// storage.
package rule

import (
	"encoding/json"
	"strings"
	"time"
)

// Rule is a trader's alert rule.
type Rule struct {
	ID        string          `json:"rule_id"`
	UserID    string          `json:"user_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Raw       json.RawMessage `json:"condition,omitempty"`
	Event     *Event          `json:"event,omitempty"`
	CreatedAt time.Time       `json:"created_at"`

	Condition *Condition `json:"-"` // nil for event rules
}

// EvalPrefix marks symbols that get their ticks only from POST /eval/ticks.
// They behave like real symbols but have no market data at the provider.
const EvalPrefix = "EVAL:"

// IsEval reports whether sym is an eval symbol.
func IsEval(sym string) bool { return strings.HasPrefix(sym, EvalPrefix) }

// EventNews fires once for each fresh news item of a symbol.
const EventNews = "news"

// eventTypes is the one place an event type is registered.
var eventTypes = map[string]bool{EventNews: true}

// Event is a rule that fires on discrete items instead of a condition.
type Event struct {
	Type string `json:"type"`
	// Match keeps only items whose title contains it, ignoring case.
	Match string `json:"match,omitempty"`
}

// Daily reports whether the rule needs daily data (1day indicators or
// fundamentals), so it cannot run on ticks.
func (r *Rule) Daily() bool {
	if r.Condition == nil {
		return false
	}
	daily := false
	r.Condition.Operands(func(op Operand) {
		switch o := op.(type) {
		case Indicator:
			daily = daily || o.Interval.Daily
		case Field:
			daily = true
		}
	})
	return daily
}

// Intraday reports whether the rule uses intraday indicators, so it cannot be
// backtested on daily candles.
func (r *Rule) Intraday() bool {
	if r.Condition == nil {
		return false
	}
	intraday := false
	r.Condition.Operands(func(op Operand) {
		if o, ok := op.(Indicator); ok && !o.Interval.Daily {
			intraday = true
		}
	})
	return intraday
}
