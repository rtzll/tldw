package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/store"
	"github.com/rtzll/tldw/internal/tldw"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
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

func (hexTestAI) CheckTranscription() error { return errors.New("unexpected paid transcription check") }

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
	err     error
}

func (h *hexTestTranscriber) Transcribe(ctx context.Context, path string) (string, error) {
	h.started <- path
	select {
	case <-h.release:
		if h.err != nil {
			return "", h.err
		}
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
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	server := NewMCPServer(engine, "test-build", nil, provider.Tracer("test"))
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
	result, err = client.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_transcript", Arguments: map[string]any{"url": first, "start_time": 0},
	})
	if err != nil || !result.IsError || structuredContent[mcpCaptionOutput](t, result).Reason != "timestamps_unavailable" {
		t.Fatalf("range must bypass pending Hex job: %+v, %v", result, err)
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
	assertHexJobTrace(t, recorder.Ended(), first)
}

func assertHexJobTrace(t *testing.T, spans []sdktrace.ReadOnlySpan, videoID string) {
	t.Helper()
	var job sdktrace.ReadOnlySpan
	for _, span := range spans {
		attrs := attribute.NewSet(span.Attributes()...)
		if id, _ := attrs.Value("tldw.video.id"); span.Name() == "mcp.hex.job" && id.AsString() == videoID {
			job = span
		}
	}
	if job == nil {
		t.Fatal("missing background job span")
	}
	pending, pickup, full := 0, 0, 0
	for _, span := range spans {
		if span.Name() != "tools/call get_youtube_transcript" {
			continue
		}
		attrs := attribute.NewSet(span.Attributes()...)
		status, _ := attrs.Value("tldw.transcript.status")
		if reason, _ := attrs.Value("tldw.transcript.reason"); reason.AsString() == "queue_full" {
			active, _ := attrs.Value("tldw.hex.jobs.active")
			if status.AsString() != "unavailable" || active.AsInt64() != maxActiveHexJobs {
				t.Fatalf("queue-full trace has wrong attributes: %v", attrs.ToSlice())
			}
			full++
		}
		id, _ := attrs.Value("tldw.video.id")
		if id.AsString() != videoID {
			continue
		}
		linked := false
		for _, link := range span.Links() {
			if link.SpanContext.Equal(job.SpanContext()) {
				linked = true
			}
		}
		if linked && status.AsString() == "pending" {
			pending++
		}
		if delay, ok := attrs.Value("tldw.hex.pickup_delay_ms"); ok {
			if !linked || status.AsString() != "ready" || delay.AsFloat64() < 0 {
				t.Fatalf("invalid job pickup trace: %v", attrs.ToSlice())
			}
			pickup++
		}
	}
	if pending != 2 || pickup != 1 || full != 1 {
		t.Fatalf("linked pending=%d, first pickup=%d, queue full=%d", pending, pickup, full)
	}
}

