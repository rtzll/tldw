package tldw

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

type playlistTemplate func(string) string

func (p playlistTemplate) CreatePrompt(text string, _ *VideoMetadata) (string, error) {
	return p(text), nil
}

type summaryRecorder struct {
	AIAdapter
	calls []string
	reply func(int) (string, error)
}

func (s *summaryRecorder) Summary(_ context.Context, prompt string) (string, error) {
	s.calls = append(s.calls, prompt)
	return s.reply(len(s.calls))
}

func TestPlaylistSinglePromptAndThreshold(t *testing.T) {
	app := &Engine{promptManager: playlistTemplate(func(s string) string { return "Notes:" + s })}
	videos := []VideoTranscript{
		{Title: "First", Duration: 66, Channel: "A", Description: "short", Transcript: "words"},
		{Title: "Next", Duration: 123, Channel: "B", Transcript: "end"},
	}
	source := app.buildPlaylistTranscript("Example", videos)
	want := "Notes:Playlist: Example\n\nVideo 1 of 2: First\nDuration: 1:06 | Channel: A\nDescription: short\nwords\n\n---\n\nVideo 2 of 2: Next\nDuration: 2:03 | Channel: B\nend"
	count, err := playlistEncoding().Count(want)
	if err != nil {
		t.Fatal(err)
	}
	prompts, err := app.planPlaylist(t.Context(), "Example", source, count, 1)
	if err != nil || len(prompts) != 1 || prompts[0] != want {
		t.Fatalf("got %q, err=%v", prompts, err)
	}
	if _, err := app.planPlaylist(t.Context(), "Example", source, count-1, 1); err == nil {
		t.Fatal("sent oversized prompt with a single-request limit")
	}
}

func TestPlaylistChunkingPreservesAllSourceInOrder(t *testing.T) {
	for _, sample := range []string{"a caption with words\n", "字幕🎥日本語", "continuous"} {
		t.Run(sample, func(t *testing.T) {
			source := strings.Repeat(sample, 1400)
			app := &Engine{promptManager: playlistTemplate(func(s string) string { return "START" + s + "END" + s })}
			prompts, err := app.planPlaylist(t.Context(), "Example", source, 2048, 64)
			if err != nil || len(prompts) < 2 {
				t.Fatalf("got %d parts: %v", len(prompts), err)
			}
			var combined strings.Builder
			for i, prompt := range prompts {
				assertPromptBudget(t, prompt, 2048)
				_, rest, found := strings.Cut(prompt, "START")
				part, copy, ok := strings.Cut(rest, "END")
				if !found || !ok || part == "" || copy != part {
					t.Fatalf("malformed part %d", i)
				}
				combined.WriteString(part)
			}
			if combined.String() != source {
				t.Fatal("playlist content lost or duplicated")
			}
		})
	}
}

func assertPromptBudget(t *testing.T, prompt string, budget int) {
	t.Helper()
	n, err := playlistEncoding().Count(prompt)
	if err != nil || n > budget || !utf8.ValidString(prompt) {
		t.Fatalf("invalid prompt: tokens=%d budget=%d err=%v", n, budget, err)
	}
}

func TestPlaylistReductionAndRequestLimit(t *testing.T) {
	source := strings.Repeat(" word", 3600)
	ai := &summaryRecorder{reply: func(call int) (string, error) {
		switch call {
		case 1, 2:
			return fmt.Sprintf("note%d", call) + strings.Repeat(" text", 1100), nil
		case 3, 4:
			return fmt.Sprintf("brief%d", call), nil
		default:
			return "final summary", nil
		}
	}}
	app := &Engine{VideoLibrary: &VideoLibrary{ai: ai}, promptManager: playlistTemplate(func(s string) string { return s })}
	req := PlaylistTranscripts(CaptionsOnly)
	for _, tc := range []struct{ limit, calls int }{{1, 0}, {2, 0}, {4, 2}, {5, 5}} {
		ai.calls = nil
		if err := req.SetLimits(2048, tc.limit); err != nil {
			t.Fatal(err)
		}
		got, err := app.summarizePlaylist(t.Context(), "Example", source, req)
		if len(ai.calls) != tc.calls {
			t.Fatalf("limit %d: calls=%d err=%v", tc.limit, len(ai.calls), err)
		}
		if tc.limit < 5 {
			if err == nil || !strings.Contains(err.Error(), "request limit") || got != "" {
				t.Fatalf("limit %d: got=%q err=%v", tc.limit, got, err)
			}
			continue
		}
		if err != nil || got != "final summary" || !strings.Contains(ai.calls[4], "brief3\n\nSection 2:\nbrief4") {
			t.Fatalf("summary=%q final prompt=%q err=%v", got, ai.calls[4], err)
		}
		for _, prompt := range ai.calls {
			assertPromptBudget(t, prompt, req.tokenBudget)
		}
	}
}

func TestPlaylistStopsBeforeFurtherCalls(t *testing.T) {
	for _, scenario := range []string{"canceled", "error", "no progress", "oversized template"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := PlaylistTranscripts(CaptionsOnly)
			if err := req.SetLimits(2048, 8); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("provider failure")
			source := strings.Repeat(" word", 3000)
			ai := &summaryRecorder{reply: func(int) (string, error) {
				switch scenario {
				case "canceled":
					cancel()
					return "note", nil
				case "error":
					return "", failure
				default:
					return source, nil
				}
			}}
			app := &Engine{VideoLibrary: &VideoLibrary{ai: ai}, promptManager: playlistTemplate(func(s string) string {
				if scenario == "oversized template" {
					return source + s
				}
				return s
			})}
			got, err := app.summarizePlaylist(ctx, "Example", source, req)
			if err == nil || got != "" {
				t.Fatalf("unexpected success: %q, %v", got, err)
			}
			calls := len(ai.calls)
			switch scenario {
			case "canceled":
				if calls != 1 || !errors.Is(err, context.Canceled) {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case "error":
				if calls != 1 || !errors.Is(err, failure) {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case "no progress":
				if calls != 2 || !strings.Contains(err.Error(), "did not shrink") {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case "oversized template":
				if calls != 0 || !strings.Contains(err.Error(), "no room") {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			}
		})
	}
}

func TestPlaylistDescriptionTruncatesAtRuneBoundary(t *testing.T) {
	text := strings.Repeat("a", 146) + "🎥 more"
	if got := playlistDescription(text); got != text[:146]+"..." {
		t.Fatalf("description %q", got)
	}
}
