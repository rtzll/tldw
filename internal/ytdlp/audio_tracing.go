package ytdlp

import (
	"bytes"
	"context"
	"math"
	"strconv"

	"github.com/rtzll/tldw/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const audioMarker = "tldw.audio."

func audioTraceArgs() []string {
	// Keep every marker on stdout to preserve order. Restrict the templates
	// to phase markers and numeric or categorical media fields.
	return []string{
		"--no-simulate", "--no-quiet", "--progress", "--newline", "--progress-delta", "1",
		"--print", "before_dl:" + audioMarker + "selected %(duration)s %(vcodec)j",
		"--progress-template", "download:" + audioMarker + "download %(progress.status)s %(progress.total_bytes,progress.downloaded_bytes)s",
		"--progress-template", "postprocess:" + audioMarker + "postprocess %(progress.status)s %(progress.postprocessor)s",
	}
}

type audioPhase uint8

const (
	audioLookup audioPhase = iota
	audioDownload
	audioPostprocess
	audioConvert
	audioDone
)

type audioTiming struct {
	ctx   context.Context
	span  trace.Span
	phase audioPhase
	line  []byte
}

func newAudioTiming(ctx context.Context) *audioTiming {
	_, span := telemetry.Start(ctx, "yt-dlp.audio.lookup")
	return &audioTiming{ctx: ctx, span: span}
}

func (a *audioTiming) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte("\n"))
		a.line = append(a.line, line...)
		if !complete {
			break
		}
		a.record(a.line)
		a.line = a.line[:0]
		p = rest
	}
	return n, nil
}

func (a *audioTiming) record(line []byte) {
	event, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte(audioMarker))
	if !ok {
		return
	}
	fields := bytes.Fields(event)
	if len(fields) != 3 {
		return
	}
	switch {
	case a.phase == audioLookup && string(fields[0]) == "selected":
		a.span.End()
		_, a.span = telemetry.Start(a.ctx, "yt-dlp.audio.download")
		a.phase = audioDownload
		a.recordMedia(fields[1], fields[2])
	case a.phase == audioDownload && string(fields[0]) == "download" && string(fields[1]) == "finished":
		if size, err := strconv.ParseInt(string(fields[2]), 10, 64); err == nil && size > 0 {
			a.span.SetAttributes(attribute.Int64("tldw.audio.download.bytes", size))
		}
		a.span.End()
		a.span, a.phase = nil, audioPostprocess
	case a.phase == audioPostprocess && string(event) == "postprocess started ExtractAudio":
		_, a.span = telemetry.Start(a.ctx, "ffmpeg.convert")
		a.phase = audioConvert
	case a.phase == audioConvert && string(event) == "postprocess finished ExtractAudio":
		a.span.End()
		a.span, a.phase = nil, audioDone
	}
}

func (a *audioTiming) recordMedia(duration, codec []byte) {
	if seconds, err := strconv.ParseFloat(string(duration), 64); err == nil && seconds > 0 && !math.IsInf(seconds, 0) {
		a.span.SetAttributes(attribute.Float64("tldw.audio.duration_seconds", seconds))
	}
	switch string(codec) {
	case `"none"`:
		a.span.SetAttributes(attribute.String("tldw.audio.input_kind", "audio_only"))
	case `"NA"`, "NA", "null", `""`:
		// No codec was reported.
	default:
		a.span.SetAttributes(attribute.String("tldw.audio.input_kind", "audio_video"))
	}
}

func (a *audioTiming) finish(reason string) bool {
	a.record(a.line)
	if a.span != nil {
		a.span.SetAttributes(attribute.Bool("tldw.audio.stage_complete", false))
		if reason != "" {
			a.span.SetAttributes(attribute.String("error.type", reason))
			a.span.SetStatus(codes.Error, reason)
		}
		a.span.End()
	}
	return a.phase == audioDone
}
