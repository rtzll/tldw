package tldw

import (
	"strconv"
	"sync"
	"testing"
)

func TestMetadataLRUEvictsLeastRecentlyUsed(t *testing.T) {
	var cache metadataLRU
	for i := range maxMetadataEntries {
		cache.put(strconv.Itoa(i), &VideoMetadata{Title: "original"})
	}
	cache.get("0")
	cache.put("1", &VideoMetadata{Title: "updated"})
	cache.put("extra", &VideoMetadata{})
	if _, ok := cache.get("2"); ok {
		t.Fatal("least recently used entry retained")
	}
	for id, title := range map[string]string{"0": "original", "1": "updated", "extra": ""} {
		if got, ok := cache.get(id); !ok || got.Title != title {
			t.Fatalf("entry %s = %+v, want %q", id, got, title)
		}
	}
}

func TestMetadataLRUConcurrentEviction(t *testing.T) {
	var cache metadataLRU
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			for i := range 3 * maxMetadataEntries {
				id := strconv.Itoa(i)
				cache.put(id, &VideoMetadata{Tags: []string{id}})
				if got, ok := cache.get(id); ok {
					if got.Tags[0] != id {
						t.Errorf("entry %s = %v", id, got.Tags)
					}
					got.Tags[0] = "changed"
				}
			}
		})
	}
	workers.Wait()
	if len(cache.byID) != maxMetadataEntries || cache.recent.Len() != maxMetadataEntries {
		t.Fatalf("map=%d list=%d", len(cache.byID), cache.recent.Len())
	}
}
