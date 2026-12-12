package twelvedata

import (
	"time"
	// Embedded zone data: market closes are computed in New York time even
	// on images without /usr/share/zoneinfo.
	_ "time/tzdata"
)

// How long a cached response is served before it is fetched again. Daily
// data only changes when a candle closes, so it is kept until the next close
// instead of being refetched on every pass: with thousands of instruments the
// engine spends credits once per symbol and operand per close, not per check.
const (
	// dailySettle is how long after a close the API is given to publish the
	// closed candle before it is fetched.
	dailySettle = 15 * time.Minute
	// maxDailyAge caps a daily response's age, so closes the policy does not
	// model (non-US exchanges, holidays) are still picked up within hours.
	maxDailyAge = 6 * time.Hour
	// maxFundamentalsAge keeps fundamentals, earnings and other reference
	// data under a day old even when the next check comes an hour late.
	maxFundamentalsAge = 20 * time.Hour
	// maxIntradayAge keeps intraday responses (stream warm-up) inside one
	// minute candle.
	maxIntradayAge = time.Minute
)

// Daily candle closes the policy refetches after: crypto and forex close at
// midnight UTC, US exchanges at 16:00 New York time.
const (
	intervalDaily     = "1day"
	usMarketTimezone  = "America/New_York"
	usMarketCloseHour = 16
	utcMidnightHour   = 0
)

var usMarket = mustLoadLocation(usMarketTimezone)

// expiry is when a response fetched at fetched goes stale. Every endpoint is
// classed by its interval parameter: daily, intraday, or none for
// fundamentals-style endpoints. A new endpoint needs no entry here.
func expiry(params map[string]string, fetched time.Time) time.Time {
	interval, ok := params[paramInterval]
	switch {
	case !ok:
		return fetched.Add(maxFundamentalsAge)
	case interval == intervalDaily:
		next := nextDailyClose(fetched.Add(-dailySettle)).Add(dailySettle)
		return earliest(next, fetched.Add(maxDailyAge))
	default:
		return fetched.Add(maxIntradayAge)
	}
}

// nextDailyClose is the first daily candle close strictly after t.
func nextDailyClose(t time.Time) time.Time {
	return earliest(nextAt(t, time.UTC, utcMidnightHour), nextAt(t, usMarket, usMarketCloseHour))
}

// nextAt is the first time after t when the clock in loc reads hour:00.
func nextAt(t time.Time, loc *time.Location, hour int) time.Time {
	local := t.In(loc)
	y, m, d := local.Date()
	at := time.Date(y, m, d, hour, 0, 0, 0, loc)
	if !at.After(t) {
		at = time.Date(y, m, d+1, hour, 0, 0, 0, loc)
	}
	return at
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic("twelvedata: zone data for " + name + ": " + err.Error())
	}
	return loc
}
