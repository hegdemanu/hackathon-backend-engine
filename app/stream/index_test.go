package stream

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/hegdemanu/hackathon-backend/app/rule"
)

// TestThresholdIndexMatchesFullScan checks the index fires exactly the
// alerts a scan of every rule on every tick would fire, also while rules are
// removed and the set compacts. Crossing rules may keep a stale "active" flag
// while skipped, but the price must move back across the threshold before
// the next crossing, which visits and resets them.
func TestThresholdIndexMatchesFullScan(t *testing.T) {
	ops := []string{rule.OpGT, rule.OpGTE, rule.OpLT, rule.OpLTE, rule.OpCrossesAbove, rule.OpCrossesBelow}
	rng := rand.New(rand.NewPCG(7, 7))
	rs := newRuleSet()
	slots := map[string]int{}
	slot := func(key string) int {
		if _, ok := slots[key]; !ok {
			slots[key] = len(slots)
		}
		return slots[key]
	}
	live := map[string]*rule.Rule{}
	for i := 0; i < 600; i++ {
		body := fmt.Sprintf(`{"symbols":["X"],"condition":{"left":{"price":{}},"op":%q,"right":{"value":%d}}}`,
			ops[rng.IntN(len(ops))], 90+rng.IntN(21))
		r, err := rule.Parse("u", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = fmt.Sprint(i)
		rs.add(r, false, slot)
		live[r.ID] = r
	}
	scanActive := map[string]bool{}
	var prev rule.MapSnapshot
	price := 100.0
	for step := 0; step < 5000; step++ {
		if step%500 == 250 { // remove about a fifth of the rules, compacting on the way
			for id := range live {
				if rng.IntN(5) == 0 {
					rs.remove(id)
					delete(live, id)
				}
			}
		}
		price += float64(rng.IntN(7) - 3)
		cur := rule.MapSnapshot{rule.PriceKey: price}
		prevPrice, hasPrev := prev[rule.PriceKey]
		curV := rule.Values{price}
		var prevV rule.Values
		if hasPrev {
			prevV = rule.Values{prevPrice}
		}

		indexFired := map[string]bool{}
		rs.visit(prevPrice, price, hasPrev, func(i int32) {
			ok := rs.eval(i, curV, prevV)
			if ok && !rs.hot[i].active {
				indexFired[rs.cold[i].ID] = true
			}
			rs.hot[i].active = ok
		})
		for id, r := range live {
			ok := r.Condition.Evaluate(cur, prev, nil)
			scanFired := ok && !scanActive[id]
			scanActive[id] = ok
			if scanFired != indexFired[id] {
				t.Fatalf("step %d price %v rule %s: index fired %v, full scan fired %v",
					step, price, r.Raw, indexFired[id], scanFired)
			}
		}
		if len(indexFired) > 0 && rs.len() != len(live) {
			t.Fatalf("index holds %d rules, want %d", rs.len(), len(live))
		}
		prev = cur
	}
	if rs.dead >= minCompact && rs.dead > rs.len() {
		t.Fatalf("%d tombstones for %d rules: never compacted", rs.dead, rs.len())
	}
}
