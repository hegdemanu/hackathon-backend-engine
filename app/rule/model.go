// Package rule owns traders' rules: their schema, validation, evaluation and
// storage.
package rule

import (
	"encoding/json"
	"time"
)

// Rule is a trader's alert rule.
type Rule struct {
	ID        string          `json:"rule_id"`
	UserID    string          `json:"user_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Raw       json.RawMessage `json:"condition"`
	CreatedAt time.Time       `json:"created_at"`

	Condition *Condition `json:"-"`
}

// Daily reports whether the rule needs daily data (1day indicators or
// fundamentals), so it cannot run on ticks.
func (r *Rule) Daily() bool {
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
	intraday := false
	r.Condition.Operands(func(op Operand) {
		if o, ok := op.(Indicator); ok && !o.Interval.Daily {
			intraday = true
		}
	})
	return intraday
}
