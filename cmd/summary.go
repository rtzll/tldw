package cmd

import (
	"fmt"
	"io"

	"github.com/schollz/progressbar/v3"
	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
	"github.com/rtzll/tldw/internal/tldw"
)

type summaryProgress struct {
	bar        *progressbar.ProgressBar
	verbose    bool
	diagnostic io.Writer
}

func newSummaryProgress(config *internal.Config, description string, diagnostic io.Writer) *summaryProgress {
	p := &summaryProgress{diagnostic: diagnostic, verbose: config.Verbose && !config.Quiet}
	if !config.Quiet && !config.Verbose && canAnimate(diagnostic) {
		p.bar = progressbar.NewOptions(-1,
			progressbar.OptionSetDescription(description),
			progressbar.OptionSetWriter(diagnostic),
			progressbar.OptionSpinnerType(11),
			progressbar.OptionSetWidth(30),
			progressbar.OptionClearOnFinish(),
		)
	}
	return p
}

func (p *summaryProgress) update(description string) {
	if p.bar != nil {
		p.bar.Describe(description)
	} else if p.verbose {
		_, _ = fmt.Fprintf(p.diagnostic, "[Status] %s\n", description)
	}
}

func (p *summaryProgress) finish() {
	if p.bar != nil {
		_ = p.bar.Finish()
	}
}

func runSummary(cmd *cobra.Command, engine *tldw.Engine, config *internal.Config, ref tldw.ContentRef, allowPaidTranscription bool) error {
	ctx := cmd.Context()
	nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
	input, diagnostic := cmd.InOrStdin(), cmd.ErrOrStderr()
	interactive := canPrompt(input, diagnostic, nonInteractive)
	confirm := confirmationPrompt(ctx, input, diagnostic, interactive)
	policy := fallbackRequest(config, allowPaidTranscription)
	if ref.IsPlaylist() {
		request := tldw.PlaylistTranscripts(policy)
		if interactive && policy == tldw.CaptionsOnly {
			request = tldw.PlaylistWithConsent(func(video tldw.ContentRef, metadata *tldw.VideoMetadata) (bool, error) {
				return confirm(fmt.Sprintf("Video %s: '%s' has no captions. Use paid OpenAI transcription?", video.ID(), metadata.Title))
			})
		}
		budget, _ := cmd.Flags().GetInt("playlist-token-budget")
		limit, _ := cmd.Flags().GetInt("playlist-max-requests")
		if err := request.SetLimits(budget, limit); err != nil {
			return usageError{err}
		}
		if !config.Quiet {
			request.OnSplit = func(parts int) {
				cmd.PrintErrf("Summarizing %d sections before combining them with OpenAI (limit: %d summary requests total).\n", parts, limit)
			}
		}
		return runPlaylistSummary(cmd, engine, config, ref, request)
	}
	if cmd.Flags().Changed("playlist-token-budget") || cmd.Flags().Changed("playlist-max-requests") {
		return usageError{fmt.Errorf("playlist limits require a playlist URL or ID")}
	}

	summarize := func(policy tldw.TranscriptRequest, description string) (string, error) {
		progress := newSummaryProgress(config, description, diagnostic)
		defer progress.finish()
		progress.update("Generating summary with OpenAI...")
		summary, err := engine.SummarizeVideo(ctx, ref, policy)
		if err != nil {
			return "", err
		}
		progress.update("Rendering summary...")
		return summary.Markdown, nil
	}
	markdown, err := summarize(policy, "Processing video...")
	if policy == tldw.CaptionsOnly && tldw.CanOfferPaidTranscription(err) {
		approved, confirmErr := confirm(fmt.Sprintf("%v. Use paid OpenAI transcription?", err))
		if confirmErr != nil {
			return confirmErr
		}
		if !approved {
			return errConsentDeclined
		}
		markdown, err = summarize(tldw.PaidOnly, "Transcribing with OpenAI...")
	}
	if err != nil {
		return err
	}
	return writeSummary(cmd.OutOrStdout(), markdown)
}

func runPlaylistSummary(cmd *cobra.Command, engine *tldw.Engine, config *internal.Config, ref tldw.ContentRef, request tldw.PlaylistSummaryRequest) error {
	result, err := engine.CreatePlaylistSummary(cmd.Context(), ref, request)
	if (!config.Quiet && err == nil) || len(result.Skipped) > 0 {
		cmd.PrintErrf("Found %d videos in playlist: %s\n\n", result.Total, result.Title)
		cmd.PrintErrf("Successfully processed %d out of %d videos\n", result.Processed, result.Total)
		if len(result.Skipped) > 0 {
			cmd.PrintErrf("Skipped %d videos:\n", len(result.Skipped))
			for _, skipped := range result.Skipped {
				cmd.PrintErrf("  - %s\n", skipped)
			}
		}
	}
	if err != nil {
		if tldw.CanOfferPaidTranscription(err) {
			return errConsentRequired
		}
		if result.Total > 0 && result.Declined == result.Total {
			return errConsentDeclined
		}
		return err
	}
	if err := writeSummary(cmd.OutOrStdout(), result.Markdown); err != nil {
		return err
	}
	if len(result.Skipped) > 0 {
		return errIncomplete
	}
	return nil
}
