// Package store opens the engine's embedded database.
package store

import (
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Open opens the database at path and creates the given buckets.
func Open(path string, buckets ...string) (*bolt.DB, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// Batches let concurrent writers share one fsync.
	db.MaxBatchDelay = 2 * time.Millisecond
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range buckets {
			if _, err := tx.CreateBucketIfNotExists([]byte(b)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create buckets: %w", err)
	}
	return db, nil
}

// Pinger checks that a database answers, for readiness probes.
type Pinger struct{ DB *bolt.DB }

// Ping runs an empty read transaction; it fails once the database is closed.
func (p Pinger) Ping() error {
	return p.DB.View(func(*bolt.Tx) error { return nil })
}
