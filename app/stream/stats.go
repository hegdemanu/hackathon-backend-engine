package stream

import (
	"sync/atomic"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
)

// cacheLine is the CPU cache line size on amd64 and arm64.
const cacheLine = 64

// shardCounter is padded to a cache line so shard workers counting ticks on
// neighbouring counters never contend for the same line.
type shardCounter struct {
	n atomic.Uint64
	_ [cacheLine - 8]byte
}

// ShardStats reports each shard worker's processed ticks and queue depth.
// It is read at scrape time and implements obs.StreamSource.
func (s *Service) ShardStats() []obs.ShardStat {
	out := make([]obs.ShardStat, len(s.shards))
	for i, ch := range s.shards {
		out[i] = obs.ShardStat{Ticks: s.shardTicks[i].n.Load(), Queued: len(ch)}
	}
	return out
}

// LastTick is when the last live tick processed by a shard worker arrived,
// or the zero time before the first.
func (s *Service) LastTick() time.Time {
	n := s.lastTick.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}
