package cmd

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rtzll/tldw/internal"
	"github.com/rtzll/tldw/internal/store"
	"github.com/spf13/cobra"
)

func newCacheCommand() *cobra.Command {
	cache := &cobra.Command{Use: "cache", Short: "Inspect local storage and prune cached audio"}
	stats := &cobra.Command{
		Use: "stats", Short: "Show file counts and sizes for cached audio, transcripts and metadata",
		Args: arguments(cobra.NoArgs), RunE: runCacheStats,
	}
	prune := &cobra.Command{
		Use: "prune", Short: "Preview old audio downloads or delete them with --apply",
		Example: `  tldw cache prune
  tldw cache prune --older-than 7d --apply`,
		Args: arguments(cobra.NoArgs), RunE: runCachePrune,
	}
	cache.PersistentFlags().Bool("json", false, "Output results as JSON")
	prune.Flags().String("older-than", "30d", "Minimum age since modification (e.g. 48h or 30d)")
	prune.Flags().Bool("apply", false, "Delete matching MP3s; preserve transcripts and metadata")
	cache.AddCommand(stats, prune)
	return cache
}

func runCacheStats(cmd *cobra.Command, _ []string) error {
	config, err := readConfig(cmd, internal.InitConfig)
	if err != nil {
		return err
	}
	stats, err := store.NewFile(config.TranscriptsDir).CacheStats(cmd.Context(), config.CacheDir)
	if err != nil {
		return fmt.Errorf("reading local cache: %w", err)
	}
	out := cmd.OutOrStdout()
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return json.NewEncoder(out).Encode(stats)
	}
	for _, row := range []struct {
		name string
		use  store.Usage
	}{
		{"Audio", stats.Audio}, {"Transcripts", stats.Transcripts}, {"Text files", stats.Text},
		{"Metadata", stats.Metadata}, {"Total", stats.Total},
	} {
		if _, err := fmt.Fprintf(out, "%-12s %6d files  %12d bytes\n", row.name, row.use.Files, row.use.Bytes); err != nil {
			return err
		}
	}
	return nil
}

func cacheAge(value string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		// 100,000 days fits in a time.Duration.
		if n, err := strconv.Atoi(days); err == nil && n > 0 && n <= 100000 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	} else if age, err := time.ParseDuration(value); err == nil && age > 0 {
		return age, nil
	}
	return 0, usageError{fmt.Errorf("--older-than requires a positive duration such as 48h or 30d")}
}

func runCachePrune(cmd *cobra.Command, _ []string) error {
	value, _ := cmd.Flags().GetString("older-than")
	age, err := cacheAge(value)
	if err != nil {
		return err
	}
	config, err := readConfig(cmd, internal.InitConfig)
	if err != nil {
		return err
	}
	apply, _ := cmd.Flags().GetBool("apply")
	cache := store.AudioCache{Dir: config.CacheDir}
	result, err := cache.Prune(cmd.Context(), time.Now().Add(-age), apply)
	if err != nil {
		return fmt.Errorf("pruning cached audio after %d matches: %w", result.Files, err)
	}
	out := cmd.OutOrStdout()
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	for _, name := range result.Names {
		if _, err := fmt.Fprintln(out, name); err != nil {
			return err
		}
	}
	if result.Preview {
		_, err = fmt.Fprintf(out, "Preview: %d audio files (%d bytes). Run with --apply to delete eligible files.\n", result.Files, result.Bytes)
	} else {
		_, err = fmt.Fprintf(out, "Removed %d audio files (%d bytes). Skipped %d busy or changed files.\n", result.Files, result.Bytes, result.Skipped)
	}
	return err
}
