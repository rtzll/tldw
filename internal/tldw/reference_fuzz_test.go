package tldw_test

import (
	"testing"

	"github.com/rtzll/tldw/internal/tldw"
)

func FuzzParseReference(f *testing.F) {
	for _, seed := range []string{
		"dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ?feature=share",
		"https://twitter.com/example/status/12345678901?s=20",
		"https://x.com/i/web/status/2123846497540489345",
		"https://x.com/example/status/0123",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq",
		"PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq",
		"@mkbhd",
		"../outside",
		"\x00https://youtube.com/watch?v=dQw4w9WgXcQ",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		ref, err := tldw.ParseReference(input)
		if err != nil {
			return
		}
		if ref.Kind() == tldw.ContentTypeUnknown || ref.ID() == "" || ref.URL() == "" {
			t.Fatalf("ParseReference(%q) returned an incomplete reference", input)
		}
		roundTripped, err := tldw.ParseReference(ref.URL())
		if err != nil {
			t.Fatalf("ParseReference(%q) returned URL %q that cannot be parsed: %v", input, ref.URL(), err)
		}
		if roundTripped != ref {
			t.Fatalf("reference changed after URL round trip: %#v -> %#v", ref, roundTripped)
		}
		video, err := tldw.ParseVideoRef(input)
		if (err == nil) != ref.IsVideo() || err == nil && video != ref {
			t.Fatalf("inconsistent video reference for %q: %#v, %v", input, video, err)
		}
		if ref.IsVideo() && (!tldw.IsValidVideoCacheKey(ref.CacheKey()) || tldw.IsValidVideoID(ref.CacheKey()) == ref.IsX()) {
			t.Fatalf("invalid cache namespace for %#v", ref)
		}
	})
}
