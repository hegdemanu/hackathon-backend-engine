package stream

import (
	"slices"
	"sort"
)

// ruleSet is the rules of one symbol, arranged so a tick visits only the
// rules whose state can change.
//
// Most rules compare the price with a constant. Such a rule's truth can only
// change when the price moves across its threshold, so those rules sit in a
// slice sorted by threshold and a tick from p0 to p1 visits only thresholds
// in [min(p0,p1), max(p0,p1)]: O(log n + k) instead of O(n). Every other
// rule is visited on every tick. A crossing rule skipped after firing keeps
// its active flag, which is harmless: the price must move back across the
// threshold before it can cross again, and that tick visits and resets it.
type ruleSet struct {
	byID    map[string]*ruleRef
	general []*ruleRef
	sorted  []*ruleRef // threshold rules, ascending by threshold
	bounds  []float64  // sorted[i].threshold, searched without touching the refs
	pending []*ruleRef // threshold rules not evaluated yet: their first tick visits them
}

func newRuleSet() *ruleSet { return &ruleSet{byID: map[string]*ruleRef{}} }

func (rs *ruleSet) len() int { return len(rs.byID) }

func (rs *ruleSet) add(ref *ruleRef) {
	if old := rs.byID[ref.rule.ID]; old != nil {
		rs.remove(ref.rule.ID)
	}
	rs.byID[ref.rule.ID] = ref
	if t, ok := ref.rule.Condition.PriceThreshold(); ok {
		ref.threshold, ref.indexed = t, true
		rs.pending = append(rs.pending, ref)
		return
	}
	rs.general = append(rs.general, ref)
}

func (rs *ruleSet) remove(id string) {
	ref := rs.byID[id]
	if ref == nil {
		return
	}
	delete(rs.byID, id)
	rs.general = without(rs.general, ref)
	rs.pending = without(rs.pending, ref)
	if ref.indexed {
		for i := sort.SearchFloat64s(rs.bounds, ref.threshold); i < len(rs.sorted); i++ {
			if rs.sorted[i] == ref {
				rs.sorted = slices.Delete(rs.sorted, i, i+1)
				rs.bounds = slices.Delete(rs.bounds, i, i+1)
				break
			}
		}
	}
}

func without(list []*ruleRef, ref *ruleRef) []*ruleRef {
	for i, r := range list {
		if r == ref {
			return append(list[:i], list[i+1:]...)
		}
	}
	return list
}

// visit calls fn for every rule whose state may change on a tick that moves
// the price from prev to cur. hasPrev is false on a symbol's first tick.
func (rs *ruleSet) visit(prev, cur float64, hasPrev bool, fn func(*ruleRef)) {
	for _, ref := range rs.general {
		fn(ref)
	}
	if !hasPrev {
		for _, ref := range rs.sorted {
			fn(ref)
		}
	} else {
		lo, hi := min(prev, cur), max(prev, cur)
		for i := sort.SearchFloat64s(rs.bounds, lo); i < len(rs.bounds) && rs.bounds[i] <= hi; i++ {
			fn(rs.sorted[i])
		}
	}
	if len(rs.pending) > 0 {
		for _, ref := range rs.pending {
			fn(ref)
			rs.insertSorted(ref)
		}
		rs.pending = rs.pending[:0]
	}
}

func (rs *ruleSet) insertSorted(ref *ruleRef) {
	i := sort.Search(len(rs.bounds), func(i int) bool { return rs.bounds[i] > ref.threshold })
	rs.sorted = slices.Insert(rs.sorted, i, ref)
	rs.bounds = slices.Insert(rs.bounds, i, ref.threshold)
}
