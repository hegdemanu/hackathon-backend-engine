package twelvedata

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/hegdemanu/hackathon-backend/internal/clock"
)

const (
	stocksBody = `{"data":[
		{"symbol":"AAPL","name":"Apple Inc","currency":"USD","exchange":"NASDAQ","country":"United States","type":"Common Stock","figi_code":"x"},
		{"symbol":"VOD","name":"Vodafone","currency":"GBp","exchange":"LSE","country":"United Kingdom","type":"Common Stock"}
	],"count":2,"status":"ok"}`
	listErrorBody = `{"code":400,"message":"bad list","status":"error"}`
)

func TestInstrumentsStreamsRowsAndSpendsOneCredit(t *testing.T) {
	var path, auth string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get(headerAuthorization)
		_, _ = w.Write([]byte(stocksBody))
	}), clock.System{})

	var got []Instrument
	if err := c.Instruments(context.Background(), ListStocks, func(i Instrument) { got = append(got, i) }); err != nil {
		t.Fatal(err)
	}
	if path != "/"+string(ListStocks) || auth != authScheme+testKey {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if len(got) != 2 || got[0].Symbol != "AAPL" || got[1].Exchange != "LSE" {
		t.Fatalf("rows = %+v", got)
	}
	if used := c.limiter.Used(); used != 1 {
		t.Fatalf("used %d credits, want 1", used)
	}
}

func TestInstrumentsReportsAPIErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		code   int
	}{
		{"error envelope", http.StatusOK, listErrorBody, http.StatusBadRequest},
		{"http status", http.StatusBadGateway, "", http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}), clock.System{})
			err := c.Instruments(context.Background(), ListForex, func(Instrument) {})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != tt.code {
				t.Fatalf("err = %v, want API error %d", err, tt.code)
			}
		})
	}
}

func TestInstrumentsRejectsMalformedBody(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"symbol":"AAPL"}}`))
	}), clock.System{})
	if err := c.Instruments(context.Background(), ListCrypto, func(Instrument) {}); err == nil {
		t.Fatal("want an error for data that is not an array")
	}
}
