package tldw

import (
	"context"
	"fmt"
	"time"

	"github.com/rtzll/tldw/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func (app *VideoLibrary) transcribeHexVideo(ctx context.Context, ref ContentRef) (*Transcript, error) {
	if !app.HexEnabled() {
		return nil, fmt.Errorf("transcription backend Hex is disabled")
	}
	release, err := app.retainAudio(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer release()
	audioFile, err := runHexStage(ctx, app.hexDownloads, app.config.TranscriptionTimeout, "hex.audio.prepare", func(stageCtx context.Context) (string, error) {
		return app.video.DownloadAudio(stageCtx, ref)
	})
	if err != nil {
		return nil, fmt.Errorf("downloading audio for Hex: %w", err)
	}
	text, err := runHexStage(ctx, app.hexInference, app.config.TranscriptionTimeout, "hex.transcribe", func(stageCtx context.Context) (string, error) {
		return app.hex.Transcribe(stageCtx, audioFile)
	})
	if err != nil {
		return nil, fmt.Errorf("transcribing audio with Hex: %w", err)
	}
	transcript, err := NewHexTranscript("", text)
	if err != nil {
		return nil, err
	}
	return app.saveAcquiredTranscript(ctx, ref, transcript), nil
}

// Queue wait consumes the job's lifetime. Each stage gets its own processing budget.
func runHexStage(ctx context.Context, slots chan struct{}, timeout time.Duration, name string, work func(context.Context) (string, error)) (result string, err error) {
	_, wait := telemetry.Start(ctx, name+".wait", trace.WithAttributes(
		attribute.Int("tldw.hex.slots.in_use", len(slots)),
		attribute.Int("tldw.hex.slots.limit", cap(slots)),
	))
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		EndOperation(wait, ctx.Err())
		return result, ctx.Err()
	}
	EndOperation(wait, ctx.Err())
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	ctx, span := telemetry.Start(ctx, name, trace.WithAttributes(
		attribute.Int64("tldw.hex.stage.timeout_ms", timeout.Milliseconds()),
	))
	defer func() { EndOperation(span, err) }()
	return work(ctx)
}
