package stats

import (
	"sync"
	"sync/atomic"

	"github.com/orca-zhang/ecache"
)

const stripeCount = 64

type statsStripe struct {
	counts [7]uint64
	_      [8]byte // pad to 64 bytes (1 cache line) to eliminate cross-core false sharing
}

type stripedPool struct {
	stripes [stripeCount]statsStripe
}

var (
	pools sync.Map // pool string -> *stripedPool
	m     sync.Map // pool string -> *StatsNode (refreshed on Stats())
)

type StatsNode struct {
	// don't reorder them or add field between them
	Evicted, Updated, Added, GetMiss, GetHit, DelMiss, DelHit uint64
}

// HitRate returns the cache hit ratio in [0.0, 1.0].
func (s *StatsNode) HitRate() float64 {
	if s.GetHit == 0 && s.GetMiss == 0 {
		return 0.0
	}
	return float64(s.GetHit) / float64(s.GetHit+s.GetMiss)
}

func stripeIdx(key string) uint64 {
	n := len(key)
	if n == 0 {
		return 0
	}
	h := uint64(key[0]) ^ (uint64(key[n-1]) << 8) ^ (uint64(key[n>>1]) << 16) ^ (uint64(n) << 24)
	return (h * 0x9e3779b97f4a7c15) >> 58
}

// Bind attaches striped atomic metrics to ecache instances.
// `pool` classifies instances that store the same logical category.
func Bind(pool string, caches ...*ecache.Cache) error {
	m.LoadOrStore(pool, &StatsNode{})
	v, _ := pools.LoadOrStore(pool, &stripedPool{})
	sp := v.(*stripedPool)
	for _, c := range caches {
		c.Inspect(func(action int, key string, _ *interface{}, _ []byte, status int) {
			slot := status + action*2 - 1
			if uint(slot) < 7 {
				atomic.AddUint64(&sp.stripes[stripeIdx(key)].counts[slot], 1)
			}
		})
	}
	return nil
}

// Stats aggregates all per-stripe counters into immutable *StatsNode snapshots.
//
// `k` is category (string), `v` is `*stats.StatsNode`:
//
//	stats.Stats().Range(func(k, v interface{}) bool {
//	    fmt.Println("stats:", k, v)
//	    return true
//	})
func Stats() *sync.Map {
	pools.Range(func(k, v interface{}) bool {
		sp := v.(*stripedPool)
		var agg StatsNode
		for i := range sp.stripes {
			agg.Evicted += atomic.LoadUint64(&sp.stripes[i].counts[0])
			agg.Updated += atomic.LoadUint64(&sp.stripes[i].counts[1])
			agg.Added += atomic.LoadUint64(&sp.stripes[i].counts[2])
			agg.GetMiss += atomic.LoadUint64(&sp.stripes[i].counts[3])
			agg.GetHit += atomic.LoadUint64(&sp.stripes[i].counts[4])
			agg.DelMiss += atomic.LoadUint64(&sp.stripes[i].counts[5])
			agg.DelHit += atomic.LoadUint64(&sp.stripes[i].counts[6])
		}
		m.Store(k, &agg)
		return true
	})
	return &m
}
