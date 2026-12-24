package ytdlp

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzCaptionSelection(f *testing.F) {
	f.Add("en-orig", "lang=en", true)
	f.Add("de", "lang=es&%74lang=de", false)
	f.Add("live_chat", "", false)
	f.Add("en,fr", "tlang=", true)
	f.Add("../en", "lang=%zz", false)
	f.Fuzz(func(t *testing.T, language, query string, automatic bool) {
		// Mix a known direct format with another format of uncertain origin.
		const base = "https://example.org/captions"
		formats := []any{map[string]any{"url": base}, map[string]any{"url": base + "?" + query}}
		subtitles := map[string]any{language: formats}
		var auto map[string]any
		if automatic {
			auto, subtitles = subtitles, nil
		}
		tracks := extractCaptionTracks(subtitles, auto)
		track, ok := selectCaptionTrack(tracks, language)
		if !ok {
			return
		}
		if language == "" || language == "live_chat" || strings.ContainsAny(language, `./\,*?`) || language[0] == '-' ||
			track.Language != language || track.Automatic != automatic {
			t.Fatalf("unexpected selection: %+v for %q", track, language)
		}
		rawQuery, _, _ := strings.Cut(query, "#")
		values, err := url.ParseQuery(rawQuery)
		if err != nil || values.Has("tlang") {
			t.Fatalf("selected a translated or malformed format: %q", query)
		}
	})
}
