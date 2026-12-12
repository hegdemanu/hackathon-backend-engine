package stream

import (
	"log/slog"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	bolt "go.etcd.io/bbolt"
)

// Group commit bounds.
const (
	commitQueue    = 4096 // writes waiting for the committer; a full queue slows the shard workers
	maxCommitBatch = 1024 // writes saved in one transaction
)

// write is one unit of work for the committer.
type write struct {
	apply    func(*bolt.Tx) error
	received time.Time    // live tick arrival, for the latency metric; zero for other writes
	done     chan<- error // optional: receives the commit result
	failed   func()       // optional: undoes in memory what the write failed to save
}

// committer is the single writer of the stream's state. bbolt allows one
// write transaction at a time and each costs an fsync, so shard workers do
// not write themselves: they queue their writes and go on to the next tick.
// The committer saves everything queued in one transaction, so a burst
// shares one fsync and the shards never wait on the disk or on each other.
//
// Exactly-once still holds: an alert and the rule state that caused it are
// one write, so they are saved together or not at all. A crash can lose the
// last queued writes, and then the rule is inactive on restart and fires on
// the next tick that meets it. Writes are saved in queue order, which keeps
// a symbol's snapshot from getting ahead of its rule state on disk.
type committer struct {
	db      *bolt.DB
	queue   chan write
	observe func(time.Duration)
}

func newCommitter(db *bolt.DB) *committer {
	return &committer{db: db, queue: make(chan write, commitQueue)}
}

// enqueue hands w to the committer, waiting while the queue is full.
func (c *committer) enqueue(w write) { c.queue <- w }

// save queues apply and waits until it is committed.
func (c *committer) save(apply func(*bolt.Tx) error) error {
	done := make(chan error, 1)
	c.enqueue(write{apply: apply, done: done})
	return <-done
}

// run commits queued writes until close is called and the queue is empty.
func (c *committer) run() {
	batch := make([]write, 0, maxCommitBatch)
	for w := range c.queue {
		batch = c.drain(append(batch, w))
		c.commit(batch)
		batch = batch[:0]
	}
}

// close ends run once everything queued is saved. Nothing may be queued
// after it.
func (c *committer) close() { close(c.queue) }

// drain adds the writes already queued, without waiting for more.
func (c *committer) drain(batch []write) []write {
	for len(batch) < maxCommitBatch {
		select {
		case w, ok := <-c.queue:
			if !ok {
				return batch
			}
			batch = append(batch, w)
		default:
			return batch
		}
	}
	return batch
}

// commit saves batch in one transaction. If it fails, each write is retried
// alone so one bad write cannot drop the others.
func (c *committer) commit(batch []write) {
	err := c.db.Update(func(tx *bolt.Tx) error {
		for _, w := range batch {
			if err := w.apply(tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		c.finish(batch, nil)
		return
	}
	for _, w := range batch {
		err := c.db.Update(w.apply)
		if err != nil {
			obs.StoreErrors.WithLabelValues(obs.OpPersistTick).Inc()
			slog.Error("save stream state", "err", err)
			if w.failed != nil {
				w.failed()
			}
		}
		c.finish([]write{w}, err)
	}
}

func (c *committer) finish(batch []write, err error) {
	now := time.Now()
	for _, w := range batch {
		if w.done != nil {
			w.done <- err
		}
		if c.observe != nil && !w.received.IsZero() {
			c.observe(now.Sub(w.received))
		}
	}
}
