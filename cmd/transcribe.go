package cmd

import (
	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal/tldw"
)

// transcribeCmd represents the transcribe command
var transcribeCmd = &cobra.Command{
	Use:   "transcribe <video-id-or-url>",
	Short: "Get a transcript from a YouTube video or single-video X post",
	Example: `  # Get transcript from YouTube captions
  tldw transcribe "https://www.youtube.com/watch?v=tAP1eZYEuKA"
  tldw transcribe tAP1eZYEuKA

  # Save transcript to file
  tldw transcribe tAP1eZYEuKA -o transcript.txt

  # Include timestamps when caption timing data is available
  tldw transcribe tAP1eZYEuKA --timestamps

  # Use paid OpenAI transcription if captions are unavailable
  tldw transcribe tAP1eZYEuKA --allow-paid-transcription`,
	Args: arguments(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		config, err := readMediaConfig(cmd)
		if err != nil {
			return err
		}

		ref, err := tldw.ParseVideoRef(args[0])
		if err != nil {
			return usageError{err}
		}
		return exportResult(cmd, func() ([]byte, error) {
			transcript, err := fetchTranscript(cmd, config, ref)
			return []byte(transcript), err
		})
	},
}

func init() {
	addTranscriptionFlags(transcribeCmd)
	addOutputFlags(transcribeCmd)
	rootCmd.AddCommand(transcribeCmd)
}
