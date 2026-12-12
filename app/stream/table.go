package stream

import (
	"hash/fnv"
	"sync"
	"unsafe"
)

// tableParts is how many independently locked parts the symbol table has.
// Ticks for different symbols almost never share a part's lock, so the tick
// path has no lock that every core takes.
const tableParts = 256

// symbolTable maps symbols to their state. It is split into parts by symbol
// hash, each with its own lock on its own cache line.
type symbolTable struct {
	parts [tableParts]tablePart
}

type tablePart struct {
	mu sync.RWMutex
	m  map[string]*symbolState
	_  [cacheLine - unsafe.Sizeof(sync.RWMutex{}) - unsafe.Sizeof(map[string]*symbolState(nil))]byte
}

func newSymbolTable() *symbolTable {
	t := &symbolTable{}
	for i := range t.parts {
		t.parts[i].m = make(map[string]*symbolState)
	}
	return t
}

// symbolHash spreads symbols over table parts and shard workers.
func symbolHash(sym string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(sym))
	return h.Sum32()
}

func (t *symbolTable) part(sym string) *tablePart {
	return &t.parts[symbolHash(sym)%tableParts]
}

// get returns the state of sym, or nil.
func (t *symbolTable) get(sym string) *symbolState {
	p := t.part(sym)
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.m[sym]
}

// getOrCreate returns the state of sym, calling create if there is none.
// It reports whether it created the state.
func (t *symbolTable) getOrCreate(sym string, create func() *symbolState) (*symbolState, bool) {
	if st := t.get(sym); st != nil {
		return st, false
	}
	p := t.part(sym)
	p.mu.Lock()
	defer p.mu.Unlock()
	if st := p.m[sym]; st != nil {
		return st, false
	}
	st := create()
	p.m[sym] = st
	return st, true
}

// update calls fn with the state of sym, or nil, while no other caller can
// add or remove sym. fn returns whether to remove sym.
func (t *symbolTable) update(sym string, fn func(*symbolState) (remove bool)) {
	p := t.part(sym)
	p.mu.Lock()
	defer p.mu.Unlock()
	if fn(p.m[sym]) {
		delete(p.m, sym)
	}
}

// all returns every symbol state at the time of the call.
func (t *symbolTable) all() []*symbolState {
	var out []*symbolState
	for i := range t.parts {
		p := &t.parts[i]
		p.mu.RLock()
		for _, st := range p.m {
			out = append(out, st)
		}
		p.mu.RUnlock()
	}
	return out
}
