package cmd

import (
	"fmt"
	"io"
	"log"
	"time"

	"github.com/rtzll/tldw/internal"
	hexadapter "github.com/rtzll/tldw/internal/hex"
	openaiadapter "github.com/rtzll/tldw/internal/openai"
	"github.com/rtzll/tldw/internal/process"
	"github.com/rtzll/tldw/internal/store"
	"github.com/rtzll/tldw/internal/tldw"
	ytdlpadapter "github.com/rtzll/tldw/internal/ytdlp"
)

func videoDependencies(config *internal.Config, diagnostic io.Writer) tldw.Dependencies {
	video := ytdlpadapter.New(config.TranscriptsDir, config.CacheDir, config.Verbose, config.Quiet)
	deps := tldw.Dependencies{Video: video, Store: store.NewFile(config.TranscriptsDir)}
	if config.Verbose && !config.Quiet {
		deps.Log = log.New(diagnostic, "", 0)
		video.SetLogSink(deps.Log)
	}
	return deps
}

// Backends select adapters to construct. The transcript request controls consent.
type mediaBackends struct {
	openAI bool
	hex    bool
}

func newVideoLibrary(config *internal.Config, diagnostic io.Writer, backends mediaBackends) (*tldw.VideoLibrary, error) {
	deps := videoDependencies(config, diagnostic)
	var settings tldw.Config
	if backends.openAI || backends.hex {
		settings.TranscriptionTimeout = config.TranscriptionTimeout
		if err := backends.configure(&deps, config, 0); err != nil {
			return nil, err
		}
	}
	return tldw.NewVideoLibrary(settings, deps)
}

func newEngine(config *internal.Config, diagnostic io.Writer) (*tldw.Engine, error) {
	deps := videoDependencies(config, diagnostic)
	backends := mediaBackends{openAI: true, hex: config.TranscriptionBackend == "hex"}
	if err := backends.configure(&deps, config, config.SummaryTimeout); err != nil {
		return nil, err
	}
	deps.Prompts = internal.NewPromptManager(config.ConfigDir, config.Prompt)
	return tldw.NewEngine(tldw.Config{TranscriptionTimeout: config.TranscriptionTimeout}, deps)
}

func (backends mediaBackends) configure(deps *tldw.Dependencies, config *internal.Config, summaryTimeout time.Duration) error {
	deps.HoldAudio = store.AudioCache{Dir: config.CacheDir}.Hold
	if backends.hex {
		deps.Hex = hexadapter.New(&process.CommandRunner{Interrupt: true})
	}
	if !backends.openAI {
		return nil
	}
	audio := openaiadapter.NewAudio(&process.CommandRunner{}, config.TempDir)
	ai, err := openaiadapter.NewAIWithKey(config.OpenAIAPIKey, audio, openaiadapter.Config{
		Model: config.TLDRModel, TranscriptionUploadLimit: internal.TranscriptionUploadLimit, Timeout: summaryTimeout,
		Verbose: config.Verbose, Quiet: config.Quiet,
	})
	if err != nil {
		return fmt.Errorf("configuring OpenAI adapter: %w", err)
	}
	if deps.Log != nil {
		ai.SetLogSink(deps.Log)
	}
	deps.AI = ai
	return nil
}
