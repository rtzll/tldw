package mcpserver

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/tldw"
)

func TestMCPTranscriptRanges(t *testing.T) {
	const id = "dQw4w9WgXcQ"
	captions, err := tldw.NewCaptionTranscript(id, tldw.CaptionTrack{Language: "en", Direct: true}, "", []tldw.TranscriptSegment{
		{Start: 0, End: 10.5, Text: "Intro"},
		{Start: 10.5, End: 20, Text: "Details"},
		{Start: 25, End: 30, Text: "Outro"},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := &applicationStub{transcript: captions, metadata: &tldw.VideoMetadata{Title: "Example"}}
	ctx, client := connectTestMCPClient(t, NewMCPServer(app, "test", nil, nil))
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"chapter", map[string]any{"start_time": 10.5, "end_time": 20.0}, "Details"},
		{"prefix", map[string]any{"end_time": 10.5}, "Intro"},
		{"suffix", map[string]any{"start_time": 26.0, "include_timestamps": true}, "[00:25] Outro"},
		{"explicit zero", map[string]any{"start_time": 0.0, "end_time": 1.0, "include_metadata": true}, "Intro"},
		{"whole video", map[string]any{}, "Intro\nDetails\nOutro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["url"] = id
			before, meta := app.transcriptCalls, app.metadataCalls
			result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "get_youtube_transcript", Arguments: tc.args})
			if err != nil || result.IsError {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			out := structuredContent[map[string]any](t, result)
			timed := tc.args["include_timestamps"] == true
			if out["transcript"] != tc.want || out["status"] != "ready" || out["source"] != "captions" ||
				out["include_timestamps"] != timed || out["start_time"] != tc.args["start_time"] || out["end_time"] != tc.args["end_time"] {
				t.Fatalf("unexpected structured output: %+v", out)
			}
			if len(result.Content) == 0 || result.Content[0].(*mcp.TextContent).Text != tc.want {
				t.Fatalf("unexpected text: %+v", result.Content)
			}
			policy := tldw.TimestampedCaptions
			if !timed && tc.args["start_time"] == nil && tc.args["end_time"] == nil {
				policy = tldw.CaptionsOnly
			}
			if tc.args["include_metadata"] == true {
				meta++
				if out["metadata"] == nil || len(result.Content) != 2 {
					t.Fatal("missing combined metadata")
				}
			}
			if app.transcriptCalls != before+1 || app.metadataCalls != meta || app.lastRequest != policy {
				t.Fatalf("unexpected backend calls: %+v", app)
			}
		})
	}
}

func TestMCPTranscriptRangeErrors(t *testing.T) {
	const id = "dQw4w9WgXcQ"
	timed, err := tldw.NewCaptionTranscript(id, tldw.CaptionTrack{Language: "en", Direct: true}, "", []tldw.TranscriptSegment{{Start: 0, End: 5, Text: "outside"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		start, end float64
		err        error
		reason     string
		calls      int
	}{
		{"negative", -1, 2, nil, "invalid_time_range", 0},
		{"reversed", 5, 2, nil, "invalid_time_range", 0},
		{"zero length", 0, 0, nil, "invalid_time_range", 0},
		{"no matching speech", 5, 10, nil, "no_captions_in_range", 1},
		{"missing timing", 0, 10, tldw.ErrTranscriptTimestampsUnavailable, "timestamps_unavailable", 1},
		{"missing captions", 0, 10, tldw.ErrCaptionsUnavailable, "timestamps_unavailable", 1},
		{"rate limit", 0, 10, &tldw.YouTubeRateLimitError{}, "rate_limited", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &applicationStub{transcript: timed, transcriptErr: tc.err}
			ctx, client := connectTestMCPClient(t, NewMCPServer(app, "test", nil, nil, WithPaidTranscription()))
			result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "get_youtube_transcript", Arguments: map[string]any{
				"url": id, "start_time": tc.start, "end_time": tc.end, "include_metadata": true,
			}})
			if err != nil || !result.IsError {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			out := structuredContent[mcpCaptionOutput](t, result)
			if out.StartTime == nil || *out.StartTime != tc.start || out.EndTime == nil || *out.EndTime != tc.end {
				t.Fatalf("lost requested time range: %+v", out)
			}
			if out.Status != "unavailable" || out.Reason != tc.reason || out.NextTool != "" || out.Transcript != "" || strings.Contains(textContent(t, result), "outside") {
				t.Fatalf("unexpected range error: %+v", out)
			}
			if app.transcriptCalls != tc.calls || app.metadataCalls != 0 || tc.calls > 0 && app.lastRequest != tldw.TimestampedCaptions {
				t.Fatalf("unexpected backend calls: %+v", app)
			}
		})
	}
}
