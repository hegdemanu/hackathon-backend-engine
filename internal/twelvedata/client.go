// Package twelvedata is the REST client for Twelve Data: every call goes
// through one credit limiter and a response cache.
package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/clock"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"golang.org/x/sync/singleflight"
)

// API vocabulary.
const (
	endpointTimeSeries = "time_series"
	paramSymbol        = "symbol"
	paramInterval      = "interval"
	paramOutputSize    = "outputsize"
	paramTimezone      = "timezone"
	// The key goes in a header, never in the URL: Go's HTTP errors quote
	// the URL, and errors reach logs.
	headerAuthorization = "Authorization"
	authScheme          = "apikey "
	timezoneExchange    = "Exchange"
	timezoneUTC         = "UTC"
	statusError         = "error"
	fieldDatetime       = "datetime"
	fieldClose          = "close"
)

// Client limits.
const (
	requestTimeout = 30 * time.Second
	// listTimeout covers downloading a whole reference list: the stock
	// list is about 60 MB.
	listTimeout     = 5 * time.Minute
	maxResponseSize = 32 << 20
	// maxAttempts bounds retries after 429; each waits for the next minute.
	maxAttempts = 3
	// pruneEvery is how many cache writes pass between sweeps of expired
	// entries, which keeps the cache bounded by the live working set.
	pruneEvery = 1024
)

// Client calls the Twelve Data REST API.
type Client struct {
	base    string
	apiKey  string
	http    *http.Client
	lists   *http.Client // reference lists, with a longer timeout
	limiter *Limiter
	clock   clock.Clock

	mu     sync.Mutex
	cache  map[string]cached
	writes int
	group  singleflight.Group
}

type cached struct {
	body    []byte
	expires time.Time
}

// NewClient returns a client. Responses are cached until they go stale (see
// expiry), so every rule on a symbol, across all users, shares one call.
func NewClient(base, apiKey string, limiter *Limiter, clk clock.Clock) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"), apiKey: apiKey,
		http:    &http.Client{Timeout: requestTimeout},
		lists:   &http.Client{Timeout: listTimeout},
		limiter: limiter, clock: clk, cache: map[string]cached{},
	}
}

// APIError is an error answer from Twelve Data.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("twelve data %d: %s", e.Code, e.Message) }

// Get calls endpoint with params and returns the JSON body. Concurrent
// identical calls of the same priority share one request; an interactive
// call never queues behind a background one.
func (c *Client) Get(ctx context.Context, endpoint string, params map[string]string) ([]byte, error) {
	k := cacheKey(endpoint, params)
	if body, ok := c.cached(k); ok {
		obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeCacheHit).Inc()
		return body, nil
	}
	flight := strconv.Itoa(int(priorityOf(ctx))) + "|" + k
	// The shared request must not fail because the caller that started it
	// went away, so it runs detached (the HTTP timeout still bounds it), and
	// each caller stops waiting when its own context ends.
	shared := context.WithoutCancel(ctx)
	results := c.group.DoChan(flight, func() (any, error) {
		if body, ok := c.cached(k); ok {
			return body, nil // filled by the other priority's flight
		}
		body, err := c.fetch(shared, endpoint, params)
		if err != nil {
			return nil, err
		}
		c.store(k, body, params)
		return body, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-results:
		if res.Err != nil {
			return nil, res.Err
		}
		body, _ := res.Val.([]byte) // the flight returns only []byte
		return body, nil
	}
}

func (c *Client) cached(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[k]
	if !ok || !c.clock.Now().Before(e.expires) {
		return nil, false
	}
	return e.body, true
}

func (c *Client) store(k string, body []byte, params map[string]string) {
	now := c.clock.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[k] = cached{body: body, expires: expiry(params, now)}
	c.writes++
	if c.writes%pruneEvery != 0 {
		return
	}
	for key, e := range c.cache {
		if !now.Before(e.expires) {
			delete(c.cache, key)
		}
	}
}

func (c *Client) fetch(ctx context.Context, endpoint string, params map[string]string) ([]byte, error) {
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	u := c.base + "/" + endpoint + "?" + q.Encode()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := c.limiter.Acquire(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set(headerAuthorization, authScheme+c.apiKey)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("twelve data %s: %w", endpoint, err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var status struct {
			Status  string `json:"status"`
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &status)
		if resp.StatusCode == http.StatusTooManyRequests || status.Code == http.StatusTooManyRequests {
			obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeRateLimited).Inc()
			obs.TDRateLimited.Inc()
			slog.WarnContext(ctx, "twelve data credits used up, waiting for the next minute",
				"endpoint", endpoint, "attempt", attempt+1, "credits_used", c.limiter.Used(), "credits_per_minute", c.limiter.PerMinute())
			c.limiter.Exhaust()
			continue
		}
		if resp.StatusCode >= 300 || status.Status == statusError {
			code := status.Code
			if code == 0 {
				code = resp.StatusCode
			}
			obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeError).Inc()
			slog.WarnContext(ctx, "twelve data error", "endpoint", endpoint, "code", code, "message", status.Message)
			return nil, &APIError{Code: code, Message: status.Message}
		}
		obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeOK).Inc()
		return body, nil
	}
	return nil, &APIError{Code: http.StatusTooManyRequests, Message: "credits used up after retries"}
}

func cacheKey(endpoint string, params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(endpoint)
	for _, k := range keys {
		b.WriteString("&" + k + "=" + params[k])
	}
	return b.String()
}

// Candle is one OHLC bar.
type Candle struct {
	Date  string // as the API gives it: 2026-12-11 for daily bars
	Close float64
}

