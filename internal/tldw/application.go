package tldw

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type Config struct {
	TranscriptionTimeout time.Duration
}

type PromptBuilder interface {
	CreatePrompt(transcript string, metadata *VideoMetadata) (string, error)
}

// Dependencies contains the collaborators required by every Engine instance.
type Dependencies struct {
	Video   VideoAdapter
	Store   VideoStore
	AI      AIAdapter
	Hex     AudioTranscriber
	Prompts PromptBuilder
	Log     LogSink
}

// Engine is the application's deep module and owns workflow policy.
type Engine struct {
	video          VideoAdapter
	store          VideoStore
	ai             AIAdapter
	hex            AudioTranscriber
	promptManager  PromptBuilder
	config         Config
	log            LogSink
	metadataCache  map[string]*VideoMetadata
	metadataMu     sync.RWMutex
	transcriptWork workGates
	hexWork        workGates
	metadataWork   workGates
	hexDownloads   chan struct{}
	hexInference   chan struct{}
}

// NewEngine initializes a fully usable application module.
func NewEngine(config Config, dependencies Dependencies) (*Engine, error) {
	if dependencies.Video == nil {
		return nil, fmt.Errorf("video adapter is required")
	}
	if dependencies.Store == nil {
		return nil, fmt.Errorf("video store is required")
	}
	if dependencies.AI == nil {
		return nil, fmt.Errorf("AI adapter is required")
	}
	if dependencies.Prompts == nil {
		return nil, fmt.Errorf("prompt builder is required")
	}
	if config.TranscriptionTimeout < 0 {
		return nil, fmt.Errorf("transcription timeout must not be negative")
	}
	log := dependencies.Log
	if log == nil {
		log = discardLogSink{}
	}
	app := &Engine{
		video:         dependencies.Video,
		store:         dependencies.Store,
		ai:            dependencies.AI,
		hex:           dependencies.Hex,
		promptManager: dependencies.Prompts,
		config:        config,
		log:           log,
		metadataCache: make(map[string]*VideoMetadata),
	}
	if app.HexEnabled() {
		app.hexDownloads = make(chan struct{}, 2)
		app.hexInference = make(chan struct{}, 1)
	}
	return app, nil
}

func (app *Engine) HexEnabled() bool { return app.hex != nil }

// Cache entries are immutable once published. Each caller owns its returned value.
func (app *Engine) getCachedMetadata(id string) (*VideoMetadata, bool) {
	app.metadataMu.RLock()
	metadata, ok := app.metadataCache[id]
	app.metadataMu.RUnlock()
	if !ok {
		return nil, false
	}
	return metadata.clone(), true
}

func (app *Engine) setCachedMetadata(id string, metadata *VideoMetadata) {
	snapshot := metadata.clone()
	app.metadataMu.Lock()
	defer app.metadataMu.Unlock()
	app.metadataCache[id] = snapshot
}

const negativeMetadataTTL = 15 * time.Minute

func metadataNeedsRefresh(metadata *VideoMetadata, recheckAbsence bool, now time.Time) bool {
	if !metadata.HasCaptions && (recheckAbsence || metadata.CheckedAt.IsZero() || now.Sub(metadata.CheckedAt) >= negativeMetadataTTL) {
		return true
	}
	if strings.TrimSpace(metadata.Channel) == "" {
		return true
	}
	return metadata.HasCaptions && len(metadata.CaptionLanguages) == 0
}

// MetadataFor resolves metadata for an already validated video reference.
func (app *Engine) MetadataFor(ctx context.Context, ref ContentRef) (*VideoMetadata, error) {
	if !validVideoRef(ref) {
		return nil, fmt.Errorf("metadata requires a valid video reference")
	}
	return app.resolveMetadata(ctx, ref)
}

// VideoTranscript holds a video's metadata and transcript
type VideoTranscript struct {
	Title       string
	Channel     string
	Duration    float64
	Description string
	Transcript  string
}

// buildPlaylistTranscript creates a structured transcript from all videos
func (app *Engine) buildPlaylistTranscript(playlistTitle string, videos []VideoTranscript) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "Playlist: %s\n\n", playlistTitle)

	for i, video := range videos {
		// Format duration as minutes:seconds
		minutes := int(video.Duration / 60)
		seconds := int(video.Duration) % 60
		duration := fmt.Sprintf("%d:%02d", minutes, seconds)

		fmt.Fprintf(&sb, "Video %d of %d: %s\n", i+1, len(videos), video.Title)
		fmt.Fprintf(&sb, "Duration: %s | Channel: %s\n", duration, video.Channel)
		if video.Description != "" {
			fmt.Fprintf(&sb, "Description: %s\n", video.Description)
		}
		sb.WriteString(video.Transcript)

		// Add separator between videos (except for the last one)
		if i < len(videos)-1 {
			sb.WriteString("\n\n---\n\n")
		}
	}

	return sb.String()
}

// RefreshMetadata bypasses both metadata caches for an explicit fresh lookup.
func (app *Engine) RefreshMetadata(ctx context.Context, ref ContentRef) (*VideoMetadata, error) {
	if !validVideoRef(ref) {
		return nil, fmt.Errorf("metadata requires a valid video reference")
	}
	return withVideoWork(ctx, &app.metadataWork, ref.CacheKey(), func() (*VideoMetadata, error) {
		return app.fetchMetadata(ctx, ref)
	})
}
