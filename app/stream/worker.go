package stream

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/coder/websocket"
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
}

// NewFeed returns a WebSocket feed for svc.
func NewFeed(svc *Service, url, apiKey string) *Feed {
	return &Feed{svc: svc, url: url, apiKey: apiKey}
}

// Run connects and reconnects until ctx ends.
func (f *Feed) Run(ctx context.Context) {
	backoff := minBackoff
	for ctx.Err() == nil {
		start := time.Now()
		err := f.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > stableAfter {
			backoff = minBackoff
		}
		slog.Warn("websocket disconnected, reconnecting", "err", err, "in", backoff)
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

func (f *Feed) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, f.url+"?apikey="+f.apiKey, nil)
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(readLimitBytes)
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
			if json.Unmarshal(data, &m) == nil {
				msgs <- m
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
				f.svc.Submit(liveTick(m, time.Now().UTC()))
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

// liveTick stamps a provider price with the provider's timestamp: the brief
// defines triggered_at as the tick's time, and the same time places the tick
// in the candle the API builds. Twelve Data rounds it down to the minute.
// Without a timestamp the arrival time is used.
func liveTick(m wsMessage, received time.Time) Tick {
	at := received
	if m.Timestamp > 0 {
		at = time.UnixMilli(int64(m.Timestamp * millisPerSecond)).UTC()
	}
	return Tick{Symbol: m.Symbol, Price: m.Price, Time: at, Received: received}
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

// RunFlusher saves symbol market state every interval until ctx ends.
func (s *Service) RunFlusher(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := s.Flush(); err != nil {
				slog.Error("flush", "err", err)
			}
			return
		case <-t.C:
			if err := s.Flush(); err != nil {
				slog.Error("flush", "err", err)
			}
		}
	}
}
