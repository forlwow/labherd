package cli

import (
	"maps"
	"sync"
)

// Keep bounded, private hints for one Runner instance. No manifest or file
// contents are persisted on the development machine or sent to the Controller.
type digestCache struct {
	mu      sync.Mutex
	entries map[string]assetDigest
}

type assetDigest struct {
	Version string `json:"version"`
	Content string `json:"content"`
}

func (c *digestCache) snapshot() map[string]assetDigest {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.entries)
}

func (c *digestCache) remember(entries map[string]assetDigest) {
	if c == nil || len(entries) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]assetDigest)
	}
	for k, v := range entries {
		if len(k) != 64 || len(v.Version) != 64 || len(v.Content) != 64 {
			continue
		}
		if _, exists := c.entries[k]; !exists && len(c.entries) >= 512 {
			for old := range c.entries {
				delete(c.entries, old)
				break
			}
		}
		c.entries[k] = v
	}
}
