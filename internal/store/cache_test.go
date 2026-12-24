package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCachedMetadataOmitsUnknownTimes(t *testing.T) {
	data, err := json.Marshal(cachedMetadata{CachedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["first_seen_at"] != nil || fields["updated_at"] != nil || fields["cached_at"] == nil {
		t.Fatalf("unexpected cached timestamps: %s", data)
	}
}

func TestCacheUsageAndPrune(t *testing.T) {
	dir := t.TempDir()
	cache := AudioCache{Dir: dir}
	cutoff := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	const old = "dQw4w9WgXcQ.mp3"
	names := []string{old, "x.123.mp3", "x.123.paid.transcript.json", "x.123.hex.transcript.json",
		"x.123.captions.transcript.json", "x.123.transcript.json", "x.123.txt", "x.123.meta.json",
		"x.123.lock", "x.123.mp3.part", "other.mp3", "mcp.log"}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		mtime := cutoff.Add(-time.Hour)
		if name == "x.123.mp3" {
			mtime = cutoff
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "x.42.mp3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other.mp3"), filepath.Join(dir, "x.99.mp3")); err != nil {
		t.Fatal(err)
	}
	stats, err := NewFile(dir).CacheStats(t.Context(), dir)
	if err != nil || stats != (CacheStats{Audio: Usage{2, 8}, Transcripts: Usage{4, 16},
		Metadata: Usage{1, 4}, Text: Usage{1, 4}, Total: Usage{8, 32}}) {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	preview, err := cache.Prune(t.Context(), cutoff, false)
	if err != nil || !preview.Preview || preview.Files != 1 || preview.Bytes != 4 || preview.Names[0] != old {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(names)+2 {
		t.Fatalf("preview changed directory: %v, %v", entries, err)
	}
	reader, err := cache.Hold(t.Context(), "dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	busy, err := cache.Prune(t.Context(), cutoff, true)
	if err != nil || busy.Skipped != 1 || busy.Files != 0 {
		t.Fatalf("active reader: %+v, %v", busy, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := cache.Prune(t.Context(), cutoff, true)
	if err != nil || result.Preview || result.Usage != preview.Usage || result.Names[0] != old {
		t.Fatalf("prune=%+v err=%v", result, err)
	}
	for _, entry := range entries {
		_, err := os.Lstat(filepath.Join(dir, entry.Name()))
		if entry.Name() == old && !errors.Is(err, os.ErrNotExist) || entry.Name() != old && err != nil {
			t.Fatalf("unexpected state for %s: %v", entry.Name(), err)
		}
	}
}

func TestCachePrunePreservesReplacementAndHonorsCancellation(t *testing.T) {
	cache := AudioCache{Dir: t.TempDir()}
	path := filepath.Join(cache.Dir, "x.123.mp3")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := cache.removeAudio("x.123", info); err != nil || removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cache.Prune(ctx, time.Now(), true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func BenchmarkCacheStats(b *testing.B) {
	dir := b.TempDir()
	for i := range 250 {
		for _, suffix := range []string{".mp3", ".captions.transcript.json", ".meta.json", ".lock"} {
			name := fmt.Sprintf("x.%d%s", i+1, suffix)
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				b.Fatal(err)
			}
		}
	}
	s := NewFile(dir)
	b.ReportAllocs()
	for b.Loop() {
		if stats, err := s.CacheStats(b.Context(), dir); err != nil || stats.Total.Files != 750 {
			b.Fatalf("stats=%+v err=%v", stats, err)
		}
	}
}
