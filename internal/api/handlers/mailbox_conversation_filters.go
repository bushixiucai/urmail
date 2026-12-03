package handlers

import (
	"sync"
	"time"
)

// ConversationFilters caches immutable IMAP SEARCH results for one revision.
// A mailbox STATUS check precedes each lookup, including bulk previews.
type ConversationFilters struct {
	mu      sync.Mutex
	entries map[string]cachedMatches
	size    int
}
type cachedMatches struct {
	uids    []int64
	expires time.Time
}

func (c *ConversationFilters) lookup(key string) ([]int64, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	return entry.uids, ok && entry.expires.After(time.Now())
}
func (c *ConversationFilters) put(key string, uids []int64) {
	const maxUIDs = 1_000_000
	const maxScopes = 128
	if c == nil || len(uids) > maxUIDs {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]cachedMatches)
	}
	now := time.Now()
	for id, entry := range c.entries {
		if !entry.expires.After(now) || id == key {
			c.size -= len(entry.uids)
			delete(c.entries, id)
		}
	}
	for c.size+len(uids) > maxUIDs || len(c.entries) >= maxScopes {
		oldest := ""
		for id, entry := range c.entries {
			if oldest == "" || entry.expires.Before(c.entries[oldest].expires) {
				oldest = id
			}
		}
		c.size -= len(c.entries[oldest].uids)
		delete(c.entries, oldest)
	}
	c.entries[key] = cachedMatches{uids, now.Add(2 * time.Minute)}
	c.size += len(uids)
}
