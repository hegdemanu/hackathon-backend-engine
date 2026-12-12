package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
)

// Twelve Data WebSocket protocol.
const (
	actionSubscribe   = "subscribe"
	actionUnsubscribe = "unsubscribe"
	eventPrice        = "price"
	eventSubscribe    = "subscribe-status"
	eventHeartbeat    = "heartbeat"
	heartbeatMessage  = `{"action":"heartbeat"}`
)

// Connection tuning.
const (
	heartbeatEvery = 10 * time.Second // the provider asks for one every 10 s
	staleAfter     = 30 * time.Second // reconnect when nothing arrives this long
	minBackoff     = time.Second
	maxBackoff     = 5 * time.Second // short: level 3 needs the stream back within 30 s
	stableAfter    = time.Minute     // a session this long resets the backoff
	readLimitBytes = 1 << 20
	messageBuffer  = 1024
	// symbolsPerMessage keeps subscribe messages small when a restart
	// resubscribes the whole market at once.
	symbolsPerMessage = 100
	millisPerSecond   = 1000
)

// Feed streams prices from the Twelve Data WebSocket into the service and
// keeps its subscriptions equal to the symbols that rules need.
type Feed struct {
	svc    *Service
	url    string
	apiKey string

	connected atomic.Bool  // a session is open
	since     atomic.Int64 // unix nanos of the last connect or disconnect
}

// FeedStatus is the WebSocket state reported by /readyz.
type FeedStatus struct {
	Connected bool
	Since     time.Time // when it last connected or disconnected
}

// Status reports whether the feed is connected and since when.
func (f *Feed) Status() FeedStatus {
	return FeedStatus{Connected: f.connected.Load(), Since: time.Unix(0, f.since.Load())}
}

func (f *Feed) setConnected(up bool) {
	f.connected.Store(up)
	f.since.Store(time.Now().UnixNano())
	if up {
		obs.WSConnected.Set(1)
		return
	}
	obs.WSConnected.Set(0)
	obs.WSSubscribed.Set(0)
}

// NewFeed returns a WebSocket feed for svc.
func NewFeed(svc *Service, wsURL, apiKey string) *Feed {
	return &Feed{svc: svc, url: wsURL, apiKey: apiKey}
}

// Run connects and reconnects until ctx ends.
func (f *Feed) Run(ctx context.Context) {
	backoff := minBackoff
	f.since.Store(time.Now().UnixNano())
	for ctx.Err() == nil {
		start := time.Now()
		err := f.session(ctx)
		f.setConnected(false)
		if ctx.Err() != nil {
			return
		}
		lasted := time.Since(start)
		if lasted > stableAfter {
			backoff = minBackoff
		}
		obs.WSReconnects.Inc()
		slog.Warn("websocket disconnected, reconnecting", obs.KeyErr, err,
			"session", lasted.Round(time.Millisecond).String(), "retry_in", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

type wsMessage struct {
	Event     string          `json:"event"`
	Symbol    string          `json:"symbol"`
	Price     float64         `json:"price"`
	Timestamp float64         `json:"timestamp"`
	Status    string          `json:"status"`
	Success   json.RawMessage `json:"success"`
	Fails     json.RawMessage `json:"fails"`
	Message   string          `json:"message"`
}

// paramAPIKey carries the key on the WebSocket URL; redacted replaces it in
// error text.
const (
	paramAPIKey = "apikey"
	redacted    = "[redacted]"
)

func (f *Feed) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, f.url+"?"+url.Values{paramAPIKey: {f.apiKey}}.Encode(), nil)
	if err != nil {
		// The WebSocket API takes the key only in the URL, which dial errors
		// quote: never let it reach a log.
		return fmt.Errorf("websocket dial: %s", strings.ReplaceAll(err.Error(), f.apiKey, redacted))
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(readLimitBytes)
	f.setConnected(true)
	slog.Info("websocket connected")

	subscribed := map[string]bool{}
	reconcile := func() error {
		want := map[string]bool{}
		for _, s := range f.svc.LiveSymbols() {
			want[s] = true
		}
		var add, drop []string
		for s := range want {
			if !subscribed[s] {
				add = append(add, s)
			}
		}
		for s := range subscribed {
			if !want[s] {
				drop = append(drop, s)
			}
		}
		if err := f.send(ctx, conn, actionSubscribe, add); err != nil {
			return err
		}
		if err := f.send(ctx, conn, actionUnsubscribe, drop); err != nil {
			return err
		}
		subscribed = want
		obs.WSSubscribed.Set(float64(len(subscribed)))
		if len(add)+len(drop) > 0 {
			slog.Info("websocket subscriptions", "added", len(add), "dropped", len(drop), "total", len(subscribed))
		}
		return nil
	}
	if err := reconcile(); err != nil {
		return err
	}

	msgs := make(chan wsMessage, messageBuffer)
	readErr := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			var m wsMessage
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			select {
			case msgs <- m:
			case <-ctx.Done(): // the session ended: do not block on a full buffer
				return
			}
		}
	}()

	heartbeat := time.NewTicker(heartbeatEvery)
	defer heartbeat.Stop()
	lastMsg := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case <-f.svc.Changed():
			if err := reconcile(); err != nil {
				return err
			}
		case <-heartbeat.C:
			if time.Since(lastMsg) > staleAfter {
				return errStale
			}
			if err := conn.Write(ctx, websocket.MessageText, []byte(heartbeatMessage)); err != nil {
				return err
			}
		case m := <-msgs:
			lastMsg = time.Now()
			switch m.Event {
			case eventPrice:
				f.svc.Submit(ctx, liveTick(m, time.Now().UTC()))
			case eventSubscribe:
				slog.Info("websocket subscribe", "status", m.Status, "success", string(m.Success), "fails", string(m.Fails))
			case eventHeartbeat:
			default:
				if m.Message != "" {
					slog.Warn("websocket message", "event", m.Event, "message", m.Message)
				}
			}
		}
	}
}

var errStale = errors.New("websocket went quiet")

// liveTick turns a provider price event into a tick. The event's timestamp
// is the minute the price belongs to, not the moment of the price: the
// moment is when the event arrives, so that is the tick's time and an
// alert's triggered_at, and latency is measured from it. The minute places
// the price in its candle, and an event for an older minute corrects a
// closed candle's close (see Service.apply).
func liveTick(m wsMessage, received time.Time) Tick {
	t := Tick{Symbol: m.Symbol, Price: m.Price, Time: received, Received: received}
	if m.Timestamp > 0 {
		t.Minute = time.UnixMilli(int64(m.Timestamp * millisPerSecond)).UTC().Truncate(time.Minute)
	}
	return t
}

func (f *Feed) send(ctx context.Context, conn *websocket.Conn, action string, symbols []string) error {
	for start := 0; start < len(symbols); start += symbolsPerMessage {
		chunk := symbols[start:min(start+symbolsPerMessage, len(symbols))]
		msg, err := json.Marshal(map[string]any{
			"action": action,
			"params": map[string]string{"symbols": strings.Join(chunk, ",")},
		})
		if err != nil {
			return err
		}
		if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
			return err
		}
	}
	return nil
}
