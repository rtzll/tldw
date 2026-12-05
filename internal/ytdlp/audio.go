package ytdlp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rtzll/tldw/internal/telemetry"
	"github.com/rtzll/tldw/internal/tldw"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func audioSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// audio downloads and caches the video's audio as MP3.
func (yt *Client) audio(ctx context.Context, ref tldw.ContentRef) (result string, err error) {
	ctx, span := telemetry.Start(ctx, "audio.acquire", trace.WithAttributes(attribute.String("tldw.video.id", ref.CacheKey())))
	defer func() { tldw.EndOperation(span, err) }()
	if yt.verbose && !yt.quiet {
		yt.log.Printf("Downloading audio...\n")
	}

	// Create path in configured cache directory
	cacheDir := yt.cacheDir
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("creating cache directory: %w", err)
	}

	outputFile := filepath.Join(cacheDir, ref.CacheKey()+".mp3")
	if size := audioSize(outputFile); size > 0 {
		span.SetAttributes(attribute.String("tldw.cache.result", "hit"), attribute.Int64("tldw.audio.bytes", size))
		return outputFile, nil
	}
	span.SetAttributes(attribute.String("tldw.cache.result", "miss"))
	workDir, err := os.MkdirTemp(cacheDir, "audio-")
	if err != nil {
		return "", fmt.Errorf("creating audio workspace: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(workDir); err != nil {
			yt.log.Printf("Warning: failed to clean download workspace: %v\n", err)
		}
	}()
	outputPath := filepath.Join(workDir, ref.CacheKey()+".%(ext)s")

	// Build arguments for yt-dlp command
	format := "bestaudio"
	var args []string
	if ref.IsX() {
		format = "bestaudio/best"
		args = append(args, extractorArgs(ref)...)
	}
	args = append(args,
		"-f", format,
		"--extract-audio",       // Extract audio from video
		"--audio-format", "mp3", // Convert to MP3 format
		"--audio-quality", "10", // Set audio quality (0 is best, 10 is worst)
		"-o", outputPath, // Output to XDG cache directory
		ref.URL(),
	)

	output, err := yt.run(ctx, "audio", ref, args, nil)
	if err != nil {
		if yt.verbose {
			yt.log.Printf("Audio download error: %v\n", err)
			yt.log.Printf("Command output: %s\n", string(output))
		}
		return "", fmt.Errorf("yt-dlp failed: %w\nOutput: %s", err, string(output))
	}
	if yt.verbose && !yt.quiet {
		yt.log.Printf("Audio download completed\n")
	}

	// Return the full path to the downloaded file
	downloaded := filepath.Join(workDir, ref.CacheKey()+".mp3")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	size := audioSize(downloaded)
	if size <= 0 {
		return "", fmt.Errorf("audio download produced no usable file")
	}
	_, cacheSpan := telemetry.Start(ctx, "audio.cache.write", trace.WithAttributes(attribute.Int64("tldw.audio.bytes", size)))
	err = os.Rename(downloaded, outputFile)
	tldw.EndOperation(cacheSpan, err)
	if err != nil {
		return "", fmt.Errorf("caching audio: %w", err)
	}
	span.SetAttributes(attribute.Int64("tldw.audio.bytes", size))
	return outputFile, nil
}
