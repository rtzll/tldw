package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/store"
	"github.com/rtzll/tldw/internal/tldw"
)

const captionedVideo = "AAAAAAAAA00"

type hexTestVideo struct {
	downloads       chan string
	releaseDownload chan struct{}
}

func (*hexTestVideo) FetchMetadata(_ context.Context, ref tldw.ContentRef) (*tldw.VideoMetadata, error) {
	metadata := &tldw.VideoMetadata{Channel: "Test channel", HasCaptions: ref.ID() == captionedVideo}
	if metadata.HasCaptions {
		metadata.CaptionLanguages = []string{"en"}
	}
	return metadata, nil
}

func (*hexTestVideo) FetchCaptions(_ context.Context, ref tldw.ContentRef, _ *tldw.VideoMetadata, _ int) (*tldw.Transcript, error) {
	return tldw.NewCaptionTranscript(ref.CacheKey(), tldw.CaptionTrack{Language: "en", Direct: true}, "Existing captions", nil)
}

func (v *hexTestVideo) DownloadAudio(ctx context.Context, ref tldw.ContentRef) (string, error) {
	v.downloads <- ref.ID()
	if ref.ID() != "AAAAAAAAA01" {
		select {
		case <-v.releaseDownload:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return ref.ID() + ".mp3", nil
}

func (*hexTestVideo) FetchPlaylist(context.Context, tldw.ContentRef) (*tldw.PlaylistInfo, error) {
	return nil, errors.New("unexpected playlist request")
}

type hexTestAI struct{}

func (hexTestAI) Transcribe(context.Context, string) (string, error) {
	return "", errors.New("unexpected paid transcription")
}

func (hexTestAI) Summary(context.Context, string) (string, error) {
	return "", errors.New("unexpected summary request")
}

func (hexTestAI) CreatePrompt(string, *tldw.VideoMetadata) (string, error) {
	return "", errors.New("unexpected prompt request")
}

type hexTestTranscriber struct {
	started chan string
	release chan struct{}
}

func (h *hexTestTranscriber) Transcribe(ctx context.Context, path string) (string, error) {
	h.started <- path
	select {
	case <-h.release:
		return "Hex transcript", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func receiveHexTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for test work")
		var zero T
		return zero
	}
}

func TestMCPHexQueuesVideosWithIndependentStages(t *testing.T) {
	video := &hexTestVideo{downloads: make(chan string, 10), releaseDownload: make(chan struct{})}
	hex := &hexTestTranscriber{started: make(chan string, 10), release: make(chan struct{})}
	cache := store.NewFile(t.TempDir())
	engine, err := tldw.NewEngine(tldw.Config{}, tldw.Dependencies{Video: video, Hex: hex, Store: cache, AI: hexTestAI{}, Prompts: hexTestAI{}})
	if err != nil {
		t.Fatal(err)
	}
	server := NewMCPServer(engine, "test-build", nil, nil)
	ctx, client := connectTestMCPClient(t, server)
	call := func(ctx context.Context, id string, timestamps bool) (*mcp.CallToolResult, error) {
		return client.CallTool(ctx, &mcp.CallToolParams{
			Name: "get_youtube_transcript", Arguments: map[string]any{"url": id, "include_timestamps": timestamps},
		})
	}
	requireResult := func(id string, status string) mcpCaptionOutput {
		t.Helper()
		result, err := call(ctx, id, false)
		if err != nil || result.IsError {
			t.Fatalf("%s: call failed: %+v, %v", id, result, err)
		}
		output := structuredContent[mcpCaptionOutput](t, result)
		if output.Status != status {
			t.Fatalf("%s: status = %q, want %q", id, output.Status, status)
		}
		return output
	}

	const first = "AAAAAAAAA01"
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	firstDone := make(chan error, 1)
	go func() {
		_, err := call(requestCtx, first, false)
		firstDone <- err
	}()
	if got := receiveHexTest(t, hex.started); got != first+".mp3" {
		t.Fatalf("first inference started on %s", got)
	}
	requireResult(first, "pending")
	select {
	case err := <-firstDone:
		t.Fatalf("duplicate request waited for the first caller: %v", err)
	default:
	}
	cancel()
	if err := receiveHexTest(t, firstDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("first request error = %v, want context cancellation", err)
	}
	requireResult(first, "pending")
	if got := receiveHexTest(t, video.downloads); got != first {
		t.Fatalf("first download = %s", got)
	}

	for i := 2; i <= maxActiveHexJobs; i++ {
		requireResult(fmt.Sprintf("AAAAAAAAA%02d", i), "pending")
	}
	if out := requireResult("AAAAAAAAA99", "unavailable"); out.Reason != "queue_full" || out.RetryAfterSeconds == 0 {
		t.Fatalf("overflow result = %+v", out)
	}
	receiveHexTest(t, video.downloads)
	receiveHexTest(t, video.downloads)
	select {
	case id := <-video.downloads:
		t.Fatalf("download started without a slot: %s", id)
	default:
	}
	if out := requireResult(captionedVideo, "ready"); out.Transcript != "Existing captions" || out.Source != "captions" {
		t.Fatalf("caption request while Hex is busy = %+v", out)
	}
	result, err := call(ctx, first, true)
	if err != nil || !result.IsError {
		t.Fatalf("timestamped request while Hex is busy = %+v, %v", result, err)
	}
	if out := structuredContent[mcpCaptionOutput](t, result); out.Reason != "timestamps_unavailable" {
		t.Fatalf("timestamped result = %+v", out)
	}

	close(video.releaseDownload)
	for i := 4; i <= maxActiveHexJobs; i++ {
		receiveHexTest(t, video.downloads)
	}
	select {
	case path := <-hex.started:
		t.Fatalf("concurrent Hex inference on %s", path)
	default:
	}
	close(hex.release)
	for i := 1; i <= maxActiveHexJobs; i++ {
		id := fmt.Sprintf("AAAAAAAAA%02d", i)
		job := server.hexJobs.lookup(id)
		if job == nil {
			t.Fatalf("missing job for %s", id)
		}
		receiveHexTest(t, job.done)
		if out := requireResult(id, "ready"); out.Transcript != "Hex transcript" || out.Backend != "hex" || out.Source != "hex" {
			t.Fatalf("%s: Hex result = %+v", id, out)
		}
	}
	if out := requireResult(first, "ready"); out.Source != "hex" {
		t.Fatalf("cached Hex result = %+v", out)
	}
	select {
	case id := <-video.downloads:
		t.Fatalf("duplicate download: %s", id)
	default:
	}
}
