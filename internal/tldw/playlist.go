package tldw

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

func (app *Engine) CreatePlaylistSummary(ctx context.Context, ref ContentRef, request PlaylistSummaryRequest) (PlaylistSummaryResult, error) {
	var result PlaylistSummaryResult
	if err := validateTranscriptRequest(request.transcript); err != nil {
		return result, err
	}
	if !ref.IsPlaylist() {
		return result, fmt.Errorf("playlist summary requires a playlist reference")
	}
	playlist, err := app.video.FetchPlaylist(ctx, ref)
	if err != nil {
		return result, fmt.Errorf("extracting playlist videos: %w", err)
	}
	if playlist == nil {
		return result, fmt.Errorf("extracting playlist videos: adapter returned no playlist")
	}
	if len(playlist.Videos) == 0 {
		return result, fmt.Errorf("no videos found in playlist")
	}

	result.Title, result.Total = playlist.Title, len(playlist.Videos)
	videos, err := app.collectPlaylist(ctx, ref.ID(), playlist.Videos, request, &result)
	if err != nil {
		return result, err
	}
	if len(videos) == 0 {
		return result, fmt.Errorf("no video transcripts could be obtained")
	}
	result.Markdown, err = app.summarizePlaylist(ctx, playlist.Title, videos)
	return result, err
}

var errPaidDeclined = errors.New("paid transcription declined")

func (app *Engine) collectPlaylist(ctx context.Context, id string, refs []ContentRef, request PlaylistSummaryRequest, result *PlaylistSummaryResult) ([]VideoTranscript, error) {
	var videos []VideoTranscript
	missing := 0
	for i, ref := range refs {
		item, err := app.playlistItem(ctx, ref, i+1, request)
		if err != nil {
			return nil, err
		}
		if item.skip != nil {
			switch {
			case errors.Is(item.skip, errPaidDeclined):
				result.Declined++
			case CanOfferPaidTranscription(item.skip):
				missing++
			}
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s (%s): %v", ref.ID(), item.video.Title, item.skip))
			continue
		}
		videos = append(videos, item.video)
		result.Processed++
	}
	if request.transcript == CaptionsOnly && request.confirmPaid == nil && missing == len(refs) {
		return nil, &paidFallbackError{fmt.Errorf("%w for every video in playlist %s", ErrCaptionsUnavailable, id)}
	}
	return videos, nil
}

// Item failures are reported alongside successful videos. Cancellation and
// confirmation errors stop traversal, even if earlier items succeeded.
type playlistItem struct {
	video VideoTranscript
	skip  error
}

func (app *Engine) playlistItem(ctx context.Context, ref ContentRef, number int, request PlaylistSummaryRequest) (playlistItem, error) {
	transcript, err := app.Transcript(ctx, ref, request.transcript)
	metadata := app.playlistMetadata(ctx, ref, number, err)
	if ctx.Err() != nil {
		return playlistItem{}, ctx.Err()
	}
	item := playlistItem{video: VideoTranscript{Title: metadata.Title, Channel: metadata.Channel, Duration: metadata.Duration}}
	if request.confirmPaid != nil && CanOfferPaidTranscription(err) {
		approved, confirmErr := request.confirmPaid(ref, metadata)
		if confirmErr != nil {
			return playlistItem{}, confirmErr
		}
		if !approved {
			item.skip = errPaidDeclined
			return item, nil
		}
		transcript, err = app.Transcript(ctx, ref, PaidOnly)
		if ctx.Err() != nil {
			return playlistItem{}, ctx.Err()
		}
	}
	if err != nil {
		item.skip = err
		return item, nil
	}
	item.video.Description = playlistDescription(metadata.Description)
	item.video.Transcript, item.skip = transcript.Render(TranscriptRenderFormatPlain)
	return item, nil
}

func (app *Engine) playlistMetadata(ctx context.Context, ref ContentRef, number int, transcriptErr error) *VideoMetadata {
	var metadata *VideoMetadata
	if transcriptErr == nil {
		metadata, _ = app.resolveMetadata(ctx, ref)
	} else {
		// Avoid repeating a failed network lookup just for the title.
		metadata, _ = app.metadataCache.get(ref.CacheKey())
	}
	if metadata == nil {
		return &VideoMetadata{Title: fmt.Sprintf("Video %d", number), Channel: "Unknown", Description: "Metadata fetch failed"}
	}
	return metadata
}

func playlistDescription(description string) string {
	if len(description) <= 150 {
		return description
	}
	end := 147
	for end > 0 && !utf8.RuneStart(description[end]) {
		end--
	}
	return description[:end] + "..."
}

func (app *Engine) summarizePlaylist(ctx context.Context, title string, videos []VideoTranscript) (string, error) {
	prompt, err := app.promptManager.CreatePrompt(app.buildPlaylistTranscript(title, videos), nil)
	if err != nil {
		return "", fmt.Errorf("creating prompt: %w", err)
	}
	markdown, err := app.ai.Summary(ctx, prompt)
	if err != nil {
		return "", fmt.Errorf("generating playlist summary: %w", err)
	}
	return markdown, nil
}
