package tldw

import (
	"container/list"
	"sync"
)

// Eviction only drops a memory snapshot. The next lookup can reload from disk.
const maxMetadataEntries = 256

type metadataLRU struct {
	mu     sync.Mutex
	byID   map[string]*list.Element
	recent list.List
}

type metadataSnapshot struct {
	id   string
	data *VideoMetadata
}

func (c *metadataLRU) get(id string) (*VideoMetadata, bool) {
	c.mu.Lock()
	entry := c.byID[id]
	if entry == nil {
		c.mu.Unlock()
		return nil, false
	}
	c.recent.MoveToFront(entry)
	data := entry.Value.(metadataSnapshot).data
	c.mu.Unlock()
	// Published data is immutable; readers can clone it outside the lock.
	return data.clone(), true
}

func (c *metadataLRU) put(id string, data *VideoMetadata) {
	snapshot := metadataSnapshot{id, data.clone()}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = make(map[string]*list.Element)
	}
	if entry := c.byID[id]; entry != nil {
		entry.Value = snapshot
		c.recent.MoveToFront(entry)
		return
	}
	if c.recent.Len() == maxMetadataEntries {
		old := c.recent.Remove(c.recent.Back()).(metadataSnapshot)
		delete(c.byID, old.id)
	}
	c.byID[id] = c.recent.PushFront(snapshot)
}
