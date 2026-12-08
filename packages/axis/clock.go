package axis

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// DomainClock supplies timestamps for orchestration and deterministic replay.
type DomainClock interface{ Now() time.Time }

type SystemDomainClock struct{}

func (SystemDomainClock) Now() time.Time { return time.Now() }

type VirtualClock struct {
	mu  sync.RWMutex
	now time.Time
}

func NewVirtualClock(start time.Time) *VirtualClock { return &VirtualClock{now: start} }

func (c *VirtualClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *VirtualClock) Advance(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

// RuntimeMonotonicClock returns elapsed time in the current boot's time base.
// A process-relative time.Since origin would invalidate persisted deadlines on restart.
type RuntimeMonotonicClock interface{ BootElapsed() (time.Duration, error) }

type SystemRuntimeMonotonicClock struct{}

func (SystemRuntimeMonotonicClock) BootElapsed() (time.Duration, error) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("missing Linux boot uptime")
	}
	return time.ParseDuration(fields[0] + "s")
}
