package dist

import (
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orca-zhang/ecache"
)

const topic = "orca-zhang/ecache"

// RedisCli interface used by the `dist` component.
type RedisCli interface {
	// OK reports whether the redis client is ready.
	OK() bool
	// Pub publishes a payload to channel.
	Pub(channel, payload string) error
	// Sub subscribes to channel; callback invalidates local caches.
	Sub(channel string, callback func(payload string)) error
}

type cliBox struct {
	cli RedisCli
}

var (
	redisCliVal atomic.Value // stores cliBox
	initMu      sync.Mutex
	initGen     uint64
	bindMu      sync.Mutex
	m           sync.Map // pool string -> []*ecache.Cache (copy-on-write)
)

func loadCli() RedisCli {
	if v := redisCliVal.Load(); v != nil {
		return v.(cliBox).cli
	}
	return nil
}

func delAll(pool, key string) {
	if v, ok := m.Load(pool); ok {
		for _, c := range v.([]*ecache.Cache) {
			c.Del(key)
		}
	}
}

// Init configures the `dist` component with a Redis client.
func Init(r RedisCli) {
	initMu.Lock()
	if loadCli() == r {
		initMu.Unlock()
		return
	}
	redisCliVal.Store(cliBox{cli: r})
	gen := atomic.AddUint64(&initGen, 1)
	initMu.Unlock()

	if r == nil {
		return
	}

	go func() {
		defer func() {
			if err := recover(); err != nil {
				log.Println(err)
				debug.PrintStack()
			}
		}()

		for atomic.LoadUint64(&initGen) == gen {
			for !r.OK() {
				if atomic.LoadUint64(&initGen) != gen {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := r.Sub(topic, func(payload string) {
				if idx := strings.IndexByte(payload, ':'); idx >= 0 {
					delAll(payload[:idx], payload[idx+1:])
				}
			}); err != nil && atomic.LoadUint64(&initGen) == gen {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()
}

// Bind enables distributed invalidation for caches in `pool`.
func Bind(pool string, caches ...*ecache.Cache) error {
	bindMu.Lock()
	defer bindMu.Unlock()
	var old []*ecache.Cache
	if v, ok := m.Load(pool); ok {
		old = v.([]*ecache.Cache)
	}
	next := make([]*ecache.Cache, len(old)+len(caches))
	copy(next, old)
	copy(next[len(old):], caches)
	m.Store(pool, next)
	return nil
}

// OnDel deletes `key` in `pool` across all nodes, falling back to local deletion on error.
func OnDel(pool, key string) error {
	if r := loadCli(); r != nil && r.Pub(topic, pool+":"+key) == nil {
		return nil
	}
	delAll(pool, key)
	return nil
}
