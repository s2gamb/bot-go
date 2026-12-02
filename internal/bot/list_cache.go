package bot

import (
	"sync"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

const (
	maxSDPRowCount     = 100
	softSweepBucketCap = 64
)

// CachedTicket holds the minimal ticket summary needed to render a Ticket List inline button.
type CachedTicket struct {
	ID         string
	Subject    string
	StatusName string
}

// TicketBucket holds a cached multi-page slice of tickets for a single (user, filter, bucketPage).
type TicketBucket struct {
	Items          []CachedTicket
	BucketRowCount int
	HasMoreRows    bool
	ExpiresAt      time.Time
}

type filterBuckets map[int]*TicketBucket

// TicketListCache stores short-lived, per-technician, per-filter ticket buckets in memory.
type TicketListCache struct {
	mu    sync.Mutex
	users map[int64]map[sdp.FilterKind]filterBuckets
	now   func() time.Time
}

// NewTicketListCache creates an empty TicketListCache.
func NewTicketListCache() *TicketListCache {
	return &TicketListCache{
		users: make(map[int64]map[sdp.FilterKind]filterBuckets),
		now:   time.Now,
	}
}

// EffectiveBucketPages computes the safe number of UI pages per SDP bucket and the total
// row_count to request from SDP, clamping to SDP's 100-row API ceiling while remaining
// an exact multiple of perPage. When ttl <= 0 or configuredBucketPages <= 1, returns (1, perPage).
func EffectiveBucketPages(perPage, configuredBucketPages int, ttl time.Duration) (pagesPerBucket, bucketRowCount int) {
	if perPage < 1 {
		perPage = 8
	}
	if ttl <= 0 || configuredBucketPages <= 1 {
		return 1, perPage
	}
	maxPages := max(1, maxSDPRowCount/perPage)
	pages := min(configuredBucketPages, maxPages)
	if pages < 1 {
		pages = 1
	}
	return pages, pages * perPage
}

// ToCachedTickets converts SDP request structs into slim CachedTicket summaries.
func ToCachedTickets(reqs []sdpapi.DefaultRequest) []CachedTicket {
	if len(reqs) == 0 {
		return nil
	}
	out := make([]CachedTicket, len(reqs))
	for i, req := range reqs {
		var statusName string
		if req.Status != nil {
			statusName = req.Status.Name
		}
		out[i] = CachedTicket{
			ID:         req.ID,
			Subject:    req.Subject,
			StatusName: statusName,
		}
	}
	return out
}

// SliceBucketPage extracts a single UI page from a bucket and reports whether
// subsequent UI pages exist either within this bucket or in further SDP buckets.
func SliceBucketPage(bucket *TicketBucket, slot, perPage int) ([]CachedTicket, bool) {
	if bucket == nil || perPage < 1 || slot < 0 {
		return nil, false
	}
	start := slot * perPage
	end := start + perPage
	total := len(bucket.Items)
	if start >= total {
		return nil, bucket.HasMoreRows
	}
	clampedEnd := min(end, total)
	cp := make([]CachedTicket, clampedEnd-start)
	copy(cp, bucket.Items[start:clampedEnd])
	hasMore := (end < total) || bucket.HasMoreRows
	return cp, hasMore
}

// Get returns a defensive copy of the cached bucket for (userID, filter, bucketPage) if it exists,
// matches bucketRowCount, and has not expired. Expired entries are removed on access.
func (c *TicketListCache) Get(userID int64, filter sdp.FilterKind, bucketPage, bucketRowCount int) (*TicketBucket, bool) {
	if c == nil || bucketPage < 1 || bucketRowCount < 1 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	byFilter, ok := c.users[userID]
	if !ok {
		return nil, false
	}
	buckets, ok := byFilter[filter]
	if !ok {
		return nil, false
	}
	b, ok := buckets[bucketPage]
	if !ok || b == nil {
		return nil, false
	}
	now := c.now()
	if !b.ExpiresAt.IsZero() && now.After(b.ExpiresAt) {
		delete(buckets, bucketPage)
		if len(buckets) == 0 {
			delete(byFilter, filter)
		}
		if len(byFilter) == 0 {
			delete(c.users, userID)
		}
		return nil, false
	}
	if b.BucketRowCount != bucketRowCount {
		return nil, false
	}

	itemsCopy := make([]CachedTicket, len(b.Items))
	copy(itemsCopy, b.Items)
	return &TicketBucket{
		Items:          itemsCopy,
		BucketRowCount: b.BucketRowCount,
		HasMoreRows:    b.HasMoreRows,
		ExpiresAt:      b.ExpiresAt,
	}, true
}

// Put stores a bucket for (userID, filter, bucketPage) with a fixed TTL from now.
func (c *TicketListCache) Put(userID int64, filter sdp.FilterKind, bucketPage int, bucket TicketBucket, ttl time.Duration) {
	if c == nil || bucketPage < 1 || ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if c.totalBucketsLocked() >= softSweepBucketCap {
		c.sweepExpiredLocked(now)
	}

	byFilter, ok := c.users[userID]
	if !ok {
		byFilter = make(map[sdp.FilterKind]filterBuckets)
		c.users[userID] = byFilter
	}
	buckets, ok := byFilter[filter]
	if !ok {
		buckets = make(filterBuckets)
		byFilter[filter] = buckets
	}

	itemsCopy := make([]CachedTicket, len(bucket.Items))
	copy(itemsCopy, bucket.Items)
	buckets[bucketPage] = &TicketBucket{
		Items:          itemsCopy,
		BucketRowCount: bucket.BucketRowCount,
		HasMoreRows:    bucket.HasMoreRows,
		ExpiresAt:      now.Add(ttl),
	}
}

// ClearFilter removes all cached buckets for a single (userID, filter).
func (c *TicketListCache) ClearFilter(userID int64, filter sdp.FilterKind) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	byFilter, ok := c.users[userID]
	if !ok {
		return
	}
	delete(byFilter, filter)
	if len(byFilter) == 0 {
		delete(c.users, userID)
	}
}

// ClearUser removes all cached filter buckets for userID.
func (c *TicketListCache) ClearUser(userID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.users, userID)
}

func (c *TicketListCache) totalBucketsLocked() int {
	total := 0
	for _, byFilter := range c.users {
		for _, buckets := range byFilter {
			total += len(buckets)
		}
	}
	return total
}

func (c *TicketListCache) sweepExpiredLocked(now time.Time) {
	for uid, byFilter := range c.users {
		for f, buckets := range byFilter {
			for bp, b := range buckets {
				if b == nil || (!b.ExpiresAt.IsZero() && now.After(b.ExpiresAt)) {
					delete(buckets, bp)
				}
			}
			if len(buckets) == 0 {
				delete(byFilter, f)
			}
		}
		if len(byFilter) == 0 {
			delete(c.users, uid)
		}
	}
}
