package rule

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/apperr"
)

// Limits on a single rule.
const (
	maxSymbols = 200
	// maxRulesPerUser keeps one user from growing the index without bound.
	maxRulesPerUser = 1000
	maxNameLen      = 200
	maxBodySize     = 64 << 10
	maxSymbolLen    = 64
	maxUserIDLen    = 128 // matches the path check in httpx.ValidUserID
	idRandomBytes   = 8   // 64 random bits per rule id
)

// Listener is told about rule changes, so the stream can index them.
type Listener interface {
	RuleAdded(*Rule)
	RuleDeleted(*Rule)
}

// Service manages rules.
type Service struct {
	repo      *Repository
	listeners []Listener
	symbols   SymbolResolver
}

// NewService returns a rule service that upper-cases symbols until
// UseResolver wires in a catalog.
func NewService(repo *Repository) *Service { return &Service{repo: repo, symbols: UpperCase{}} }

// UseResolver makes new rules spell symbols as r does. Call it before
// serving requests.
func (s *Service) UseResolver(r SymbolResolver) { s.symbols = r }

// Subscribe registers l for rule changes.
func (s *Service) Subscribe(l Listener) { s.listeners = append(s.listeners, l) }

// Load replays every stored rule to the listeners, at startup, from every
// core at once: listeners must be safe for concurrent RuleAdded calls, as
// they are for API requests.
func (s *Service) Load() (int, error) {
	var n atomic.Int64
	err := s.repo.All(func(r *Rule) {
		n.Add(1)
		for _, l := range s.listeners {
			l.RuleAdded(r)
		}
	})
	return int(n.Load()), err
}

type createRequest struct {
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
	Event     *Event          `json:"event"`
}

// Parse validates a create request body into a rule without saving it,
// upper-casing its symbols.
func Parse(userID string, body io.Reader) (*Rule, error) {
	return ParseWith(userID, body, UpperCase{})
}

// ParseWith is Parse with symbols spelled by resolver.
func ParseWith(userID string, body io.Reader, resolver SymbolResolver) (*Rule, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxBodySize+1))
	if err != nil {
		return nil, apperr.Invalid("cannot read body: %v", err)
	}
	if len(data) > maxBodySize {
		return nil, apperr.Invalid("body is larger than %d bytes", maxBodySize)
	}
	var req createRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&req); err != nil {
		return nil, apperr.Invalid("body is not valid JSON for a rule: %v; expected {\"name\", \"symbols\": [...], \"condition\": {...}}", err)
	}
	if len(req.Name) > maxNameLen {
		return nil, apperr.Invalid("name is longer than %d characters", maxNameLen)
	}
	symbols, err := cleanSymbols(req.Symbols, resolver)
	if err != nil {
		return nil, err
	}
	hasCondition := len(req.Condition) > 0 && string(req.Condition) != "null"
	switch {
	case req.Event != nil && hasCondition:
		return nil, apperr.Invalid("a rule has either \"condition\" or \"event\", not both")
	case req.Event != nil:
		if !eventTypes[req.Event.Type] {
			return nil, apperr.Invalid("event.type %q is not supported; use \"news\"", req.Event.Type)
		}
		return &Rule{UserID: userID, Name: req.Name, Symbols: symbols, Event: req.Event}, nil
	case !hasCondition:
		return nil, apperr.Invalid("condition is required, for example {\"left\": {\"price\": {}}, \"op\": \"gt\", \"right\": {\"value\": 1.085}}; or use {\"event\": {\"type\": \"news\"}}")
	}
	cond, err := ParseCondition(req.Condition)
	if err != nil {
		return nil, apperr.Invalid("%v", err)
	}
	r := &Rule{UserID: userID, Name: req.Name, Symbols: symbols, Raw: req.Condition, Condition: cond}
	if r.Daily() && r.Intraday() {
		return nil, apperr.Invalid("condition mixes intraday indicators with 1day indicators or fields; split it into a stream rule and a daily rule")
	}
	return r, nil
}

func cleanSymbols(in []string, resolver SymbolResolver) ([]string, error) {
	if len(in) == 0 {
		return nil, apperr.Invalid("symbols must be a non-empty array, for example [\"EUR/USD\"]")
	}
	if len(in) > maxSymbols {
		return nil, apperr.Invalid("symbols has %d entries, at most %d are allowed", len(in), maxSymbols)
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for i, s := range in {
		s = NormalizeSymbol(s, resolver)
		if s == "" || len(s) > maxSymbolLen || strings.ContainsAny(s, ",\x00 ") {
			return nil, apperr.Invalid("symbols[%d]: %q is not a valid symbol", i, in[i])
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// Create validates and stores a rule.
func (s *Service) Create(userID string, body io.Reader) (*Rule, error) {
	if err := validUser(userID); err != nil {
		return nil, err
	}
	r, err := ParseWith(userID, body, s.symbols)
	if err != nil {
		return nil, err
	}
	r.ID = newID()
	r.CreatedAt = time.Now().UTC()
	if err := s.repo.Insert(r, maxRulesPerUser); err != nil {
		if errors.Is(err, ErrUserFull) {
			return nil, apperr.Invalid("user %q already has %d rules, the maximum; delete some first", userID, maxRulesPerUser)
		}
		return nil, fmt.Errorf("save rule: %w", err)
	}
	for _, l := range s.listeners {
		l.RuleAdded(r)
	}
	return r, nil
}

// List returns a user's rules.
func (s *Service) List(userID string) ([]*Rule, error) {
	if err := validUser(userID); err != nil {
		return nil, err
	}
	return s.repo.ListByUser(userID)
}

// Get returns one rule.
func (s *Service) Get(userID, ruleID string) (*Rule, error) {
	r, err := s.repo.Get(userID, ruleID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, apperr.NotFound("rule %q not found for user %q", ruleID, userID)
	}
	return r, nil
}

// Delete removes a rule.
func (s *Service) Delete(userID, ruleID string) error {
	r, err := s.Get(userID, ruleID)
	if err != nil {
		return err
	}
	found, err := s.repo.Delete(userID, ruleID)
	if err != nil {
		return err
	}
	if !found {
		return apperr.NotFound("rule %q not found for user %q", ruleID, userID)
	}
	for _, l := range s.listeners {
		l.RuleDeleted(r)
	}
	return nil
}

func validUser(id string) error {
	if id == "" || len(id) > maxUserIDLen || strings.ContainsRune(id, 0) {
		return apperr.Invalid("user_id must be 1 to %d characters", maxUserIDLen)
	}
	return nil
}

func newID() string {
	b := make([]byte, idRandomBytes)
	_, _ = rand.Read(b)
	return "r_" + hex.EncodeToString(b)
}
