package stream

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/hegdemanu/hackathon-backend/app/rule"
)

// TestThresholdIndexMatchesFullScan checks the index fires exactly the
// alerts a scan of every rule on every tick would fire. Crossing rules may
// keep a stale "active" flag while skipped, but the price must move back
// across the threshold before the next crossing, which visits and resets them.
func TestThresholdIndexMatchesFullScan(t *testing.T) {
	ops := []string{rule.OpGT, rule.OpGTE, rule.OpLT, rule.OpLTE, rule.OpCrossesAbove, rule.OpCrossesBelow}
	rng := rand.New(rand.NewPCG(7, 7))
	rs := newRuleSet()
	var all []*ruleRef
	for i := 0; i < 300; i++ {
		body := fmt.Sprintf(`{"symbols":["X"],"condition":{"left":{"price":{}},"op":%q,"right":{"value":%d}}}`,
			ops[rng.IntN(len(ops))], 90+rng.IntN(21))
		r, err := rule.Parse("u", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = fmt.Sprint(i)
		ref := &ruleRef{rule: r}
		rs.add(ref)
		all = append(all, ref)
	}
	scanActive := make(map[*ruleRef]bool)
	var prev rule.MapSnapshot
	price := 100.0
	for step := 0; step < 5000; step++ {
		price += float64(rng.IntN(7) - 3)
		cur := rule.MapSnapshot{rule.PriceKey: price}
		prevPrice, hasPrev := prev[rule.PriceKey]

		indexFired := map[*ruleRef]bool{}
		rs.visit(prevPrice, price, hasPrev, func(ref *ruleRef) {
			ok := ref.rule.Condition.Evaluate(cur, prev, nil)
			if ok && !ref.active {
				indexFired[ref] = true
			}
			ref.active = ok
		})
		for _, ref := range all {
			ok := ref.rule.Condition.Evaluate(cur, prev, nil)
			scanFired := ok && !scanActive[ref]
			scanActive[ref] = ok
			if scanFired != indexFired[ref] {
				t.Fatalf("step %d price %v rule %s: index fired %v, full scan fired %v",
					step, price, ref.rule.Raw, indexFired[ref], scanFired)
			}
		}
		prev = cur
	}
}
