package cmd

import (
	"fmt"
	"io"
	"log"

	"github.com/rtzll/tldw/internal"
	hexadapter "github.com/rtzll/tldw/internal/hex"
	openaiadapter "github.com/rtzll/tldw/internal/openai"
	"github.com/rtzll/tldw/internal/process"
	"github.com/rtzll/tldw/internal/store"
	"github.com/rtzll/tldw/internal/tldw"
	ytdlpadapter "github.com/rtzll/tldw/internal/ytdlp"
)

func newEngine(config *internal.Config, diagnostic io.Writer) (*tldw.Engine, error) {
	runner := &process.CommandRunner{}
	audio := openaiadapter.NewAudio(runner, config.TempDir)
	video := ytdlpadapter.New(config.TranscriptsDir, config.CacheDir, config.Verbose, config.Quiet)
	ai, err := openaiadapter.NewAIWithKey(config.OpenAIAPIKey, audio, openaiadapter.Config{
		Model: config.TLDRModel, TranscriptionUploadLimit: internal.TranscriptionUploadLimit, Timeout: config.SummaryTimeout,
		Verbose: config.Verbose, Quiet: config.Quiet,
	})
	if err != nil {
		return nil, fmt.Errorf("configuring OpenAI adapter: %w", err)
	}
	var sink tldw.LogSink
	if config.Verbose && !config.Quiet {
		sink = log.New(diagnostic, "", 0)
		video.SetLogSink(sink)
		ai.SetLogSink(sink)
	}
	var hex tldw.AudioTranscriber
	if config.TranscriptionBackend == "hex" {
		hex = hexadapter.New(&process.CommandRunner{Interrupt: true})
	}
	return tldw.NewEngine(
		tldw.Config{
			TranscriptionTimeout: config.TranscriptionTimeout,
		},
		tldw.Dependencies{
			Video:     video,
			Store:     store.NewFile(config.TranscriptsDir),
			HoldAudio: store.AudioCache{Dir: config.CacheDir}.Hold,
			AI:        ai,
			Hex:       hex,
			Prompts:   internal.NewPromptManager(config.ConfigDir, config.Prompt),
			Log:       sink,
		},
	)
}
