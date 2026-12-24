package tldw

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rtzll/tldw/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// EmptyCaptionResponseError marks a retryable download that yielded no bytes.
// Preserve the subprocess cause without putting its raw output in the tool result.
type EmptyCaptionResponseError struct{ Cause error }

func (*EmptyCaptionResponseError) Error() string {
	return "the caption source returned an empty response"
}
func (*EmptyCaptionResponseError) Is(target error) bool { return target == ErrDownloadFailed }
func (e *EmptyCaptionResponseError) Unwrap() error      { return e.Cause }

// Only a completed caption lookup may offer paid fallback. A failed metadata
// refresh, canceled wait or rate limit never produces this outcome.
type paidFallbackError struct{ cause error }

func (e *paidFallbackError) Error() string { return e.cause.Error() }
func (e *paidFallbackError) Unwrap() error { return e.cause }

// CanOfferPaidTranscription identifies confirmed absence from a completed
// plain-text caption request. Operational failures cannot trigger a prompt.
func CanOfferPaidTranscription(err error) bool {
	_, eligible := errors.AsType[*paidFallbackError](err)
	return eligible
}

type fetchCaptionsFunc func(context.Context, ContentRef, *VideoMetadata, int) (*Transcript, error)
type refreshMetadataFunc func(context.Context, ContentRef) (*VideoMetadata, error)

type captionLookup struct {
	ref      ContentRef
	fetch    fetchCaptionsFunc
	attempts int
}

// readCaptions owns recovery for one caption lookup, including its retry waits.
func readCaptions(ctx context.Context, ref ContentRef, metadata *VideoMetadata, timed bool, fetch fetchCaptionsFunc, refresh refreshMetadataFunc) (*Transcript, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !metadata.HasCaptions {
		return nil, missingCaptions(ref, metadata.Duration, timed)
	}

	lookup := captionLookup{ref: ref, fetch: fetch}
	transcript, err := lookup.attempt(ctx, metadata)
	switch {
	case terminalTranscriptError(err):
		return nil, err
	case errors.Is(err, ErrCaptionsUnavailable):
		trace.SpanFromContext(ctx).AddEvent("captions.refresh_tracks")
		fresh, refreshErr := refresh(ctx, ref)
		if refreshErr != nil {
			return nil, fmt.Errorf("refreshing caption availability: %w", refreshErr)
		}
		if fresh.HasCaptions {
			transcript, err = lookup.attempt(ctx, excludingMissingTrack(fresh, err))
		} else {
			transcript, err = nil, ErrCaptionsUnavailable
		}
	case errors.Is(err, ErrDownloadFailed):
		transcript, err = lookup.retryDownload(ctx, metadata, err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return lookup.result(transcript, err, timed)
}

func missingCaptions(ref ContentRef, duration float64, timed bool) error {
	err := fmt.Errorf("%w for %s", ErrCaptionsUnavailable, ref.URL())
	if duration > 0 {
		err = fmt.Errorf("%w (duration %s)", err, time.Duration(duration)*time.Second)
	}
	if timed {
		return fmt.Errorf("%w: %w", ErrTranscriptTimestampsUnavailable, err)
	}
	return &paidFallbackError{err}
}

func (l *captionLookup) attempt(ctx context.Context, metadata *VideoMetadata) (*Transcript, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.attempts++
	ctx, span := telemetry.Start(ctx, "captions.acquire", trace.WithAttributes(attribute.Int("tldw.attempt", l.attempts)))
	defer telemetry.EndSpan(span)
	transcript, err := l.fetch(ctx, l.ref, metadata, l.attempts)
	RecordOperationError(span, err)
	return transcript, err
}

func (l *captionLookup) retryDownload(ctx context.Context, metadata *VideoMetadata, first error) (*Transcript, error) {
	retry := func(delay time.Duration) (*Transcript, error) {
		trace.SpanFromContext(ctx).AddEvent("captions.retry_download", trace.WithAttributes(
			attribute.Int("tldw.attempt", l.attempts+1), attribute.Int64("tldw.retry.delay_ms", delay.Milliseconds())))
		if err := sleepWithContext(ctx, delay); err != nil {
			return nil, err
		}
		return l.attempt(ctx, metadata)
	}
	transcript, err := retry(time.Second)
	_, firstEmpty := errors.AsType[*EmptyCaptionResponseError](first)
	_, secondEmpty := errors.AsType[*EmptyCaptionResponseError](err)
	if !l.ref.IsX() && firstEmpty && secondEmpty && !terminalTranscriptError(err) {
		return retry(10 * time.Second)
	}
	return transcript, err
}

func (l *captionLookup) result(transcript *Transcript, err error, timed bool) (*Transcript, error) {
	if terminalTranscriptError(err) {
		return nil, err
	}
	if _, ok := errors.AsType[*EmptyCaptionResponseError](err); ok {
		return nil, fmt.Errorf("caption download failed after %d attempts: %w. Try again later", l.attempts, err)
	}
	if err != nil || transcript == nil {
		if err == nil {
			err = fmt.Errorf("no transcript available for %s", l.ref.CacheKey())
		}
		err = fmt.Errorf("fetching captions: %w", err)
		if !timed && errors.Is(err, ErrCaptionsUnavailable) {
			return nil, &paidFallbackError{err}
		}
		return nil, err
	}
	if transcript.Source() != TranscriptSourceCaptions {
		return nil, fmt.Errorf("caption adapter returned unverified transcript")
	}
	if timed && !transcript.HasTimestamps() {
		return nil, ErrTranscriptTimestampsUnavailable
	}
	return transcript, nil
}

func excludingMissingTrack(metadata *VideoMetadata, err error) *VideoMetadata {
	missing, ok := errors.AsType[*CaptionTrackUnavailableError](err)
	if !ok {
		return metadata
	}
	// The exclusion is local to this retry. Other requests can reuse the
	// original metadata, including a track that later becomes available.
	filtered := *metadata
	filtered.CaptionTracks = nil
	for _, track := range metadata.CaptionTracks {
		if track.Language != missing.Track.Language || track.Automatic != missing.Track.Automatic {
			filtered.CaptionTracks = append(filtered.CaptionTracks, track)
		}
	}
	return &filtered
}
