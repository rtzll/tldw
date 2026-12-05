package ytdlp

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rtzll/tldw/internal/tldw"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type audioStdoutFunc func(io.Writer, ...string) ([]byte, error)

func (audioStdoutFunc) RunWithInput(context.Context, io.Reader, string, ...string) ([]byte, error) {
	return nil, errors.New("expected stdout observation")
}

func (f audioStdoutFunc) RunWithStdout(_ context.Context, _ io.Reader, output io.Writer, _ string, args ...string) ([]byte, error) {
	return f(output, args...)
}

func TestAudioTraceSplitsDownloadAndConversion(t *testing.T) {
	dir := t.TempDir()
	ref, err := tldw.ParseVideoRef("https://x.com/example/status/123")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		recorder := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
		ctx, root := provider.Tracer("test").Start(t.Context(), "request")
		defer root.End()
		client := New(dir, dir, false, true)
		client.executor = audioStdoutFunc(func(output io.Writer, args ...string) ([]byte, error) {
			if !slices.Contains(args, "--no-quiet") || !slices.Contains(args, "--progress-template") {
				t.Fatal("yt-dlp timing templates are missing")
			}
			for _, event := range []struct {
				wait time.Duration
				line string
			}{
				{2 * time.Second, "private URL\r\ntldw.audio.sel"},
				{0, "ected 42.5 \"do-not-export\"\r\n"},
				{5 * time.Second, "tldw.audio.download finished 3072\n"},
				{time.Second, "tldw.audio.postprocess started ExtractAudio\n"},
				{3 * time.Second, "tldw.audio.postprocess finished ExtractAudio\n"},
			} {
				time.Sleep(event.wait)
				if _, err := io.WriteString(output, event.line); err != nil {
					return nil, err
				}
			}
			outputPath := args[slices.Index(args, "-o")+1]
			return nil, os.WriteFile(strings.ReplaceAll(outputPath, "%(ext)s", "mp3"), []byte("audio"), 0o600)
		})
		for range 2 {
			if got, err := client.DownloadAudio(ctx, ref); err != nil || got != filepath.Join(dir, ref.CacheKey()+".mp3") {
				t.Fatalf("DownloadAudio() = %s, %v", got, err)
			}
		}

		spans := make(map[string]sdktrace.ReadOnlySpan)
		var cache []attribute.Value
		for _, span := range recorder.Ended() {
			spans[span.Name()] = span
			if span.Name() == "audio.acquire" {
				cache = append(cache, audioAttr(span, "tldw.cache.result"))
			}
			for _, attr := range span.Attributes() {
				if value := attr.Value.AsString(); strings.Contains(value, "do-not-export") || strings.Contains(value, dir) {
					t.Fatalf("exported raw input %v", attr)
				}
			}
		}
		for name, want := range map[string]time.Duration{
			"yt-dlp.audio.lookup":   2 * time.Second,
			"yt-dlp.audio.download": 5 * time.Second,
			"ffmpeg.convert":        3 * time.Second,
			"yt-dlp.audio":          11 * time.Second,
		} {
			span := spans[name]
			if span == nil || span.EndTime().Sub(span.StartTime()) != want {
				t.Fatalf("span %s = %v, want duration %v", name, span, want)
			}
		}
		download := spans["yt-dlp.audio.download"]
		if download.Parent().SpanID() != spans["yt-dlp.audio"].SpanContext().SpanID() ||
			audioAttr(download, "tldw.audio.download.bytes").AsInt64() != 3072 ||
			audioAttr(download, "tldw.audio.duration_seconds").AsFloat64() != 42.5 ||
			audioAttr(download, "tldw.audio.input_kind").AsString() != "audio_video" ||
			!audioAttr(spans["yt-dlp.audio"], "tldw.audio.timing_complete").AsBool() {
			t.Fatal("missing or incorrect download telemetry")
		}
		if !slices.Equal(cache, []attribute.Value{attribute.StringValue("miss"), attribute.StringValue("hit")}) ||
			audioAttr(spans["audio.cache.write"], "tldw.audio.bytes").AsInt64() != 5 {
			t.Fatalf("cache telemetry = %v", cache)
		}
	})
}

func TestAudioTimingClosesInterruptedConversion(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, root := provider.Tracer("test").Start(t.Context(), "request")
	defer root.End()
	timing := newAudioTiming(ctx)
	for _, line := range []string{
		"tldw.audio.selected NA \"none\"",
		"tldw.audio.download finished NA",
		"tldw.audio.postprocess started ExtractAudio",
	} {
		timing.record([]byte(line))
	}
	if timing.finish("deadline_exceeded") {
		t.Fatal("marked incomplete timings as complete")
	}
	spans := recorder.Ended()
	convert := spans[len(spans)-1]
	if convert.Name() != "ffmpeg.convert" || convert.Status().Code != codes.Error ||
		audioAttr(convert, "tldw.audio.stage_complete") != attribute.BoolValue(false) ||
		audioAttr(convert, "error.type").AsString() != "deadline_exceeded" {
		t.Fatalf("conversion status = %v, attributes = %v", convert.Status(), convert.Attributes())
	}
}

func audioAttr(span sdktrace.ReadOnlySpan, key string) attribute.Value {
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value
		}
	}
	return attribute.Value{}
}
