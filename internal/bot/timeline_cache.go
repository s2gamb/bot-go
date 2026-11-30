package bot

import (
	"sync"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
)

const (
	defaultTimelineCacheTTL   = 60 * time.Second
	timelineCacheSweepEvery   = 30 * time.Second
)

type timelineCacheKey struct {
	userID   int64
	ticketID string
}

type cachedTimeline struct {
	result    *sdp.TimelineListResult
	expiresAt time.Time
}

// TimelineCache stores short-lived, per-technician, per-ticket merged timeline results in memory
// so paginating notes & conversations avoids re-fetching both SDP endpoints on every page turn.
type TimelineCache struct {
	mu        sync.Mutex
	entries   map[timelineCacheKey]cachedTimeline
	ttl       time.Duration
	now       func() time.Time
	lastSweep time.Time
}

// NewTimelineCache creates a TimelineCache with the given fixed TTL (defaults to 60s if <= 0).
func NewTimelineCache(ttl time.Duration) *TimelineCache {
	if ttl <= 0 {
		ttl = defaultTimelineCacheTTL
	}
	return &TimelineCache{
		entries: make(map[timelineCacheKey]cachedTimeline),
		ttl:     ttl,
		now:     time.Now,
	}
}

// Get returns a cached TimelineListResult for (userID, ticketID) if present and unexpired.
func (c *TimelineCache) Get(userID int64, ticketID string) (*sdp.TimelineListResult, bool) {
	if c == nil || ticketID == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.maybeSweepLocked(now)

	key := timelineCacheKey{userID: userID, ticketID: ticketID}
	item, ok := c.entries[key]
	if !ok || item.result == nil {
		return nil, false
	}
	if !now.Before(item.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return cloneTimelineResult(item.result), true
}

// Put stores result for (userID, ticketID) with a fixed TTL from now.
func (c *TimelineCache) Put(userID int64, ticketID string, result *sdp.TimelineListResult) {
	if c == nil || ticketID == "" || result == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.maybeSweepLocked(now)

	c.entries[timelineCacheKey{userID: userID, ticketID: ticketID}] = cachedTimeline{
		result:    cloneTimelineResult(result),
		expiresAt: now.Add(c.ttl),
	}
}

// ClearTicket invalidates the cached timeline for a specific (userID, ticketID).
func (c *TimelineCache) ClearTicket(userID int64, ticketID string) {
	if c == nil || ticketID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, timelineCacheKey{userID: userID, ticketID: ticketID})
}

// ClearUser invalidates all cached timelines belonging to userID (e.g. on /logout or auth error).
func (c *TimelineCache) ClearUser(userID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.userID == userID {
			delete(c.entries, k)
		}
	}
}

func (c *TimelineCache) maybeSweepLocked(now time.Time) {
	if !c.lastSweep.IsZero() && now.Sub(c.lastSweep) < timelineCacheSweepEvery {
		return
	}
	for k, item := range c.entries {
		if !now.Before(item.expiresAt) {
			delete(c.entries, k)
		}
	}
	c.lastSweep = now
}

func cloneTimelineResult(res *sdp.TimelineListResult) *sdp.TimelineListResult {
	if res == nil {
		return nil
	}
	cp := make([]sdp.TimelineEntry, len(res.Entries))
	copy(cp, res.Entries)
	return &sdp.TimelineListResult{
		Entries: cp,
		Capped:  res.Capped,
	}
}
