package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rtzll/tldw/internal/process"
	"github.com/rtzll/tldw/internal/telemetry"
	"github.com/rtzll/tldw/internal/tldw"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var httpStatus = regexp.MustCompile(`(?i)\bhttp error ([1-5][0-9]{2})\b`)

const captionClientMarker = "tldw.caption.player_client="

// Only export a single recognized player name from the selected subtitle.
// Older yt-dlp versions and failures before selection may omit this field.
func captionPlayerClient(output []byte) string {
	for line := range bytes.Lines(output) {
		value, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte(captionClientMarker))
		if !ok {
			continue
		}
		var clients []string
		if err := json.Unmarshal(value, &clients); err == nil && len(clients) == 1 {
			switch clients[0] {
			case "web", "android", "tv_samsung", "visionos", "web_embedded", "web_creator", "web_safari":
				return clients[0]
			}
		}
	}
	return "unknown"
}

// Homebrew may replace the executable without restarting a long-lived server.
// Cache only a recognized release or nightly version, never raw command output.
type versionCache struct {
	mu    sync.Mutex
	file  os.FileInfo
	value string
}

var versionPattern = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}(?:\.\d{1,6})?$`)

func (yt *Client) traceVersion(ctx context.Context) string {
	runner, ok := yt.executor.(process.Runner)
	if !ok {
		return "unknown"
	}
	path, err := exec.LookPath("yt-dlp")
	if err != nil {
		return "unknown"
	}
	info, err := os.Stat(path)
	if err != nil {
		return "unknown"
	}
	cache := yt.version
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.file != nil && os.SameFile(info, cache.file) && info.ModTime().Equal(cache.file.ModTime()) && info.Size() == cache.file.Size() {
		return cache.value
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := runner.Run(probeCtx, path, "--ignore-config", "--version")
	if ctx.Err() != nil {
		return "unknown"
	}
	value := strings.TrimSpace(string(out))
	if err != nil || !versionPattern.MatchString(value) {
		value = "unknown"
	}
	cache.file, cache.value = info, value
	return value
}

// run traces one actual subprocess, including failed attempts later recovered
// by the caller. Keep raw arguments and process output out of both exporters.
func (yt *Client) run(ctx context.Context, stage string, ref tldw.ContentRef, args []string, input io.Reader, attrs ...attribute.KeyValue) ([]byte, error) {
	attrs = append(attrs, attribute.String("tldw.video.id", ref.CacheKey()))
	if trace.SpanFromContext(ctx).IsRecording() {
		attrs = append(attrs, attribute.String("tldw.yt_dlp.version", yt.traceVersion(ctx)))
	}
	ctx, span := telemetry.Start(ctx, "yt-dlp."+stage, trace.WithAttributes(attrs...))
	defer telemetry.EndSpan(span)
	tracePlayer := stage == "captions" && !ref.IsX() && span.IsRecording()
	if tracePlayer {
		// Print the selected client before download so failures also report it.
		// Traverse the one requested track because language keys can contain hyphens.
		args = append([]string{"--print", "video:" + captionClientMarker + "%(requested_subtitles.:.__yt_dlp_client)j", "--no-simulate"}, args...)
	}
	var output []byte
	var err error
	var audioTiming *audioTiming
	if runner, ok := yt.executor.(interface {
		RunWithStdout(context.Context, io.Reader, io.Writer, string, ...string) ([]byte, error)
	}); stage == "audio" && span.IsRecording() && ok {
		audioTiming = newAudioTiming(ctx)
		output, err = runner.RunWithStdout(ctx, input, audioTiming, "yt-dlp", append(audioTraceArgs(), args...)...)
	} else {
		output, err = yt.executor.RunWithInput(ctx, input, "yt-dlp", args...)
	}
	if tracePlayer {
		span.SetAttributes(attribute.String("tldw.caption.player_client", captionPlayerClient(output)))
	}
	var reason string
	if err != nil && span.IsRecording() {
		detail := failureDiagnostic(err, output)
		reason = commandDiagnostic(ctx, stage, detail)
		limited, signIn := readSignals(err.Error() + "\n" + string(output))
		span.SetAttributes(attribute.String("error.type", reason),
			attribute.Bool("tldw.yt_dlp.rate_limited", limited),
			attribute.Bool("tldw.yt_dlp.sign_in_required", signIn))
		if match := httpStatus.FindStringSubmatch(detail); match != nil {
			status, _ := strconv.Atoi(match[1])
			span.SetAttributes(attribute.Int("http.response.status_code", status))
		}
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			span.SetAttributes(attribute.Int("process.exit.code", exit.ExitCode()))
		}
		span.SetStatus(codes.Error, reason)
	} else if err == nil {
		span.SetAttributes(attribute.Int("process.exit.code", 0))
	}
	if audioTiming != nil {
		span.SetAttributes(attribute.Bool("tldw.audio.timing_complete", audioTiming.finish(reason)))
	}
	return output, err
}

// A recovered warning (including a different HTTP status) can precede the
// terminal error. Some yt-dlp versions emit diagnostics on stdout.
func failureDiagnostic(err error, output []byte) string {
	detail := err.Error() + "\n" + string(output)
	last := ""
	for line := range strings.Lines(detail) {
		if _, message, ok := strings.Cut(line, "ERROR: "); ok {
			last = message
		}
	}
	if last != "" {
		return last
	}
	return detail
}

func emptyCaptionDiagnostic(detail string) bool {
	detail = strings.TrimSpace(detail)
	// --abort-on-error can wrap the downloader's diagnostic in a subtitle error.
	if trackError, ok := strings.CutPrefix(detail, "Unable to download video subtitles for "); ok {
		_, detail, _ = strings.Cut(trackError, ": ERROR: ")
	}
	return strings.EqualFold(detail, "Did not get any data blocks")
}

func commandDiagnostic(ctx context.Context, stage, detail string) string {
	if err := ctx.Err(); errors.Is(err, context.Canceled) {
		return "canceled"
	} else if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	if stage == "captions" && emptyCaptionDiagnostic(detail) {
		return "empty_caption_response"
	}
	lower := strings.ToLower(detail)
	for _, signature := range []struct{ match, reason string }{
		{"too many requests", "rate_limited"}, {"http error 429", "rate_limited"},
		{"unable to download video subtitles", "subtitle_download_failed"},
		{"requested format is not available", "format_unavailable"},
		{"sign in to confirm", "sign_in_required"}, {"po token", "po_token_required"},
		{"challenge solving failed", "player_challenge_failed"}, {"video unavailable", "video_unavailable"},
		{"no space left", "disk_full"}, {"permission denied", "permission_denied"},
		{"executable file not found", "executable_missing"}, {"ffmpeg not found", "ffmpeg_missing"},
		{"unable to resolve", "dns_failure"}, {"name resolution", "dns_failure"},
		{"nodename nor servname", "dns_failure"}, {"timed out", "network_timeout"},
		{"connection reset", "connection_reset"}, {"http error", "http_error"},
	} {
		if strings.Contains(lower, signature.match) {
			return signature.reason
		}
	}
	return "process_failed"
}
