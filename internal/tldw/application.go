package tldw

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

type Config struct {
	TranscriptionTimeout time.Duration
}

type PromptBuilder interface {
	CreatePrompt(transcript string, metadata *VideoMetadata) (string, error)
}

// Dependencies supplies video access and storage. Summaries also require AI and Prompts.
type Dependencies struct {
	Video     VideoAdapter
	Store     VideoStore
	AI        AIAdapter
	Hex       AudioTranscriber
	Prompts   PromptBuilder
	Log       LogSink
	HoldAudio func(context.Context, string) (io.Closer, error)
}

// Engine adds summaries to the shared video library.
type Engine struct {
	*VideoLibrary
	promptManager PromptBuilder
}

// VideoLibrary handles metadata and transcripts. Audio backends are optional.
type VideoLibrary struct {
	video          VideoAdapter
	store          VideoStore
	ai             AIAdapter
	hex            AudioTranscriber
	config         Config
	log            LogSink
	metadataCache  metadataLRU
	transcriptWork workGates
	hexWork        workGates
	metadataWork   workGates
	hexDownloads   chan struct{}
	hexInference   chan struct{}
	holdAudio      func(context.Context, string) (io.Closer, error)
}

// NewEngine initializes a library with summary support.
func NewEngine(config Config, dependencies Dependencies) (*Engine, error) {
	if dependencies.AI == nil {
		return nil, fmt.Errorf("AI adapter is required")
	}
	if dependencies.Prompts == nil {
		return nil, fmt.Errorf("prompt builder is required")
	}
	library, err := NewVideoLibrary(config, dependencies)
	if err != nil {
		return nil, err
	}
	return &Engine{VideoLibrary: library, promptManager: dependencies.Prompts}, nil
}

// NewVideoLibrary needs only a video adapter and a store for metadata and captions.
func NewVideoLibrary(config Config, dependencies Dependencies) (*VideoLibrary, error) {
	if dependencies.Video == nil {
		return nil, fmt.Errorf("video adapter is required")
	}
	if dependencies.Store == nil {
		return nil, fmt.Errorf("video store is required")
	}
	if config.TranscriptionTimeout < 0 {
		return nil, fmt.Errorf("transcription timeout must not be negative")
	}
	log := dependencies.Log
	if log == nil {
		log = DiscardLog{}
	}
	app := &VideoLibrary{
		video:     dependencies.Video,
		store:     dependencies.Store,
		ai:        dependencies.AI,
		hex:       dependencies.Hex,
		config:    config,
		log:       log,
		holdAudio: dependencies.HoldAudio,
	}
	if app.HexEnabled() {
		app.hexDownloads = make(chan struct{}, 2)
		app.hexInference = make(chan struct{}, 1)
	}
	return app, nil
}

func (app *VideoLibrary) HexEnabled() bool { return app.hex != nil }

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
func (app *VideoLibrary) MetadataFor(ctx context.Context, ref ContentRef) (*VideoMetadata, error) {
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
	// Reserve the text and room for each heading, duration and separator.
	size := len(playlistTitle) + 12
	for _, video := range videos {
		size += len(video.Title) + len(video.Channel) + len(video.Description) + len(video.Transcript) + 96
	}
	sb.Grow(size)
	fmt.Fprintf(&sb, "Playlist: %s\n\n", playlistTitle)

	for i, video := range videos {
		if i > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		fmt.Fprintf(&sb, "Video %d of %d: %s\nDuration: %d:%02d | Channel: %s\n",
			i+1, len(videos), video.Title, int(video.Duration/60), int(video.Duration)%60, video.Channel)
		if video.Description != "" {
			sb.WriteString("Description: ")
			sb.WriteString(video.Description)
			sb.WriteByte('\n')
		}
		sb.WriteString(video.Transcript)
	}

	return sb.String()
}

// RefreshMetadata bypasses both metadata caches for an explicit fresh lookup.
func (app *VideoLibrary) RefreshMetadata(ctx context.Context, ref ContentRef) (*VideoMetadata, error) {
	if !validVideoRef(ref) {
		return nil, fmt.Errorf("metadata requires a valid video reference")
	}
	return withVideoWork(ctx, &app.metadataWork, ref.CacheKey(), func() (*VideoMetadata, error) {
		return app.fetchMetadata(ctx, ref)
	})
}
