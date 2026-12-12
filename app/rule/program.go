package rule

import "math"

// Program is a condition compiled for one symbol's tick loop. The tree form
// chases a pointer per node and hashes an operand key per lookup, which at
// millions of rules makes evaluation bound by cache misses. A program is one
// contiguous slice in preorder whose operands are indexes into the symbol's
// value slice, so deciding a rule reads two slices and hashes nothing.
//
// A program decides the same truth as Condition.Evaluate on the same values.
// It does not record operand values; the caller asks the tree for those on
// the rare tick that fires.
type Program []instr

// Values is a symbol's operand values by slot. Unknown is NaN.
type Values []float64

// Unknown marks a slot that has no value on this tick.
var Unknown = math.NaN()

type instrKind uint8

const (
	instrAll instrKind = iota
	instrAny
	instrCompare
)

type instr struct {
	kind        instrKind
	size        int32    // instructions in this subtree, itself included
	op          Operator // instrCompare only
	left, right operandRef
}

// operandRef is a constant or a slot in Values.
type operandRef struct {
	slot  int32 // noSlot for a constant
	value float64
}

const noSlot = -1

func (o operandRef) resolve(v Values) (float64, bool) {
	if o.slot == noSlot {
		return o.value, true
	}
	x := v[o.slot]
	return x, !math.IsNaN(x)
}

// Compile turns c into a program. slot returns the index in Values of an
// operand key; Compile calls it once per non-constant operand. buf is reused
// for the program when it has room, so a caller can keep a small program in
// the same allocation as the object that owns it.
func (c *Condition) Compile(slot func(key string) int, buf Program) Program {
	p := buf[:0]
	c.compile(&p, slot)
	return p
}

// InlineInstrs is how many instructions fit the buffer callers keep inline:
// a comparison, or all/any of up to three comparisons, the common shapes.
const InlineInstrs = 4

// InlineProgram is a buffer for Compile that lives inside its owner.
type InlineProgram [InlineInstrs]instr

func (c *Condition) compile(p *Program, slot func(string) int) {
	at := len(*p)
	switch {
	case c.All != nil || c.Any != nil:
		kind, children := instrAll, c.All
		if c.Any != nil {
			kind, children = instrAny, c.Any
		}
		*p = append(*p, instr{kind: kind})
		for _, child := range children {
			child.compile(p, slot)
		}
	default:
		*p = append(*p, instr{kind: instrCompare, op: c.opFn, left: ref(c.Left, slot), right: ref(c.Right, slot)})
	}
	(*p)[at].size = int32(len(*p) - at)
}

func ref(op Operand, slot func(string) int) operandRef {
	if c, ok := op.(Const); ok {
		return operandRef{slot: noSlot, value: float64(c)}
	}
	return operandRef{slot: int32(slot(op.Key()))}
}

// Eval decides the program on cur, using prev for crossings. prev is nil
// before the symbol's first tick: there is no previous value, so nothing
// crosses.
func (p Program) Eval(cur, prev Values) bool {
	return p.eval(0, cur, prev)
}

func (p Program) eval(i int, cur, prev Values) bool {
	in := &p[i]
	switch in.kind {
	case instrAll, instrAny:
		want := in.kind == instrAny // the answer that decides the node early
		end := i + int(in.size)
		for j := i + 1; j < end; j += int(p[j].size) {
			if p.eval(j, cur, prev) == want {
				return want
			}
		}
		return !want
	}
	var curPair, prevPair Pair
	curPair = pair(in, cur)
	if prev != nil {
		prevPair = pair(in, prev)
	}
	return in.op(curPair, prevPair)
}

func pair(in *instr, v Values) Pair {
	l, okL := in.left.resolve(v)
	r, okR := in.right.resolve(v)
	return Pair{Left: l, Right: r, OK: okL && okR}
}
