package alert

import (
	"hash/maphash"
	"sort"
	"sync"
)

// indexParts is how many independently locked parts the user index has, so
// the committer adding alerts and many users polling rarely share a lock.
const indexParts = 64

// ref points at one alert in the log: 16 bytes per alert in memory.
type ref struct {
	nanos int64  // detection time, unix nanoseconds
	seq   uint64 // log key
}

func (a ref) before(b ref) bool {
	return a.nanos < b.nanos || (a.nanos == b.nanos && a.seq < b.seq)
}

// userIndex holds each user's alert refs sorted by detection time, then
// sequence: the order GET /alerts returns them in.
type userIndex struct {
	seed  maphash.Seed
	parts [indexParts]indexPart
}

type indexPart struct {
	mu    sync.RWMutex
	users map[string][]ref
	n     int
}

func newUserIndex() *userIndex {
	ix := &userIndex{seed: maphash.MakeSeed()}
	for i := range ix.parts {
		ix.parts[i].users = map[string][]ref{}
	}
	return ix
}

func (ix *userIndex) part(userID string) *indexPart {
	return &ix.parts[maphash.String(ix.seed, userID)%indexParts]
}

// add inserts r in order. Alerts are detected in nearly increasing time, so
// the insert point is almost always the end.
func (ix *userIndex) add(userID string, r ref) {
	p := ix.part(userID)
	p.mu.Lock()
	defer p.mu.Unlock()
	refs := p.users[userID]
	i := len(refs)
	for i > 0 && r.before(refs[i-1]) {
		i--
	}
	refs = append(refs, ref{})
	copy(refs[i+1:], refs[i:])
	refs[i] = r
	p.users[userID] = refs
	p.n++
}

// since returns up to limit of userID's refs detected at or after nanos.
func (ix *userIndex) since(userID string, nanos int64, limit int) []ref {
	p := ix.part(userID)
	p.mu.RLock()
	defer p.mu.RUnlock()
	refs := p.users[userID]
	i := sort.Search(len(refs), func(i int) bool { return refs[i].nanos >= nanos })
	end := min(len(refs), i+limit)
	return append([]ref(nil), refs[i:end]...)
}

func (ix *userIndex) count() int {
	n := 0
	for i := range ix.parts {
		p := &ix.parts[i]
		p.mu.RLock()
		n += p.n
		p.mu.RUnlock()
	}
	return n
}
