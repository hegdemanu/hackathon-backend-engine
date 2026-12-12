// Control for G-SYMBOLS' alert path: the same number of writes per commit into a
// bbolt tree of 1x or 4x the keys, with keys either spread at random over the tree
// (like alerts keyed by user and state keyed by rule id) or appended in order.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

func main() {
	keys := flag.Int("keys", 100_000, "keys already in the tree")
	batch := flag.Int("batch", 64, "writes per commit")
	commits := flag.Int("commits", 2000, "")
	nosync := flag.Bool("nosync", false, "")
	mode := flag.String("mode", "random", "random | append")
	flag.Parse()
	dir, _ := os.MkdirTemp("", "boltbench")
	defer os.RemoveAll(dir)
	db, err := bolt.Open(filepath.Join(dir, "b.db"), 0o600, nil)
	if err != nil {
		panic(err)
	}
	db.NoSync = *nosync
	rng := rand.New(rand.NewSource(1))
	key := func(i uint64) []byte { return binary.BigEndian.AppendUint64(nil, i) }
	val := make([]byte, 200)
	_ = db.Update(func(tx *bolt.Tx) error {
		b, _ := tx.CreateBucketIfNotExists([]byte("k"))
		for i := 0; i < *keys; i++ {
			_ = b.Put(key(uint64(i)<<20), val)
		}
		return nil
	})
	next := uint64(*keys) << 20
	start := time.Now()
	for c := 0; c < *commits; c++ {
		_ = db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte("k"))
			for i := 0; i < *batch; i++ {
				var k uint64
				if *mode == "random" {
					k = uint64(rng.Intn(*keys))<<20 | uint64(rng.Intn(1<<20))
				} else {
					next++
					k = next
				}
				_ = b.Put(key(k), val)
			}
			return nil
		})
	}
	el := time.Since(start)
	fmt.Printf("%s keys=%d batch=%d: %.1f µs per write\n", *mode, *keys, *batch, float64(el.Microseconds())/float64(*commits**batch))
}
