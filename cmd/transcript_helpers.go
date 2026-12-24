package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
	"github.com/rtzll/tldw/internal/tldw"
)

func requestedTranscriptFormat(cmd *cobra.Command) tldw.TranscriptRenderFormat {
	includeTimestamps, _ := cmd.Flags().GetBool("timestamps")
	if includeTimestamps {
		return tldw.TranscriptRenderFormatTimestamps
	}

	return tldw.TranscriptRenderFormatPlain
}

// fetchTranscript retrieves a transcript with the requested fallback and format.
func fetchTranscript(cmd *cobra.Command, config *internal.Config, parsed tldw.ContentRef) (string, error) {
	format := requestedTranscriptFormat(cmd)
	timestamps := format == tldw.TranscriptRenderFormatTimestamps
	allowPaidTranscription, _ := cmd.Flags().GetBool("allow-paid-transcription")
	policy := fallbackRequest(config, allowPaidTranscription)
	if timestamps {
		policy = tldw.TimestampedCaptions
	}
	app, err := newVideoLibrary(config, cmd.ErrOrStderr(), mediaBackends{
		openAI: policy == tldw.CaptionsThenPaid, hex: policy == tldw.CaptionsThenHex,
	})
	if err != nil {
		return "", fmt.Errorf("building application: %w", err)
	}
	transcript, err := app.Transcript(cmd.Context(), parsed, policy)
	if err != nil {
		if errors.Is(err, tldw.ErrCaptionsUnavailable) {
			if timestamps {
				return "", fmt.Errorf("%w. For plain-text transcription, omit --timestamps and use --transcription-backend=hex or --allow-paid-transcription", err)
			}
			return "", fmt.Errorf("%w. Use --transcription-backend=hex or --allow-paid-transcription", err)
		}
		if allowPaidTranscription && errors.Is(err, tldw.ErrTranscriptTimestampsUnavailable) {
			return "", fmt.Errorf("%w. paid transcription produces plain text", err)
		}
		return "", err
	}
	return transcript.Render(format)
}
