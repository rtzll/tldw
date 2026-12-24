package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/rtzll/tldw/internal/tldw"
)

type Usage struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type CacheStats struct {
	Audio       Usage `json:"audio"`
	Transcripts Usage `json:"transcripts"`
	Text        Usage `json:"text"`
	Metadata    Usage `json:"metadata"`
	Total       Usage `json:"total"`
}

func (u *Usage) add(size int64) {
	u.Files++
	u.Bytes += size
}

// Only count regular files in the exact namespaces used by the adapters.
// The two directories can coincide, so each pass owns distinct suffixes.
func (s *File) CacheStats(ctx context.Context, audioDir string) (CacheStats, error) {
	var stats CacheStats
	count := func(usage *Usage, size int64) {
		usage.add(size)
		stats.Total.add(size)
	}
	err := scanCache(ctx, audioDir, []string{".mp3"}, func(_ string, info os.FileInfo) error {
		count(&stats.Audio, info.Size())
		return nil
	})
	if err != nil {
		return stats, err
	}
	suffixes := []string{captionsSuffix, paidSuffix, hexSuffix, ".transcript.json", ".meta.json", ".txt"}
	err = scanCache(ctx, s.dir, suffixes, func(_ string, info os.FileInfo) error {
		switch {
		case strings.HasSuffix(info.Name(), ".meta.json"):
			count(&stats.Metadata, info.Size())
		case strings.HasSuffix(info.Name(), ".txt"):
			count(&stats.Text, info.Size())
		default:
			count(&stats.Transcripts, info.Size())
		}
		return nil
	})
	return stats, err
}

func scanCache(ctx context.Context, dir string, suffixes []string, visit func(string, os.FileInfo) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !file.Type().IsRegular() {
			continue
		}
		id := cacheFileID(file.Name(), suffixes)
		if id == "" {
			continue
		}
		info, err := file.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			if err := visit(id, info); err != nil {
				return err
			}
		}
	}
	return nil
}

func cacheFileID(name string, suffixes []string) string {
	for _, suffix := range suffixes {
		if id, match := strings.CutSuffix(name, suffix); match && tldw.IsValidVideoCacheKey(id) {
			return id
		}
	}
	return ""
}

// AudioCache coordinates readers across CLI and MCP processes, even when
// their transcript directories differ. Keep lock inodes across prunes.
type AudioCache struct{ Dir string }

func (c AudioCache) lock(id string) *flock.Flock {
	return flock.New(filepath.Join(c.Dir, id+".mp3.lock"))
}

func (c AudioCache) Hold(ctx context.Context, id string) (io.Closer, error) {
	if !tldw.IsValidVideoCacheKey(id) {
		return nil, fmt.Errorf("invalid audio cache key")
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return nil, err
	}
	lock := c.lock(id)
	if _, err := lock.TryRLockContext(ctx, 50*time.Millisecond); err != nil {
		return nil, err
	}
	return lock, nil
}

type PruneResult struct {
	Preview bool      `json:"preview"`
	Before  time.Time `json:"before"`
	Names   []string  `json:"names"`
	Skipped int       `json:"skipped"`
	Usage
}

func (c AudioCache) Prune(ctx context.Context, before time.Time, apply bool) (PruneResult, error) {
	result := PruneResult{Preview: !apply, Before: before, Names: []string{}}
	err := scanCache(ctx, c.Dir, []string{".mp3"}, func(id string, info os.FileInfo) error {
		if !info.ModTime().Before(before) {
			return nil
		}
		if apply {
			removed, err := c.removeAudio(id, info)
			if err != nil {
				return err
			}
			if !removed {
				result.Skipped++
				return nil
			}
		}
		result.Names = append(result.Names, info.Name())
		result.add(info.Size())
		return nil
	})
	return result, err
}

func (c AudioCache) removeAudio(id string, scanned os.FileInfo) (removed bool, err error) {
	lock := c.lock(id)
	locked, err := lock.TryLock()
	if err != nil || !locked {
		return false, err
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	path := filepath.Join(c.Dir, scanned.Name())
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !current.Mode().IsRegular() || !os.SameFile(scanned, current) ||
		!current.ModTime().Equal(scanned.ModTime()) || current.Size() != scanned.Size() {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}
