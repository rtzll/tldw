package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
	"github.com/rtzll/tldw/internal/tldw"
)

func addTranscriptionFlags(cmd *cobra.Command) {
	addFallbackFlags(cmd)
	cmd.Flags().Bool("timestamps", false, "Include timestamps in transcript output when caption timing data is available")
}

func addFallbackFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("allow-paid-transcription", false, "Use paid OpenAI transcription if captions are unavailable")
	addTranscriptionBackendFlag(cmd)
}

func addTranscriptionBackendFlag(cmd *cobra.Command) {
	cmd.Flags().String("transcription-backend", "", "Fallback when captions are unavailable (hex or off)")
}

func applyTranscriptionBackendFlag(cmd *cobra.Command, config *internal.Config) error {
	if cmd.Flags().Changed("transcription-backend") {
		config.TranscriptionBackend, _ = cmd.Flags().GetString("transcription-backend")
	}
	return validateTranscriptionBackend(config.TranscriptionBackend)
}

func validateTranscriptionBackend(backend string) error {
	switch backend {
	case "", "hex", "off":
		return nil
	default:
		return usageError{fmt.Errorf("unknown transcription backend %q (choose hex or off)", backend)}
	}
}

func fallbackRequest(config *internal.Config, allowPaid bool) tldw.TranscriptRequest {
	if allowPaid {
		return tldw.CaptionsThenPaid
	}
	if config.TranscriptionBackend == "hex" {
		return tldw.CaptionsThenHex
	}
	return tldw.CaptionsOnly
}

func addOpenAIFlags(cmd *cobra.Command) {
	cmd.Flags().StringP("model", "m", "", "OpenAI model for summaries (default: "+internal.DefaultTLDRModel+")")
	cmd.Flags().StringP("prompt", "p", "", "Custom prompt (string or file path)")
}

func handlePromptFlag(cmd *cobra.Command, config *internal.Config) error {
	promptFlag := cmd.Flags().Lookup("prompt")
	if promptFlag == nil || !promptFlag.Changed {
		return nil
	}

	prompt, err := cmd.Flags().GetString("prompt")
	if err != nil {
		return fmt.Errorf("failed to get prompt flag: %w", err)
	}
	if prompt != "" {
		config.Prompt = prompt
	}
	return nil
}

func applyOutputFlags(cmd *cobra.Command, config *internal.Config) error {
	verbose, err := cmd.Flags().GetBool("verbose")
	if err != nil {
		return fmt.Errorf("failed to get verbose flag: %w", err)
	}
	quiet, err := cmd.Flags().GetBool("quiet")
	if err != nil {
		return fmt.Errorf("failed to get quiet flag: %w", err)
	}
	config.Verbose = verbose && !quiet
	config.Quiet = quiet
	return nil
}

func validateOpenAIRequirements(cmd *cobra.Command, config *internal.Config) error {
	if err := internal.ValidateOpenAIAPIKey(config.OpenAIAPIKey); err != nil {
		return err
	}

	modelFlag, err := cmd.Flags().GetString("model")
	if err != nil {
		return fmt.Errorf("failed to get model flag: %w", err)
	}
	if modelFlag != "" {
		if err := internal.ValidateModel(modelFlag); err != nil {
			return usageError{err}
		}
		config.TLDRModel = modelFlag
		return nil
	}
	if err := internal.ValidateModel(config.TLDRModel); err != nil {
		return fmt.Errorf("invalid model in config: %w", err)
	}
	return nil
}
