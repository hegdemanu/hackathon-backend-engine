// Package alert owns fired alerts: storage and the alerts API.
package alert

import "time"

// Alert is one firing of one rule for one symbol.
type Alert struct {
	ID          string             `json:"alert_id"`
	UserID      string             `json:"-"`
	RuleID      string             `json:"rule_id"`
	RuleName    string             `json:"rule_name,omitempty"`
	Symbol      string             `json:"symbol"`
	TriggeredAt time.Time          `json:"triggered_at"`
	DetectedAt  time.Time          `json:"detected_at"`
	Values      map[string]float64 `json:"values"`
	// Message describes an event alert, such as a news headline.
	Message string `json:"message,omitempty"`
}
