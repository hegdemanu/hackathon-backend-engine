package loadtest

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	bolt "go.etcd.io/bbolt"
)

// seedChunk is how many rules one seed transaction writes.
const seedChunk = 10_000

// Seed writes n stream rules over the given number of symbols into db, one
// rule per user, through the same parser and repository as the API. It is
// for restart tests: serve on the seeded database must rebuild the index.
func Seed(db *bolt.DB, n, symbols int) error {
	repo := rule.NewRepository(db)
	rng := rand.New(rand.NewPCG(1, 2))
	created := time.Now().UTC()
	chunk := make([]*rule.Rule, 0, seedChunk)
	for i := range n {
		body := fmt.Sprintf(templates[rng.IntN(len(templates))], symbolName(rng.IntN(symbols)), 90+rng.Float64()*20)
		r, err := rule.Parse(fmt.Sprintf("user-%d", i), bytes.NewReader([]byte(body)))
		if err != nil {
			return err
		}
		r.ID, r.CreatedAt = fmt.Sprintf("r-%d", i), created
		chunk = append(chunk, r)
		if len(chunk) == seedChunk || i == n-1 {
			if err := repo.SaveAll(chunk); err != nil {
				return err
			}
			chunk = chunk[:0]
		}
	}
	return nil
}

// symbolName is the i-th synthetic symbol. EVAL symbols get no WebSocket
// subscription, so a seeded engine does not ask the provider for them.
func symbolName(i int) string { return fmt.Sprintf("EVAL:S%05d", i) }

// liveSymbolName is the i-th synthetic symbol of a load test. It is not an
// EVAL symbol, so it takes the path real market symbols take: market state is
// flushed without its candle history, which is rebuilt from the API after a
// restart. The load test has no feed and no API, so nothing is fetched.
func liveSymbolName(i int) string { return fmt.Sprintf("LOAD%05d", i) }
