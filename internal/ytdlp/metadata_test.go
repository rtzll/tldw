package ytdlp

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rtzll/tldw/internal/tldw"
)

func TestMetadataPacesYouTubeExtractionOnly(t *testing.T) {
	yt := New(t.TempDir(), t.TempDir(), false, true)
	for _, input := range []string{"dQw4w9WgXcQ", "https://x.com/i/web/status/123"} {
		ref, err := tldw.ParseVideoRef(input)
		if err != nil {
			t.Fatal(err)
		}
		yt.executor = commandRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
			i := slices.Index(args, "--sleep-requests")
			if ref.IsX() {
				if i >= 0 {
					t.Fatalf("unexpected pacing for X: %v", args)
				}
			} else if i < 0 || i+1 >= len(args) || args[i+1] != "0.75" {
				t.Fatalf("missing YouTube request delay: %v", args)
			}
			return []byte(`{"display_id":"123","formats":[{}]}`), nil
		})
		if _, err := yt.FetchMetadata(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMetadataRejectsXPostsWithoutOneNativeVideo(t *testing.T) {
	ref, err := tldw.ParseVideoRef("https://x.com/creatine_cycle/status/2123846497540489345")
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"_type":"playlist","entries":[{"id":"111"},{"id":"222"}]}`,
		`{"_type":"multi_video","entries":[{"id":"111"},{"id":"222"}]}`,
		`{"display_id":"2123846497540489345","formats":[]}`,
		`{"display_id":"123","formats":[{}]}`,
	} {
		yt := New(t.TempDir(), t.TempDir(), false, true)
		yt.executor = &mockCommandRunner{output: []byte(payload)}
		if _, err := yt.FetchMetadata(t.Context(), ref); err == nil {
			t.Errorf("accepted X post metadata %s", payload)
		}
	}
}

func TestMetadataUsesChannelURL(t *testing.T) {
	tests := []struct {
		name           string
		json           string
		wantChannelURL string
	}{
		{
			name:           "channel url",
			json:           `{"title":"Test","channel_url":"https://www.youtube.com/channel/UCLKPca3kwwd-B59HNr-_lvA","uploader_url":"https://www.youtube.com/@aiDotEngineer"}`,
			wantChannelURL: "https://www.youtube.com/channel/UCLKPca3kwwd-B59HNr-_lvA",
		},
		{
			name:           "uploader url fallback",
			json:           `{"title":"Test","channel_url":"","uploader_url":"https://www.youtube.com/@aiDotEngineer"}`,
			wantChannelURL: "https://www.youtube.com/@aiDotEngineer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yt := New(t.TempDir(), t.TempDir(), false, true)
			yt.executor = &mockCommandRunner{output: []byte(tt.json)}
			ref, err := tldw.ParseVideoRef("dQw4w9WgXcQ")
			if err != nil {
				t.Fatalf("ParseVideoRef() error = %v", err)
			}

			metadata, err := yt.FetchMetadata(context.Background(), ref)
			if err != nil {
				t.Fatalf("FetchMetadata() error = %v", err)
			}
			if metadata.ChannelURL != tt.wantChannelURL {
				t.Fatalf("ChannelURL = %q, want %q", metadata.ChannelURL, tt.wantChannelURL)
			}
		})
	}
}

func TestMetadataUsesUploadDateAsPublishedAt(t *testing.T) {
	yt := New(t.TempDir(), t.TempDir(), false, true)
	yt.executor = &mockCommandRunner{output: []byte(`{"title":"Test","upload_date":"20260629"}`)}
	ref, err := tldw.ParseVideoRef("dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("ParseVideoRef() error = %v", err)
	}

	metadata, err := yt.FetchMetadata(context.Background(), ref)
	if err != nil {
		t.Fatalf("FetchMetadata() error = %v", err)
	}
	if metadata.PublishedAt != "2026-06-29" {
		t.Fatalf("PublishedAt = %q, want 2026-06-29", metadata.PublishedAt)
	}
}

func TestMetadataFallsBackToUploaderWhenChannelMissing(t *testing.T) {
	tests := []struct {
		name         string
		json         string
		wantChannel  string
		wantCreators []string
	}{
		{
			name:         "channel",
			json:         `{"title":"Test","channel":"Upload Channel","uploader":"AI Engineer","creators":["AI Engineer","Matt Pocock"]}`,
			wantChannel:  "Upload Channel",
			wantCreators: []string{"AI Engineer", "Matt Pocock"},
		},
		{
			name:         "uploader",
			json:         `{"title":"Test","channel":"","uploader":"AI Engineer","creator":"AI Engineer, Matt Pocock","creators":["AI Engineer","Matt Pocock"]}`,
			wantChannel:  "AI Engineer",
			wantCreators: []string{"AI Engineer", "Matt Pocock"},
		},
		{
			name:         "creators do not populate channel",
			json:         `{"title":"Test","channel":" ","uploader":"","creator":"","creators":["AI Engineer","Matt Pocock"]}`,
			wantChannel:  "",
			wantCreators: []string{"AI Engineer", "Matt Pocock"},
		},
		{
			name:         "creator does not populate channel",
			json:         `{"title":"Test","channel":"","uploader":"","creator":"AI Engineer, Matt Pocock"}`,
			wantChannel:  "",
			wantCreators: []string{"AI Engineer, Matt Pocock"},
		},
		{
			name:         "creators string does not populate channel",
			json:         `{"title":"Test","channel":"","uploader":"","creator":"","creators":"AI Engineer, Matt Pocock"}`,
			wantChannel:  "",
			wantCreators: []string{"AI Engineer, Matt Pocock"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yt := New(t.TempDir(), t.TempDir(), false, true)
			yt.executor = &mockCommandRunner{output: []byte(tt.json)}
			ref, err := tldw.ParseVideoRef("dQw4w9WgXcQ")
			if err != nil {
				t.Fatalf("ParseVideoRef() error = %v", err)
			}

			metadata, err := yt.FetchMetadata(context.Background(), ref)
			if err != nil {
				t.Fatalf("FetchMetadata() error = %v", err)
			}
			if metadata.Channel != tt.wantChannel {
				t.Fatalf("Channel = %q, want %q", metadata.Channel, tt.wantChannel)
			}
			if strings.Join(metadata.Creators, "|") != strings.Join(tt.wantCreators, "|") {
				t.Fatalf("Creators = %#v, want %#v", metadata.Creators, tt.wantCreators)
			}
		})
	}
}
