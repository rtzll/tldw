package tldw

import (
	"fmt"
	"strings"
	"testing"
)

func BenchmarkMetadataCacheHit(b *testing.B) {
	app := &Engine{metadataCache: make(map[string]*VideoMetadata)}
	metadata := &VideoMetadata{Title: "Example", Channel: "Channel", CaptionLanguages: []string{"en", "de"},
		CaptionTracks: make([]CaptionTrack, 30), Chapters: make([]VideoChapter, 12)}
	app.setCachedMetadata("dQw4w9WgXcQ", metadata)
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := app.getCachedMetadata("dQw4w9WgXcQ"); !ok {
			b.Fatal("metadata cache miss")
		}
	}
}

func BenchmarkTranscriptRender(b *testing.B) {
	segments := make([]TranscriptSegment, 1200)
	for i := range segments {
		segments[i] = TranscriptSegment{Start: float64(i * 3), Text: "This is a three second caption."}
	}
	transcript, err := NewCaptionTranscript("dQw4w9WgXcQ", CaptionTrack{Language: "en", Direct: true}, "", segments)
	if err != nil {
		b.Fatal(err)
	}
	for _, format := range []TranscriptRenderFormat{TranscriptRenderFormatPlain, TranscriptRenderFormatTimestamps} {
		b.Run(string(format), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := transcript.Render(format); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkPlaylistTranscript(b *testing.B) {
	app := &Engine{}
	text := strings.Repeat("This is a three second caption.\n", 1200)
	videos := make([]VideoTranscript, 25)
	for i := range videos {
		videos[i] = VideoTranscript{Title: fmt.Sprintf("Part %d", i+1), Channel: "Channel", Duration: 3600, Transcript: text}
	}
	b.SetBytes(int64(len(text) * len(videos)))
	b.ReportAllocs()
	for b.Loop() {
		app.buildPlaylistTranscript("Examples", videos)
	}
}