func TestHexJobsWaitDrainsWorkersAndEvictsOldCompletedJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q hexJobs
		ctx := t.Context()

		// Complete more than maxCompletedHexJobs to verify oldest entries are evicted.
		for i := range maxCompletedHexJobs + 1 {
			ref, err := tldw.ParseVideoRef(fmt.Sprintf("BBBBBBBBB%02d", i))
			if err != nil {
				t.Fatal(err)
			}
			transcript, err := tldw.NewHexTranscript(ref.CacheKey(), "done")
			if err != nil {
				t.Fatal(err)
			}
			job, _, err := q.start(ctx, &applicationStub{transcript: transcript}, ref)
			if err != nil {
				t.Fatalf("start %s: %v", ref.ID(), err)
			}
			<-job.done
		}
		if q.lookup("BBBBBBBBB00") != nil {
			t.Fatal("oldest completed job was not evicted")
		}
		if q.lookup(fmt.Sprintf("BBBBBBBBB%02d", maxCompletedHexJobs)) == nil {
			t.Fatal("newest completed job was unexpectedly evicted")
		}

		// Start an in-flight job, call wait(), and verify wait blocks until it exits
		// and rejects new admissions once closed.
		started := make(chan struct{})
		release := make(chan struct{})
		blocking := &blockingHexApp{started: started, release: release}
		activeRef, err := tldw.ParseVideoRef("CCCCCCCCC01")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := q.start(ctx, blocking, activeRef); err != nil {
			t.Fatal(err)
		}
		<-started

		waited := make(chan struct{})
		go func() {
			q.wait()
			close(waited)
		}()
		synctest.Wait()

		select {
		case <-waited:
			t.Fatal("wait() returned while a worker was still active")
		default:
		}
		nextRef, _ := tldw.ParseVideoRef("CCCCCCCCC02")
		if _, _, err := q.start(ctx, &applicationStub{}, nextRef); !errors.Is(err, context.Canceled) {
			t.Fatalf("start while closing error = %v, want context.Canceled", err)
		}

		close(release)
		<-waited

		afterCloseRef, _ := tldw.ParseVideoRef("CCCCCCCCC03")
		if _, _, err := q.start(ctx, &applicationStub{}, afterCloseRef); !errors.Is(err, context.Canceled) {
			t.Fatalf("start after wait() error = %v, want context.Canceled", err)
		}
	})
}

type blockingHexApp struct {
	started chan struct{}
	release chan struct{}
}

func (*blockingHexApp) MetadataFor(context.Context, tldw.ContentRef) (*tldw.VideoMetadata, error) {
	return nil, errors.New("unexpected metadata call")
}

func (a *blockingHexApp) Transcript(ctx context.Context, ref tldw.ContentRef, _ tldw.TranscriptRequest) (*tldw.Transcript, error) {
	close(a.started)
	select {
	case <-a.release:
		return tldw.NewHexTranscript(ref.CacheKey(), "done")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestMCPHexJobFailureReportsUnavailableAndAllowsRetry(t *testing.T) {
	video := &hexTestVideo{downloads: make(chan string, 4), releaseDownload: make(chan struct{})}
	close(video.releaseDownload)
	hex := &hexTestTranscriber{
		started: make(chan string, 4),
		release: make(chan struct{}),
		err:     errors.New("hex binary crashed"),
	}
	close(hex.release)

	engine, err := tldw.NewEngine(tldw.Config{}, tldw.Dependencies{
		Video: video, Hex: hex, Store: store.NewFile(t.TempDir()), AI: hexTestAI{}, Prompts: hexTestAI{},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := NewMCPServer(engine, "test-build", nil, nil)
	ctx, client := connectTestMCPClient(t, server)

	const id = "AAAAAAAAA01"
	res, err := client.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_transcript", Arguments: map[string]any{"url": id},
	})
	if err != nil || res.IsError {
		t.Fatalf("first call: result=%+v err=%v", res, err)
	}
	out := structuredContent[mcpCaptionOutput](t, res)
	if out.Status != "unavailable" || out.Reason != "hex_failed" || out.Backend != "hex" {
		t.Fatalf("failed job output = %+v, want unavailable/hex_failed/hex", out)
	}
	if strings.Contains(textContent(t, res), "hex binary crashed") {
		t.Fatal("returned raw Hex diagnostic to the client")
	}
	if server.hexJobs.lookup(id) != nil {
		t.Fatal("failed job was not forgotten after being reported")
	}

	// Subsequent request retries instead of returning the stale failure.
	hex.err = nil
	res, err = client.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_transcript", Arguments: map[string]any{"url": id},
	})
	if err != nil || res.IsError {
		t.Fatalf("retry call: result=%+v err=%v", res, err)
	}
	out = structuredContent[mcpCaptionOutput](t, res)
	if out.Status != "ready" || out.Transcript != "Hex transcript" || out.Source != "hex" {
		t.Fatalf("retry output = %+v, want ready Hex transcript", out)
	}
}
