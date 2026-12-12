package stream

import (
	"slices"
	"sort"

	"github.com/hegdemanu/hackathon-backend/app/rule"
)

// ruleSet is the rules of one symbol, laid out for the tick loop.
//
// Which rules a tick visits: most rules compare the price with a constant.
// Such a rule's truth can only change when the price moves across its
// threshold, so those rules are kept sorted by threshold and a tick from p0
// to p1 visits only thresholds in [min(p0,p1), max(p0,p1)]: O(log n + k)
// instead of O(n). Every other rule is visited on every tick. A crossing
// rule skipped after firing keeps its active flag, which is harmless: the
// price must move back across the threshold before it can cross again, and
// that tick visits and resets it.
//
// How they are stored: what a visit reads (the active flag and the program)
// is contiguous per symbol, in hot and arena, and the rule itself, which is
// only needed when a rule fires, is in cold. At millions of rules a pointer
// to a separate object per rule costs a cache miss per rule per tick, and
// that miss, not the evaluation, was most of the tick's cost.
//
// A rule is addressed by its index in hot and cold. Removing a rule leaves
// a tombstone; when tombstones outnumber live rules the set is compacted.
type ruleSet struct {
	hot   []hotRule
	cold  []*rule.Rule // nil for a removed rule
	arena rule.Program // every rule's program, back to back
	byID  map[string]int32
	dead  int // tombstones in hot and cold

	general []int32   // rules visited on every tick
	sorted  []int32   // threshold rules, ascending by threshold
	bounds  []float64 // threshold of sorted[i], searched without touching hot
	pending []int32   // threshold rules not evaluated yet: their first tick visits them
}

// hotRule is what the tick loop reads for a rule.
type hotRule struct {
	threshold float64 // for price-vs-constant rules
	progAt    int32   // the rule's program is arena[progAt : progAt+progLen]
	progLen   int32
	active    bool // the condition was true at the last tick
	indexed   bool // a threshold rule
}

// minCompact keeps small sets from compacting on every removal.
const minCompact = 64

func newRuleSet() *ruleSet { return &ruleSet{byID: map[string]int32{}} }

func (rs *ruleSet) len() int { return len(rs.byID) }

// add indexes r, compiling its condition against slot. active is its state
// saved from before a restart.
func (rs *ruleSet) add(r *rule.Rule, active bool, slot func(string) int) {
	if _, ok := rs.byID[r.ID]; ok {
		rs.remove(r.ID)
	}
	at := len(rs.arena)
	rs.arena = r.Condition.CompileAppend(rs.arena, slot)
	h := hotRule{progAt: int32(at), progLen: int32(len(rs.arena) - at), active: active}
	i := int32(len(rs.hot))
	if t, ok := r.Condition.PriceThreshold(); ok {
		h.threshold, h.indexed = t, true
		rs.pending = append(rs.pending, i)
	} else {
		rs.general = append(rs.general, i)
	}
	rs.hot = append(rs.hot, h)
	rs.cold = append(rs.cold, r)
	rs.byID[r.ID] = i
}

func (rs *ruleSet) remove(id string) {
	i, ok := rs.byID[id]
	if !ok {
		return
	}
	delete(rs.byID, id)
	rs.cold[i] = nil
	rs.dead++
	if h := rs.hot[i]; !h.indexed {
		rs.general = without(rs.general, i)
	} else if slices.Contains(rs.pending, i) {
		rs.pending = without(rs.pending, i)
	} else {
		for j := sort.SearchFloat64s(rs.bounds, h.threshold); j < len(rs.sorted); j++ {
			if rs.sorted[j] == i {
				rs.sorted = slices.Delete(rs.sorted, j, j+1)
				rs.bounds = slices.Delete(rs.bounds, j, j+1)
				break
			}
		}
	}
	if rs.dead > minCompact && rs.dead > rs.len() {
		rs.compact()
	}
}

func without(list []int32, i int32) []int32 {
	if j := slices.Index(list, i); j >= 0 {
		return slices.Delete(list, j, j+1)
	}
	return list
}

// compact drops tombstones and the programs of removed rules, keeping the
// order of everything else.
func (rs *ruleSet) compact() {
	moved := make([]int32, len(rs.hot)) // old index -> new index
	hot := make([]hotRule, 0, rs.len())
	cold := make([]*rule.Rule, 0, rs.len())
	var arena rule.Program
	for i, r := range rs.cold {
		if r == nil {
			continue
		}
		h := rs.hot[i]
		at := len(arena)
		arena = append(arena, rs.arena[h.progAt:h.progAt+h.progLen]...)
		h.progAt = int32(at)
		moved[i] = int32(len(hot))
		rs.byID[r.ID] = moved[i]
		hot = append(hot, h)
		cold = append(cold, r)
	}
	for _, list := range [][]int32{rs.general, rs.sorted, rs.pending} {
		for j, i := range list {
			list[j] = moved[i]
		}
	}
	rs.hot, rs.cold, rs.arena, rs.dead = hot, cold, arena, 0
}

// eval decides rule i on the symbol's values.
func (rs *ruleSet) eval(i int32, cur, prev rule.Values) bool {
	h := &rs.hot[i]
	return rs.arena[h.progAt:h.progAt+h.progLen].Eval(cur, prev)
}

// visit calls fn for every rule whose state may change on a tick that moves
// the price from prev to cur. hasPrev is false on a symbol's first tick.
func (rs *ruleSet) visit(prev, cur float64, hasPrev bool, fn func(int32)) {
	for _, i := range rs.general {
		fn(i)
	}
	if !hasPrev {
		for _, i := range rs.sorted {
			fn(i)
		}
	} else {
		lo, hi := min(prev, cur), max(prev, cur)
		for j := sort.SearchFloat64s(rs.bounds, lo); j < len(rs.bounds) && rs.bounds[j] <= hi; j++ {
			fn(rs.sorted[j])
		}
	}
	if len(rs.pending) > 0 {
		for _, i := range rs.pending {
			fn(i)
			rs.insertSorted(i)
		}
		rs.pending = rs.pending[:0]
	}
}

func (rs *ruleSet) insertSorted(i int32) {
	t := rs.hot[i].threshold
	j := sort.Search(len(rs.bounds), func(j int) bool { return rs.bounds[j] > t })
	rs.sorted = slices.Insert(rs.sorted, j, i)
	rs.bounds = slices.Insert(rs.bounds, j, t)
}
