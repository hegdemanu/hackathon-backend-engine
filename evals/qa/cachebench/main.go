// Synthetic baseline for G-SYMBOLS: the same footprint and per-tick work as the
// engine's loadtest (50 rules per symbol, ~1.2 KB per rule), in two layouts.
// scattered: each rule is its own heap object, allocated user by user, so a
// symbol's rules are spread over the heap (the engine's *ruleRef layout).
// arena: a symbol's rules are one contiguous slice of compact records; the
// same bytes per rule are kept alive as ballast so the heap is the same size.
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"runtime"
	"time"
)

const rulesPerSymbol = 50
const ruleBytes = 1190

type rule struct {
	threshold float64
	active    bool
	pad       [ruleBytes - 16]byte
}

type compact struct {
	threshold float64
	active    bool
}

func main() {
	symbols := flag.Int("symbols", 2000, "")
	ticks := flag.Int("ticks", 4_000_000, "")
	layout := flag.String("layout", "scattered", "scattered | arena")
	flag.Parse()
	n := *symbols * rulesPerSymbol
	rng := rand.New(rand.NewSource(1))
	var scattered [][]*rule
	var arena [][]compact
	var ballast [][]byte
	if *layout == "scattered" {
		scattered = make([][]*rule, *symbols)
		for i := 0; i < n; i++ { // users create rules in turn: one symbol's rules interleave with all others
			s := rng.Intn(*symbols)
			scattered[s] = append(scattered[s], &rule{threshold: rng.Float64()})
		}
	} else {
		arena = make([][]compact, *symbols)
		for i := 0; i < n; i++ {
			s := rng.Intn(*symbols)
			arena[s] = append(arena[s], compact{threshold: rng.Float64()})
			b := make([]byte, ruleBytes-16)
			b[0] = 1
			ballast = append(ballast, b)
		}
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	fired := 0
	start := time.Now()
	for t := 0; t < *ticks; t++ {
		s := rng.Intn(*symbols)
		p := rng.Float64()
		if scattered != nil {
			for _, r := range scattered[s] {
				ok := p > r.threshold
				if ok && !r.active {
					fired++
				}
				r.active = ok
			}
		} else {
			rs := arena[s]
			for i := range rs {
				ok := p > rs[i].threshold
				if ok && !rs[i].active {
					fired++
				}
				rs[i].active = ok
			}
		}
	}
	el := time.Since(start)
	runtime.KeepAlive(ballast)
	fmt.Printf("%s symbols=%d heap=%dMiB ns/tick=%.0f ticks/s=%.0f fired=%d ballast=%d\n", *layout, *symbols,
		ms.HeapAlloc>>20, float64(el.Nanoseconds())/float64(*ticks), float64(*ticks)/el.Seconds(), fired, len(ballast))
}
