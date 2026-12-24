package ytdlp

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/rtzll/tldw/internal/tldw"
)

var captionLanguagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

var englishCaptionPreference = []string{"en-US", "en", "en-GB", "en-CA", "en-AU", "en-NZ"}

// Only selectCaptionTrack constructs a directTrack for downloading.
type directTrack struct {
	Language  string
	Automatic bool
}

func (track directTrack) provenance() tldw.CaptionTrack {
	return tldw.CaptionTrack{Language: track.Language, Automatic: track.Automatic, Direct: true}
}

// selectCaptionTrack chooses one direct track. Original English automatic
// captions come first, followed by manual English and native-language captions.
func selectCaptionTrack(tracks []tldw.CaptionTrack, originalLanguage string) (directTrack, bool) {
	var best directTrack
	var rank captionRank
	for _, track := range tracks {
		if !track.Direct || track.Language == "live_chat" || !captionLanguagePattern.MatchString(track.Language) {
			continue
		}
		candidate := rankCaption(track, originalLanguage)
		if best.Language == "" || candidate.before(rank) {
			best = directTrack{Language: track.Language, Automatic: track.Automatic}
			rank = candidate
		}
	}
	return best, best.Language != ""
}

type captionRank struct {
	priority int
	variant  int
	language string
}

func (r captionRank) before(other captionRank) bool {
	return cmp.Or(cmp.Compare(r.priority, other.priority), cmp.Compare(r.variant, other.variant),
		cmp.Compare(r.language, other.language)) < 0
}

func rankCaption(track tldw.CaptionTrack, originalLanguage string) captionRank {
	language, original := strings.CutSuffix(track.Language, "-orig")
	rank := captionRank{language: track.Language, variant: slices.Index(englishCaptionPreference, language)}
	if track.Language == "en-orig" {
		rank.variant = -1
	} else if rank.variant < 0 {
		rank.variant = len(englishCaptionPreference)
	}
	english := language == "en" || strings.HasPrefix(language, "en-")
	switch {
	case english && track.Automatic && original:
		rank.priority = 0
	case english && track.Automatic:
		rank.priority = 1
	case english:
		rank.priority = 2
	case language == originalLanguage:
		rank.priority = 3
	case track.Automatic && original:
		rank.priority = 4
	case !track.Automatic:
		rank.priority = 5
	default:
		rank.priority = 6
	}
	return rank
}

func extractCaptionTracks(subtitles, automatic map[string]any) []tldw.CaptionTrack {
	var tracks []tldw.CaptionTrack
	for language, formats := range subtitles {
		if language != "live_chat" {
			tracks = append(tracks, tldw.CaptionTrack{Language: language, Direct: directCaptionFormats(formats)})
		}
	}
	for language, formats := range automatic {
		if language != "live_chat" {
			tracks = append(tracks, tldw.CaptionTrack{
				Language: language, Automatic: true,
				Direct: directCaptionFormats(formats),
			})
		}
	}
	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].Language == tracks[j].Language {
			return !tracks[i].Automatic && tracks[j].Automatic
		}
		return tracks[i].Language < tracks[j].Language
	})
	return tracks
}

// A plain language alias can be direct or translated. Require every format to
// have a valid URL without tlang; unknown formats must not enable translations.
func directCaptionFormats(raw any) bool {
	formats, ok := raw.([]any)
	if !ok || len(formats) == 0 {
		return false
	}
	for _, format := range formats {
		fields, ok := format.(map[string]any)
		if !ok {
			return false
		}
		address, _ := fields["url"].(string)
		parsed, err := url.Parse(address)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return false
		}
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil || query.Has("tlang") {
			return false
		}
	}
	return true
}