// Series is a time series with its exchange metadata.
type Series struct {
	Candles  []Candle // oldest first
	Timezone string   // exchange time zone, empty for crypto and forex
	Type     string
}

// TimeSeries returns up to size candles, oldest first.
func (c *Client) TimeSeries(ctx context.Context, symbol, interval string, size int) (*Series, error) {
	body, err := c.Get(ctx, endpointTimeSeries, map[string]string{
		paramSymbol: symbol, paramInterval: interval, paramOutputSize: strconv.Itoa(size), paramTimezone: timezoneExchange,
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Meta struct {
			Timezone string `json:"exchange_timezone"`
			Type     string `json:"type"`
		} `json:"meta"`
		Values []map[string]string `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode time_series: %w", err)
	}
	out := &Series{Timezone: resp.Meta.Timezone, Type: resp.Meta.Type}
	for i := len(resp.Values) - 1; i >= 0; i-- {
		v, err := strconv.ParseFloat(resp.Values[i][fieldClose], 64)
		if err != nil {
			continue
		}
		out.Candles = append(out.Candles, Candle{Date: resp.Values[i][fieldDatetime], Close: v})
	}
	return out, nil
}

// Bar is a candle with its start time.
type Bar struct {
	Start time.Time
	Close float64
}

// intradayLayout is how the API writes intraday datetimes.
const intradayLayout = "2006-01-02 15:04:05"

// Bars returns up to size intraday candles in UTC, oldest first. The last
// one may still be open.
func (c *Client) Bars(ctx context.Context, symbol, interval string, size int) ([]Bar, error) {
	// Not cached: a warm-up repeated a few seconds later must see candles
	// the API has published since.
	body, err := c.fetch(ctx, endpointTimeSeries, map[string]string{
		paramSymbol: symbol, paramInterval: interval, paramOutputSize: strconv.Itoa(size), paramTimezone: timezoneUTC,
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Values []struct {
			Datetime string `json:"datetime"`
			Close    string `json:"close"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode time_series: %w", err)
	}
	bars := make([]Bar, 0, len(resp.Values))
	for i := len(resp.Values) - 1; i >= 0; i-- {
		v := resp.Values[i]
		start, err := time.ParseInLocation(intradayLayout, v.Datetime, time.UTC)
		if err != nil {
			continue
		}
		price, err := strconv.ParseFloat(v.Close, 64)
		if err != nil {
			continue
		}
		bars = append(bars, Bar{Start: start, Close: price})
	}
	return bars, nil
}

// Indicator returns an indicator series keyed by datetime. output picks the
// series of a multi-output indicator; empty means the one named like the
// indicator, or the only one.
func (c *Client) Indicator(ctx context.Context, name, symbol, interval, output string, params map[string]string, size int) (map[string]float64, error) {
	p := map[string]string{paramSymbol: symbol, paramInterval: interval, paramOutputSize: strconv.Itoa(size), paramTimezone: timezoneExchange}
	for k, v := range params {
		p[k] = v
	}
	body, err := c.Get(ctx, name, p)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Values []map[string]string `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode %s: %w", name, err)
	}
	out := make(map[string]float64, len(resp.Values))
	for _, row := range resp.Values {
		key := output
		if key == "" {
			key = name
			if _, ok := row[key]; !ok {
				key = firstSeries(row)
			}
		}
		if v, err := strconv.ParseFloat(row[key], 64); err == nil {
			out[row[fieldDatetime]] = v
		}
	}
	return out, nil
}

func firstSeries(row map[string]string) string {
	keys := make([]string, 0, len(row))
	for k := range row {
		if k != fieldDatetime {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// NewsItem is one press release.
type NewsItem struct {
	ID       string
	Datetime time.Time
	Title    string
}

// Press releases vocabulary.
const (
	endpointPressReleases = "press_releases"
	paramPage             = "page"
)

// newsLayouts are the datetime formats press releases come in: RFC 3339
// as documented, and the API's plain layout in UTC as a fallback.
var newsLayouts = []string{time.RFC3339, intradayLayout}

// News returns one page of a symbol's press releases, newest first; page
// counts from 1. Not cached: freshness is the point. An item whose datetime
// cannot be read is dropped instead of failing the whole page.
func (c *Client) News(ctx context.Context, symbol string, size, page int) ([]NewsItem, error) {
	body, err := c.fetch(ctx, endpointPressReleases, map[string]string{
		paramSymbol: symbol, paramOutputSize: strconv.Itoa(size), paramPage: strconv.Itoa(page),
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Items []struct {
			ID       string `json:"id"`
			Datetime string `json:"datetime"`
			Title    string `json:"title"`
		} `json:"press_releases"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode %s: %w", endpointPressReleases, err)
	}
	items := make([]NewsItem, 0, len(resp.Items))
	for _, it := range resp.Items {
		at, ok := parseNewsTime(it.Datetime)
		if !ok {
			slog.Warn("press release with unreadable datetime", "symbol", symbol, "id", it.ID, "datetime", it.Datetime)
			continue
		}
		items = append(items, NewsItem{ID: it.ID, Datetime: at, Title: it.Title})
	}
	return items, nil
}

func parseNewsTime(s string) (time.Time, bool) {
	for _, layout := range newsLayouts {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Fundamentals returns the decoded response of a fundamentals endpoint, or
// nil when the API has no such data for the symbol.
func (c *Client) Fundamentals(ctx context.Context, endpoint, symbol string) (any, error) {
	body, err := c.Get(ctx, endpoint, map[string]string{paramSymbol: symbol})
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code != http.StatusTooManyRequests && apiErr.Code < 500 {
			return nil, nil // no data for this symbol: every comparison is false
		}
		return nil, err
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("decode %s: %w", endpoint, err)
	}
	return v, nil
}
