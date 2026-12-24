package tldw

import (
	"errors"
	"math"
	"testing"
)

func TestTranscriptRenderRange(t *testing.T) {
	tr := &Transcript{text: "full compatibility text", segments: []TranscriptSegment{
		{Start: 0, End: 10, Text: "before"},
		{Start: 9.5, End: 10.5, Text: "overlap"},
		{Start: 10, Text: "point"},
		{Start: 10.5, End: 11.5, Text: "during"},
		{Start: 11, End: 12, Text: "after"},
		{Start: 13, End: 14, Text: " "},
	}}
	for _, tc := range []struct {
		name       string
		start, end *float64
		format     TranscriptRenderFormat
		want       string
		err        error
	}{
		{"chapter", new(10.0), new(11.0), TranscriptRenderFormatPlain, "overlap\npoint\nduring", nil},
		{"absolute timestamps", new(10.0), new(11.0), TranscriptRenderFormatTimestamps, "[00:09] overlap\n[00:10] point\n[00:10] during", nil},
		{"fractional", new(10.25), new(10.5), TranscriptRenderFormatPlain, "overlap", nil},
		{"from beginning", nil, new(9.5), TranscriptRenderFormatPlain, "before", nil},
		{"through end", new(11.5), nil, TranscriptRenderFormatPlain, "after", nil},
		{"silence", new(12.0), new(15.0), TranscriptRenderFormatPlain, "", ErrNoCaptionsInRange},
		{"past end", new(20.0), nil, TranscriptRenderFormatTimestamps, "", ErrNoCaptionsInRange},
		{"full after excerpts", nil, nil, TranscriptRenderFormatPlain, "before\noverlap\npoint\nduring\nafter", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tr.RenderRange(tc.format, tc.start, tc.end)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("got %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
	plain := &Transcript{text: "no timestamps"}
	if got, err := plain.RenderRange(TranscriptRenderFormatPlain, new(0.0), nil); got != "" || !errors.Is(err, ErrTranscriptTimestampsUnavailable) {
		t.Fatalf("untimed transcript: %q, %v", got, err)
	}
}

func TestInvalidTranscriptRange(t *testing.T) {
	for _, bounds := range [][2]*float64{
		{new(-1.0), nil}, {nil, new(0.0)}, {nil, new(-1.0)}, {new(2.0), new(1.0)}, {new(1.0), new(1.0)},
		{new(math.Inf(1)), nil}, {nil, new(math.Inf(1))}, {new(math.NaN()), nil}, {nil, new(math.NaN())},
	} {
		if err := ValidateTranscriptRange(bounds[0], bounds[1]); err == nil {
			t.Errorf("accepted invalid bounds %v", bounds)
		}
	}
}

func TestTranscriptPlainText(t *testing.T) {
	tests := []struct {
		name string
		t    *Transcript
		want string
	}{
		{
			name: "nil transcript",
			t:    nil,
			want: "",
		},
		{
			name: "text only",
			t:    &Transcript{text: "Hello world"},
			want: "Hello world",
		},
		{
			name: "segments only",
			t: &Transcript{
				segments: []TranscriptSegment{
					{Start: 0, End: 1, Text: "Hello"},
					{Start: 1, End: 2, Text: "world"},
				},
			},
			want: "Hello\nworld",
		},
		{
			name: "segments with empty text",
			t: &Transcript{
				segments: []TranscriptSegment{
					{Start: 0, End: 1, Text: "Hello"},
					{Start: 1, End: 2, Text: "  "},
					{Start: 2, End: 3, Text: "world"},
				},
			},
			want: "Hello\nworld",
		},
		{
			name: "segments with whitespace",
			t: &Transcript{
				segments: []TranscriptSegment{
					{Start: 0, End: 1, Text: "  Hello  "},
					{Start: 1, End: 2, Text: "  world  "},
				},
			},
			want: "Hello\nworld",
		},
		{
			name: "both text and segments prefers segments",
			t: &Transcript{
				text: "ignored text",
				segments: []TranscriptSegment{
					{Start: 0, End: 1, Text: "segment text"},
				},
			},
			want: "segment text",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.t.PlainText(); got != tt.want {
				t.Errorf("Transcript.PlainText() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTranscriptHasTimestamps(t *testing.T) {
	tests := []struct {
		name string
		t    *Transcript
		want bool
	}{
		{"nil", nil, false},
		{"no segments", &Transcript{}, false},
		{"has segments", &Transcript{segments: []TranscriptSegment{{Start: 0}}}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.t.HasTimestamps(); got != tt.want {
				t.Errorf("Transcript.HasTimestamps() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTranscriptRender(t *testing.T) {
	tests := []struct {
		name    string
		t       *Transcript
		format  TranscriptRenderFormat
		want    string
		wantErr bool
	}{
		{
			name:    "plain text from segments",
			t:       &Transcript{segments: []TranscriptSegment{{Start: 0, End: 1, Text: "Hello world"}}},
			format:  TranscriptRenderFormatPlain,
			want:    "Hello world",
			wantErr: false,
		},
		{
			name:    "plain text empty",
			t:       &Transcript{},
			format:  TranscriptRenderFormatPlain,
			want:    "",
			wantErr: true,
		},
		{
			name:    "timestamps available",
			t:       &Transcript{segments: []TranscriptSegment{{Start: 65, End: 70, Text: "Hello world"}}},
			format:  TranscriptRenderFormatTimestamps,
			want:    "[01:05] Hello world",
			wantErr: false,
		},
		{
			name:    "timestamps unavailable",
			t:       &Transcript{text: "Hello world"},
			format:  TranscriptRenderFormatTimestamps,
			want:    "",
			wantErr: true,
		},
		{
			name:    "unsupported format",
			t:       &Transcript{text: "Hello"},
			format:  "invalid",
			want:    "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.t.Render(tt.format)
			if (err != nil) != tt.wantErr {
				t.Errorf("Transcript.Render() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("Transcript.Render() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTranscriptTimestampRendering(t *testing.T) {
	tests := []struct {
		name    string
		seconds float64
		want    string
	}{
		{"zero", 0, "00:00"},
		{"seconds only", 45, "00:45"},
		{"one minute", 60, "01:00"},
		{"minutes and seconds", 125, "02:05"},
		{"one hour", 3600, "01:00:00"},
		{"hours minutes seconds", 3661, "01:01:01"},
		{"negative", -5, "00:00"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transcript := &Transcript{segments: []TranscriptSegment{{Start: tt.seconds, Text: "text"}}}
			got, err := transcript.Render(TranscriptRenderFormatTimestamps)
			if err != nil {
				t.Fatalf("Transcript.Render() error = %v", err)
			}
			want := "[" + tt.want + "] text"
			if got != want {
				t.Errorf("Transcript.Render() = %q, want %q", got, want)
			}
		})
	}
}

func TestTranscriptConstructorsPreserveOriginAndOwnTiming(t *testing.T) {
	track := CaptionTrack{Language: "en-orig", Automatic: true, Direct: true}
	segments := []TranscriptSegment{{Start: 1, End: 2, Text: "verified"}}
	transcript, err := NewCaptionTranscript("id", track, "", segments)
	if err != nil {
		t.Fatal(err)
	}
	segments[0].Text = "changed"
	transcript.Segments()[0].Text = "changed"
	transcript.CaptionTrack().Direct = false
	if transcript.PlainText() != "verified" || !transcript.CaptionTrack().Direct || transcript.Language != "en" {
		t.Fatalf("mutable transcript: %+v", transcript)
	}
	if _, err := NewCaptionTranscript("id", CaptionTrack{Language: "en"}, "translated", nil); err == nil {
		t.Fatal("accepted unverified caption provenance")
	}
	if _, err := NewPaidTranscript("id", "  "); err == nil {
		t.Fatal("accepted empty paid output")
	}
}
