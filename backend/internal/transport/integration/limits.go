package integration

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	maxDenialsPerMinute        = 30
	maxRequestsPerKeyPerMinute = 60
	maxTrackedKeys             = 1024
)

// Each router has one fixed minute window. Only authenticated IDs enter the map.
// Unknown credentials share one counter and never consume a valid key's quota.
type requestLimits struct {
	mu      sync.Mutex
	reset   time.Time
	denials int
	byID    map[uuid.UUID]int
}

func (l *requestLimits) allow(id uuid.UUID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if !now.Before(l.reset) {
		l.reset = now.Add(time.Minute)
		l.denials = 0
		l.byID = make(map[uuid.UUID]int)
	}
	if id == uuid.Nil {
		if l.denials >= maxDenialsPerMinute {
			return false
		}
		l.denials++
		return true
	}
	count := l.byID[id]
	if count >= maxRequestsPerKeyPerMinute || (count == 0 && len(l.byID) >= maxTrackedKeys) {
		return false
	}
	l.byID[id]++
	return true
}
