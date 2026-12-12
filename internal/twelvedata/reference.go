package twelvedata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
)

// List is one of Twelve Data's reference catalogs. Each call costs one
// credit, however long the list.
type List string

// Reference catalogs.
const (
	ListStocks = List("stocks")
	ListForex  = List("forex_pairs")
	ListCrypto = List("cryptocurrencies")
)

// maxListSize bounds a reference list response. The stock list is about
// 60 MB, so it is decoded as a stream and never held whole.
const maxListSize = 256 << 20

// Fields of a reference list response envelope.
const (
	fieldData    = "data"
	fieldStatus  = "status"
	fieldCode    = "code"
	fieldMessage = "message"
)

// Instrument is one row of a reference list. Each list fills its own
// fields: stocks the exchange ones, forex and crypto the currency ones.
type Instrument struct {
	Symbol             string   `json:"symbol"`
	Name               string   `json:"name"`
	Exchange           string   `json:"exchange"`
	Country            string   `json:"country"`
	Currency           string   `json:"currency"`
	Type               string   `json:"type"`
	CurrencyBase       string   `json:"currency_base"`
	CurrencyQuote      string   `json:"currency_quote"`
	CurrencyGroup      string   `json:"currency_group"`
	AvailableExchanges []string `json:"available_exchanges"`
}

// Instruments streams every row of list to each, in the API's order. It
// spends one credit and does not retry: callers refresh on a schedule.
func (c *Client) Instruments(ctx context.Context, list List, each func(Instrument)) error {
	endpoint := string(list)
	if err := c.limiter.Acquire(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/"+endpoint, nil)
	if err != nil {
		return err
	}
	if c.apiKey != "" {
		req.Header.Set(headerAuthorization, authScheme+c.apiKey)
	}
	resp, err := c.lists.Do(req)
	if err != nil {
		obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeError).Inc()
		return fmt.Errorf("twelve data %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeError).Inc()
		return &APIError{Code: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	if err := decodeList(io.LimitReader(resp.Body, maxListSize), each); err != nil {
		obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeError).Inc()
		return fmt.Errorf("decode %s: %w", endpoint, err)
	}
	obs.TDRequests.WithLabelValues(endpoint, obs.OutcomeOK).Inc()
	return nil
}

// decodeList reads {"data": [...], "status": "ok"} one row at a time.
func decodeList(r io.Reader, each func(Instrument)) error {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	var status APIError
	var statusText string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case fieldData:
			if err := decodeRows(dec, each); err != nil {
				return err
			}
		case fieldStatus:
			err = dec.Decode(&statusText)
		case fieldCode:
			err = dec.Decode(&status.Code)
		case fieldMessage:
			err = dec.Decode(&status.Message)
		default:
			var skip json.RawMessage
			err = dec.Decode(&skip)
		}
		if err != nil {
			return err
		}
	}
	if statusText == statusError {
		return &status
	}
	return nil
}

func decodeRows(dec *json.Decoder, each func(Instrument)) error {
	if err := expectDelim(dec, '['); err != nil {
		return err
	}
	for dec.More() {
		var row Instrument
		if err := dec.Decode(&row); err != nil {
			return err
		}
		each(row)
	}
	return expectDelim(dec, ']')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != want {
		return fmt.Errorf("got %v, want %q", tok, want)
	}
	return nil
}
