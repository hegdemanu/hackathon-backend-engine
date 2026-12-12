package rule

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"
)

var programOps = []string{OpGT, OpGTE, OpLT, OpLTE, OpCrossesAbove, OpCrossesBelow}

var programOperands = []string{
	`{"price":{}}`,
	`{"indicator":{"name":"sma","interval":"1min","time_period":5}}`,
	`{"indicator":{"name":"rsi","interval":"5min","time_period":14}}`,
	`{"value":1}`, `{"value":2}`, `{"value":3}`,
}

// randomCondition returns a random condition tree as JSON.
func randomCondition(rng *rand.Rand, depth int) string {
	if depth > 0 && rng.IntN(3) == 0 {
		kind := keyAll
		if rng.IntN(2) == 0 {
			kind = keyAny
		}
		n := 1 + rng.IntN(3)
		children := make([]json.RawMessage, n)
		for i := range children {
			children[i] = json.RawMessage(randomCondition(rng, depth-1))
		}
		b, _ := json.Marshal(map[string][]json.RawMessage{kind: children})
		return string(b)
	}
	return fmt.Sprintf(`{"left":%s,"op":"%s","right":%s}`,
		programOperands[rng.IntN(len(programOperands))], programOps[rng.IntN(len(programOps))],
		programOperands[rng.IntN(len(programOperands))])
}

// Every program decides exactly what its tree decides, on random trees and
// random values, including unknown values and the first tick.
func TestProgramMatchesTree(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	for range 2000 {
		raw := randomCondition(rng, 3)
		c, err := ParseCondition(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		slots := map[string]int{}
		prog := c.Compile(func(key string) int {
			if _, ok := slots[key]; !ok {
				slots[key] = len(slots)
			}
			return slots[key]
		})
		keys := make([]string, len(slots))
		for key, slot := range slots {
			keys[slot] = key
		}
		for range 20 {
			cur, curMap := randomValues(rng, slots)
			prev, prevMap := randomValues(rng, slots)
			if rng.IntN(5) == 0 {
				prev, prevMap = nil, nil
			}
			var prevSnap Snapshot
			if prevMap != nil {
				prevSnap = prevMap
			}
			treeValues := map[string]float64{}
			if got, want := prog.Eval(cur, prev), c.Evaluate(curMap, prevSnap, treeValues); got != want {
				t.Fatalf("%s\ncur %v prev %v: program %v, tree %v", raw, curMap, prevMap, got, want)
			}
			progValues := map[string]float64{}
			prog.Record(cur, func(slot int32) string { return keys[slot] }, progValues)
			if !maps.Equal(progValues, treeValues) {
				t.Fatalf("%s\ncur %v: program records %v, tree %v", raw, curMap, progValues, treeValues)
			}
		}
	}
}

func randomValues(rng *rand.Rand, slots map[string]int) (Values, MapSnapshot) {
	v := make(Values, len(slots))
	m := MapSnapshot{}
	for key, slot := range slots {
		if rng.IntN(6) == 0 {
			v[slot] = Unknown
			continue
		}
		x := float64(rng.IntN(5)) // small integers, so ties and crossings happen
		v[slot], m[key] = x, x
	}
	return v, m
}
