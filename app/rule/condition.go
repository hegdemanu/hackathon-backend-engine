package rule

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// maxDepth bounds nesting so a hostile rule cannot exhaust the stack.
const maxDepth = 32

// Pair is the two sides of a comparison at one moment.
type Pair struct {
	Left, Right float64
	OK          bool // both sides are known
}

// Operator decides a comparison from the current and the previous pair.
type Operator func(cur, prev Pair) bool

// Operator names.
const (
	OpGT           = "gt"
	OpGTE          = "gte"
	OpLT           = "lt"
	OpLTE          = "lte"
	OpCrossesAbove = "crosses_above"
	OpCrossesBelow = "crosses_below"
)

// Condition keys.
const (
	keyAll   = "all"
	keyAny   = "any"
	keyLeft  = "left"
	keyOp    = "op"
	keyRight = "right"
)

// operators is the one place an operator is registered.
var operators = map[string]Operator{
	OpGT:  now(func(l, r float64) bool { return l > r }),
	OpGTE: now(func(l, r float64) bool { return l >= r }),
	OpLT:  now(func(l, r float64) bool { return l < r }),
	OpLTE: now(func(l, r float64) bool { return l <= r }),
	// A crossing needs a real previous value: no previous tick is no crossing.
	OpCrossesAbove: func(cur, prev Pair) bool {
		return cur.OK && prev.OK && prev.Left <= prev.Right && cur.Left > cur.Right
	},
	OpCrossesBelow: func(cur, prev Pair) bool {
		return cur.OK && prev.OK && prev.Left >= prev.Right && cur.Left < cur.Right
	},
}

func now(f func(l, r float64) bool) Operator {
	return func(cur, _ Pair) bool { return cur.OK && f(cur.Left, cur.Right) }
}

func operatorNames() string {
	names := make([]string, 0, len(operators))
	for k := range operators {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// Condition is a node of a rule's condition tree: exactly one of All, Any or
// a comparison.
type Condition struct {
	All   []*Condition
	Any   []*Condition
	Left  Operand
	Right Operand
	Op    string
	opFn  Operator
}

// ParseCondition parses and validates a condition. Errors name the JSON path
// of the problem.
func ParseCondition(raw json.RawMessage) (*Condition, error) {
	return parseCondition(raw, "condition", 0)
}

func parseCondition(raw json.RawMessage, path string, depth int) (*Condition, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%s: nested deeper than %d levels", path, maxDepth)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s: must be an object with \"all\", \"any\", or \"left\", \"op\" and \"right\"", path)
	}
	if list, ok := obj[keyAll]; ok {
		return parseGroup(obj, list, keyAll, path, depth)
	}
	if list, ok := obj[keyAny]; ok {
		return parseGroup(obj, list, keyAny, path, depth)
	}
	for k := range obj {
		if k != keyLeft && k != keyOp && k != keyRight {
			return nil, fmt.Errorf("%s: unknown key %q, a comparison has only \"left\", \"op\" and \"right\"", path, k)
		}
	}
	c := &Condition{}
	for _, side := range []string{keyLeft, keyOp, keyRight} {
		if _, ok := obj[side]; !ok {
			return nil, fmt.Errorf("%s: missing %q; a comparison needs \"left\", \"op\" and \"right\"", path, side)
		}
	}
	if err := json.Unmarshal(obj[keyOp], &c.Op); err != nil {
		return nil, fmt.Errorf("%s.op: must be a string, one of: %s", path, operatorNames())
	}
	fn, ok := operators[c.Op]
	if !ok {
		return nil, fmt.Errorf("%s.op: unknown operator %q, expected one of: %s", path, c.Op, operatorNames())
	}
	c.opFn = fn
	var err error
	if c.Left, err = parseOperand(obj[keyLeft]); err != nil {
		return nil, fmt.Errorf("%s.left: %w", path, err)
	}
	if c.Right, err = parseOperand(obj[keyRight]); err != nil {
		return nil, fmt.Errorf("%s.right: %w", path, err)
	}
	return c, nil
}

func parseGroup(obj map[string]json.RawMessage, list json.RawMessage, kind, path string, depth int) (*Condition, error) {
	if len(obj) != 1 {
		return nil, fmt.Errorf("%s: %q must be the only key of its object", path, kind)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(list, &items); err != nil {
		return nil, fmt.Errorf("%s.%s: must be an array of conditions", path, kind)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s.%s: must have at least one condition", path, kind)
	}
	children := make([]*Condition, 0, len(items))
	for i, item := range items {
		child, err := parseCondition(item, fmt.Sprintf("%s.%s[%d]", path, kind, i), depth+1)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	if kind == keyAll {
		return &Condition{All: children}, nil
	}
	return &Condition{Any: children}, nil
}

// Evaluate decides the condition on cur, using prev for crossings. It records
// every operand value it saw in values, keyed by operand key.
func (c *Condition) Evaluate(cur, prev Snapshot, values map[string]float64) bool {
	switch {
	case c.All != nil:
		result := true
		for _, child := range c.All {
			// No short-circuit: values of every branch are useful in the alert.
			if !child.Evaluate(cur, prev, values) {
				result = false
			}
		}
		return result
	case c.Any != nil:
		result := false
		for _, child := range c.Any {
			if child.Evaluate(cur, prev, values) {
				result = true
			}
		}
		return result
	}
	curPair := resolvePair(c.Left, c.Right, cur)
	var prevPair Pair
	if prev != nil {
		prevPair = resolvePair(c.Left, c.Right, prev)
	}
	if curPair.OK && values != nil {
		record(values, c.Left, curPair.Left)
		record(values, c.Right, curPair.Right)
	}
	return c.opFn(curPair, prevPair)
}

func record(values map[string]float64, op Operand, v float64) {
	if _, isConst := op.(Const); !isConst {
		values[op.Key()] = v
	}
}

func resolvePair(left, right Operand, s Snapshot) Pair {
	l, okL := left.Resolve(s)
	r, okR := right.Resolve(s)
	return Pair{Left: l, Right: r, OK: okL && okR}
}

// PriceThreshold reports whether the condition is a single comparison of
// the price with a constant, and returns the constant. Such a condition can
// only change its truth when the price moves across the constant, which the
// stream uses to skip it on ticks that do not. Every registered operator
// compares the two sides with a fixed threshold, so this holds for all.
func (c *Condition) PriceThreshold() (float64, bool) {
	if c.Left == nil {
		return 0, false
	}
	_, lp := c.Left.(Price)
	_, rp := c.Right.(Price)
	lc, lk := c.Left.(Const)
	rc, rk := c.Right.(Const)
	switch {
	case lp && rk:
		return float64(rc), true
	case rp && lk:
		return float64(lc), true
	}
	return 0, false
}

// Operands calls fn for every operand in the tree.
func (c *Condition) Operands(fn func(Operand)) {
	for _, child := range c.All {
		child.Operands(fn)
	}
	for _, child := range c.Any {
		child.Operands(fn)
	}
	if c.Left != nil {
		fn(c.Left)
		fn(c.Right)
	}
}
