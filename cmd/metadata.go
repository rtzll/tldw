package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal/tldw"
)

func newMetadataCommand() *cobra.Command {
	metadataCmd := &cobra.Command{
		Use:   "metadata <video-id-or-url>",
		Short: "Get metadata from a YouTube video or single-video X post",
		Example: `  # Get metadata from YouTube video
  tldw metadata "https://www.youtube.com/watch?v=tAP1eZYEuKA"
  tldw metadata tAP1eZYEuKA

  # Save metadata to file
  tldw metadata tAP1eZYEuKA -o metadata.json

  # Format output as pretty JSON
  tldw metadata tAP1eZYEuKA --pretty`,
		Args: arguments(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			config, err := readMediaConfig(cmd)
			if err != nil {
				return err
			}
			parsed, err := tldw.ParseVideoRef(args[0])
			if err != nil {
				return usageError{err}
			}
			return exportResult(cmd, func() ([]byte, error) {
				app, err := newVideoLibrary(config, cmd.ErrOrStderr(), mediaBackends{})
				if err != nil {
					return nil, fmt.Errorf("building application: %w", err)
				}
				var metadata *tldw.VideoMetadata
				refresh, _ := cmd.Flags().GetBool("refresh")
				if refresh {
					metadata, err = app.RefreshMetadata(cmd.Context(), parsed)
				} else {
					metadata, err = app.MetadataFor(cmd.Context(), parsed)
				}
				if err != nil {
					return nil, err
				}
				pretty, _ := cmd.Flags().GetBool("pretty")
				if pretty {
					return json.MarshalIndent(metadata, "", "  ")
				}
				return json.Marshal(metadata)
			})
		},
	}
	addOutputFlags(metadataCmd)
	metadataCmd.Flags().Bool("refresh", false, "Fetch fresh metadata instead of using the cache")
	metadataCmd.Flags().Bool("pretty", false, "Format output as pretty JSON")
	return metadataCmd
}
