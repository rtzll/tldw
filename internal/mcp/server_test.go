package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/process"
	"github.com/rtzll/tldw/internal/tldw"
)

type applicationStub struct {
	metadata        *tldw.VideoMetadata
	metadataErr     error
	transcript      *tldw.Transcript
	transcriptErr   error
	metadataCalls   int
	transcriptCalls int
	lastRequest     tldw.TranscriptRequest
}

func (stub *applicationStub) MetadataFor(context.Context, tldw.ContentRef) (*tldw.VideoMetadata, error) {
	stub.metadataCalls++
	return stub.metadata, stub.metadataErr
}

func (stub *applicationStub) Transcript(_ context.Context, _ tldw.ContentRef, request tldw.TranscriptRequest) (*tldw.Transcript, error) {
	stub.transcriptCalls++
	stub.lastRequest = request
	return stub.transcript, stub.transcriptErr
}

func TestMCPToolsDeclareSchemasAndAnnotations(t *testing.T) {
	server := NewMCPServer(&applicationStub{}, "test-build", nil, nil, WithPaidTranscription())
	ctx, clientSession := connectTestMCPClient(t, server)

	res, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(res.Tools) != 3 {
		t.Fatalf("tool count = %d, want 3", len(res.Tools))
	}

	tools := make(map[string]*mcp.Tool)
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}

	want := map[string]struct {
		inputFields   []string
		requiredInput []string
		outputFields  []string
		readOnly      bool
	}{
		"get_youtube_metadata": {
			inputFields:   []string{"url"},
			requiredInput: []string{"url"},
			outputFields: []string{
				"title",
				"channel",
				"creators",
				"duration_seconds",
				"description",
				"has_captions",
				"chapters",
			},
			readOnly: true,
		},
		"get_youtube_transcript": {
			inputFields:   []string{"url", "include_timestamps", "include_metadata", "start_time", "end_time"},
			requiredInput: []string{"url"},
			outputFields: []string{
				"url",
				"transcript",
				"source",
				"include_timestamps",
				"metadata",
				"start_time",
				"end_time",
			},
			readOnly: true,
		},
		"transcribe_video_paid": {
			inputFields:   []string{"url", "include_timestamps"},
			requiredInput: []string{"url"},
			outputFields: []string{
				"url",
				"transcript",
				"source",
				"include_timestamps",
			},
			readOnly: false,
		},
	}

	for name, wantTool := range want {
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("tool %q is not registered", name)
		}
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("%s description is empty", name)
		}
		if strings.Contains(strings.ToLower(tool.Description), "playlist") {
			t.Errorf("%s description advertises playlist support: %q", name, tool.Description)
		}

		inputSchema := schemaMap(t, tool.InputSchema)
		if got := inputSchema["type"]; got != "object" {
			t.Errorf("%s input schema type = %v, want object", name, got)
		}
		inputProperties := schemaProperties(t, inputSchema)
		for _, field := range wantTool.inputFields {
			prop := schemaProperty(t, inputProperties, field)
			desc, _ := prop["description"].(string)
			if strings.TrimSpace(desc) == "" {
				t.Errorf("%s input field %q has empty description", name, field)
			}
		}
		for _, field := range wantTool.requiredInput {
			if !schemaRequired(inputSchema, field) {
				t.Errorf("%s input schema does not require %q", name, field)
			}
		}
		for _, field := range []string{"include_timestamps", "include_metadata", "start_time", "end_time"} {
			if schemaRequired(inputSchema, field) {
				t.Errorf("%s input schema requires %s, want optional", name, field)
			}
		}
		if name != "get_youtube_transcript" && (inputProperties["start_time"] != nil || inputProperties["end_time"] != nil) {
			t.Errorf("%s should not accept a transcript range", name)
		}

		outputSchema := schemaMap(t, tool.OutputSchema)
		if got := outputSchema["type"]; got != "object" {
			t.Errorf("%s output schema type = %v, want object", name, got)
		}
		outputProperties := schemaProperties(t, outputSchema)
		if wantTool.readOnly {
			wantTool.outputFields = append(wantTool.outputFields, "status", "reason", "retry_after_seconds")
		}
		for _, field := range wantTool.outputFields {
			if _, ok := outputProperties[field]; !ok {
				t.Errorf("%s output schema missing field %q", name, field)
			}
		}

		if tool.Annotations == nil {
			t.Fatalf("%s annotations are nil", name)
		}
		if tool.Annotations.ReadOnlyHint != wantTool.readOnly {
			t.Errorf("%s readOnlyHint = %t, want %t", name, tool.Annotations.ReadOnlyHint, wantTool.readOnly)
		}
		if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
			t.Errorf("%s destructiveHint is not false", name)
		}
		if tool.Annotations.OpenWorldHint == nil || !*tool.Annotations.OpenWorldHint {
			t.Errorf("%s openWorldHint is not true", name)
		}
	}
}

func TestMCPGetMetadataReturnsTextAndStructuredContent(t *testing.T) {
	app := &applicationStub{}
	app.metadata = &tldw.VideoMetadata{
		Title: "Test Video", Description: "Test Description", Channel: "Test Channel",
		Creators: []string{"Test Channel", "Guest Creator"}, Duration: 42, Language: "en",
		Categories: []string{"Education"}, Tags: []string{"go", "mcp"},
		Chapters:    []tldw.VideoChapter{{StartTime: 0, EndTime: 10.5, Title: "Intro"}},
		HasCaptions: true, CaptionLanguages: []string{"en"},
	}

	server := NewMCPServer(app, "test-build", nil, nil)
	ctx, clientSession := connectTestMCPClient(t, server)

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_metadata",
		Arguments: map[string]any{
			"url": "https://youtu.be/dQw4w9WgXcQ",
		},
	})
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if result.IsError {
		t.Fatalf("CallTool() returned tool error: %s", textContent(t, result))
	}

	text := textContent(t, result)
	for _, want := range []string{
		"Title: Test Video",
		"Channel: Test Channel",
		"Creators: Test Channel, Guest Creator",
		"Duration: 42 seconds",
		"Has Captions: true",
		"Chapter (0–10.5): Intro",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text content missing %q in:\n%s", want, text)
		}
	}

	output := structuredContent[mcpMetadataOutput](t, result)
	if output.Title == nil || *output.Title != "Test Video" {
		t.Errorf("structured title = %v, want Test Video", output.Title)
	}
	if len(output.Creators) != 2 || output.Creators[1] != "Guest Creator" {
		t.Errorf("structured creators = %#v, want guest creator", output.Creators)
	}
	if output.HasCaptions == nil || !*output.HasCaptions {
		t.Error("structured has_captions = false, want true")
	}
	if len(output.CaptionLanguages) != 1 || output.CaptionLanguages[0] != "en" {
		t.Errorf("structured caption_languages = %#v, want [en]", output.CaptionLanguages)
	}
	if len(output.Chapters) != 1 || output.Chapters[0].Title != "Intro" || output.Chapters[0].EndTime != 10.5 {
		t.Errorf("structured chapters = %#v, want Intro chapter", output.Chapters)
	}
	if app.metadataCalls != 1 {
		t.Fatalf("MetadataFor() calls = %d, want 1", app.metadataCalls)
	}
}

func TestMCPGetTranscriptReturnsTextAndStructuredContent(t *testing.T) {
	app := &applicationStub{}
	captions, err := tldw.NewCaptionTranscript("dQw4w9WgXcQ", tldw.CaptionTrack{Language: "en", Direct: true}, "", []tldw.TranscriptSegment{{Start: 1, End: 3, Text: "Hello world"}})
	if err != nil {
		t.Fatal(err)
	}
	app.transcript = captions

	server := NewMCPServer(app, "test-build", nil, nil)
	ctx, clientSession := connectTestMCPClient(t, server)

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_transcript",
		Arguments: map[string]any{
			"url":                "https://youtu.be/dQw4w9WgXcQ",
			"include_timestamps": true,
		},
	})
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if result.IsError {
		t.Fatalf("CallTool() returned tool error: %s", textContent(t, result))
	}

	const wantTranscript = "[00:01] Hello world"
	if got := textContent(t, result); got != wantTranscript {
		t.Fatalf("text content = %q, want %q", got, wantTranscript)
	}

	output := structuredContent[mcpTranscriptOutput](t, result)
	if output.URL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("structured URL = %q, want normalized URL", output.URL)
	}
	if output.Transcript != wantTranscript {
		t.Errorf("structured transcript = %q, want %q", output.Transcript, wantTranscript)
	}
	if output.Source != string(tldw.TranscriptSourceCaptions) {
		t.Errorf("structured source = %q, want captions", output.Source)
	}
	if !output.IncludeTimestamps {
		t.Error("structured include_timestamps = false, want true")
	}
	if app.transcriptCalls != 1 || app.metadataCalls != 0 || app.lastRequest != tldw.TimestampedCaptions {
		t.Fatalf("Transcript() calls = %d, request = %+v", app.transcriptCalls, app.lastRequest)
	}
}

func TestMCPTranscriptWithMetadata(t *testing.T) {
	for _, available := range []bool{true, false} {
		t.Run(fmt.Sprint(available), func(t *testing.T) {
			captions, err := tldw.NewCaptionTranscript("dQw4w9WgXcQ", tldw.CaptionTrack{Language: "en", Direct: true}, "Hello world", nil)
			if err != nil {
				t.Fatal(err)
			}
			app := &applicationStub{transcript: captions}
			if available {
				app.metadata = &tldw.VideoMetadata{Title: "Test Video", Channel: "Test Channel"}
			} else {
				app.metadataErr = errors.New("lookup failed")
			}
			ctx, client := connectTestMCPClient(t, NewMCPServer(app, "test-build", nil, nil))
			result, err := client.CallTool(ctx, &mcp.CallToolParams{
				Name: "get_youtube_transcript", Arguments: map[string]any{"url": "dQw4w9WgXcQ", "include_metadata": true},
			})
			if err != nil || result.IsError || app.transcriptCalls != 1 || app.metadataCalls != 1 {
				t.Fatalf("combined call: captions=%d metadata=%d err=%v result=%+v", app.transcriptCalls, app.metadataCalls, err, result)
			}
			output := structuredContent[mcpCaptionOutput](t, result)
			if output.Transcript != "Hello world" || len(result.Content) != 2 || result.Content[0].(*mcp.TextContent).Text != output.Transcript {
				t.Fatal("lost transcript in combined response")
			}
			details := result.Content[1].(*mcp.TextContent).Text
			if available {
				if output.Metadata == nil || output.Metadata.Title == nil || *output.Metadata.Title != "Test Video" || !strings.Contains(details, "Test Channel") {
					t.Fatal("missing requested video details")
				}
			} else if output.Metadata != nil || details != "Video details unavailable." {
				t.Fatalf("unexpected partial result: %q", details)
			}
		})
	}
}

func TestMCPDisabledPaidToolCannotBeCalled(t *testing.T) {
	app := &applicationStub{}
	ctx, session := connectTestMCPClient(t, NewMCPServer(app, "test-build", nil, nil))
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "transcribe_video_paid", Arguments: map[string]any{"url": "dQw4w9WgXcQ"},
	})
	if err == nil && !result.IsError || app.transcriptCalls != 0 {
		t.Fatalf("disabled tool: result=%+v err=%v calls=%d", result, err, app.transcriptCalls)
	}
}

func TestMCPPaidTranscriptionReturnsTextAndStructuredContent(t *testing.T) {
	app := &applicationStub{}
	paid, err := tldw.NewPaidTranscript("dQw4w9WgXcQ", "paid transcript")
	if err != nil {
		t.Fatal(err)
	}
	app.transcript = paid

	server := NewMCPServer(app, "test-build", nil, nil, WithPaidTranscription())
	ctx, clientSession := connectTestMCPClient(t, server)

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "transcribe_video_paid",
		Arguments: map[string]any{
			"url": "https://youtu.be/dQw4w9WgXcQ",
		},
	})
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if result.IsError {
		t.Fatalf("CallTool() returned tool error: %s", textContent(t, result))
	}
	if got := textContent(t, result); got != "paid transcript" {
		t.Fatalf("text content = %q, want paid transcript", got)
	}

	output := structuredContent[mcpTranscriptOutput](t, result)
	if output.URL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("structured URL = %q, want normalized URL", output.URL)
	}
	if output.Transcript != "paid transcript" {
		t.Errorf("structured transcript = %q, want paid transcript", output.Transcript)
	}
	if output.Source != string(tldw.TranscriptSourcePaidTranscription) {
		t.Errorf("structured source = %q, want paid_transcription", output.Source)
	}
	if output.IncludeTimestamps {
		t.Error("structured include_timestamps = true, want false")
	}
	if app.transcriptCalls != 1 || app.lastRequest != tldw.PaidOnly {
		t.Fatalf("Transcript() calls = %d, policy = %v", app.transcriptCalls, app.lastRequest)
	}
}

func TestMCPPaidTranscriptionRejectsTimestampsBeforeDownload(t *testing.T) {
	app := &applicationStub{}

	server := NewMCPServer(app, "test-build", nil, nil, WithPaidTranscription())
	ctx, clientSession := connectTestMCPClient(t, server)

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "transcribe_video_paid",
		Arguments: map[string]any{
			"url":                "https://youtu.be/dQw4w9WgXcQ",
			"include_timestamps": true,
		},
	})
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if !result.IsError {
		t.Fatal("CallTool() succeeded, want timestamp support error")
	}
	if got := textContent(t, result); !strings.Contains(got, "paid transcription returns plain text without timestamps") {
		t.Fatalf("tool error text = %q, want timestamp unsupported message", got)
	}
	if app.transcriptCalls != 0 {
		t.Fatalf("Transcript() was called %d times, want 0", app.transcriptCalls)
	}
}

func TestMCPToolErrorsOmitExternalDiagnostics(t *testing.T) {
	commandErr := &process.CommandError{Name: "yt-dlp", Stderr: "private diagnostic", Err: errors.New("private failure")}
	for _, tc := range []struct {
		tool string
		err  error
		want string
	}{
		{"get_youtube_metadata", fmt.Errorf("private path: %w", commandErr), "getting video metadata"},
		{"get_youtube_transcript", errors.Join(tldw.ErrDownloadFailed, commandErr), "video download failed"},
		{"get_youtube_transcript", errors.Join(tldw.ErrCaptionsUnavailable, commandErr), "Captions are unavailable"},
		{"transcribe_video_paid", errors.New("private provider response"), "paid transcription"},
		{"get_youtube_metadata", fmt.Errorf("private data: %w", tldw.ErrXMultipleMedia), "multiple media items"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			app := &applicationStub{metadataErr: tc.err, transcriptErr: tc.err}
			ctx, session := connectTestMCPClient(t, NewMCPServer(app, "test", nil, nil, WithPaidTranscription()))
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: tc.tool, Arguments: map[string]any{"url": "dQw4w9WgXcQ"},
			})
			if err != nil || !result.IsError {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			data, err := json.Marshal(result)
			if err != nil || strings.Contains(string(data), "private") || !strings.Contains(textContent(t, result), tc.want) {
				t.Fatalf("unexpected tool error: %s (%v)", data, err)
			}
		})
	}
}

func TestMCPTranscriptDoesNotMislabelApplicationFailures(t *testing.T) {
	app := &applicationStub{transcriptErr: context.Canceled}
	server := NewMCPServer(app, "test-build", nil, nil)
	ctx, clientSession := connectTestMCPClient(t, server)

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_transcript",
		Arguments: map[string]any{
			"url": "https://youtu.be/dQw4w9WgXcQ",
		},
	})
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if !result.IsError {
		t.Fatal("CallTool() succeeded after application cancellation")
	}
	text := textContent(t, result)
	if !strings.Contains(text, "getting transcript") || strings.Contains(text, "no captions available") {
		t.Fatalf("tool error text = %q, want unmodified application failure classification", text)
	}
}

func TestMCPHTTPTransportServesTools(t *testing.T) {
	server := NewMCPServer(&applicationStub{}, "test-build", nil, nil, WithPaidTranscription())
	port := unusedTCPPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Start(ctx, "http", "127.0.0.1", port)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-errCh; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("HTTP server returned error: %v", err)
		}
	})

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	var (
		clientSession *mcp.ClientSession
		err           error
	)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		clientSession, err = client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:             endpoint,
			DisableStandaloneSSE: true,
		}, nil)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("client Connect(%s) error = %v", endpoint, err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })

	// Plain MCP servers do not advertise OAuth metadata. Discovery must see
	// 404, not a protocol error from the Streamable HTTP handler.
	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration",
		"/unknown",
	} {
		t.Run(path, func(t *testing.T) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", path, resp.StatusCode)
			}
		})
	}

	// Keep the legacy root endpoint working alongside the documented /mcp.
	mcpSession, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             endpoint + "/mcp",
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("client Connect(/mcp) error = %v", err)
	}
	t.Cleanup(func() { _ = mcpSession.Close() })
	mcpTools, err := mcpSession.ListTools(ctx, nil)
	if err != nil || len(mcpTools.Tools) != 3 {
		t.Fatalf("ListTools(/mcp) = %v, error = %v; want 3 tools", mcpTools, err)
	}

	res, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if len(res.Tools) != 3 {
		t.Fatalf("tool count over HTTP = %d, want 3", len(res.Tools))
	}
}

func TestMCPServerRejectsInvalidTransport(t *testing.T) {
	server := NewMCPServer(&applicationStub{}, "test-build", nil, nil)
	err := server.Start(context.Background(), "htp", "127.0.0.1", 8765)
	if err == nil {
		t.Fatal("expected invalid transport error")
	}
	if !strings.Contains(err.Error(), "invalid MCP transport") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestMCPServerSerializesStdioToolHandlers(t *testing.T) {

	var active atomic.Int32
	var maxActive atomic.Int32

	handler := serializeStdioToolCalls(func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		current := active.Add(1)
		for {
			observed := maxActive.Load()
			if current <= observed || maxActive.CompareAndSwap(observed, current) {
				break
			}
		}

		time.Sleep(5 * time.Millisecond)
		active.Add(-1)

		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := handler(context.Background(), mcpMethodCallTool, nil); err != nil {
				t.Errorf("handler returned error: %v", err)
			}
		})
	}
	wg.Wait()

	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent handlers = %d, want 1", got)
	}
}

func unusedTCPPort(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) {
		t.Skip("loopback sockets are unavailable in this test environment")
	}
	if err != nil {
		t.Fatalf("finding unused TCP port: %v", err)
	}
	defer func() { _ = listener.Close() }()

	return listener.Addr().(*net.TCPAddr).Port
}

func connectTestMCPClient(t *testing.T, server *MCPServer) (context.Context, *mcp.ClientSession) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.protocolServer(ctx, "stdio").Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })

	return ctx, clientSession
}

func schemaMap(t *testing.T, schema any) map[string]any {
	t.Helper()

	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshaling schema: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshaling schema %s: %v", data, err)
	}
	return out
}

func schemaProperties(t *testing.T, schema map[string]any) map[string]any {
	t.Helper()

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema properties = %T, want object", schema["properties"])
	}
	return properties
}

func schemaProperty(t *testing.T, properties map[string]any, field string) map[string]any {
	t.Helper()

	prop, ok := properties[field].(map[string]any)
	if !ok {
		t.Fatalf("schema property %q = %T, want object", field, properties[field])
	}
	return prop
}

func schemaRequired(schema map[string]any, field string) bool {
	required, _ := schema["required"].([]any)
	for _, item := range required {
		if item == field {
			return true
		}
	}
	return false
}

func textContent(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()

	if len(result.Content) != 1 {
		t.Fatalf("content count = %d, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] = %T, want *mcp.TextContent", result.Content[0])
	}
	return text.Text
}

func structuredContent[T any](t *testing.T, result *mcp.CallToolResult) T {
	t.Helper()

	if result.StructuredContent == nil {
		t.Fatal("structuredContent is nil")
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshaling structuredContent: %v", err)
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshaling structuredContent %s: %v", data, err)
	}
	return out
}

func TestCanceledStdioWaiterDoesNotInvokeTool(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	handler := serializeStdioToolCalls(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		close(started)
		<-release
		return nil, nil
	})
	done := make(chan error, 1)
	go func() { _, err := handler(t.Context(), mcpMethodCallTool, nil); done <- err }()
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := handler(ctx, mcpMethodCallTool, nil)
	close(release)
	if !errors.Is(err, context.Canceled) || <-done != nil {
		t.Fatalf("canceled waiter: %v", err)
	}
}

func TestMCPYouTubeRateLimitResults(t *testing.T) {
	for delay, want := range map[time.Duration]int{5 * time.Minute: 300, 73608 * time.Millisecond: 74, 0: 1} {
		t.Run(delay.String(), func(t *testing.T) {
			limit := fmt.Errorf("lookup: %w", &tldw.YouTubeRateLimitError{RetryAfter: delay, Cause: errors.New("private output")})
			app := &applicationStub{metadataErr: limit, transcriptErr: limit}
			ctx, session := connectTestMCPClient(t, NewMCPServer(app, "test", nil, nil))
			for _, name := range []string{"get_youtube_metadata", "get_youtube_transcript"} {
				args := map[string]any{"url": "https://youtu.be/dQw4w9WgXcQ"}
				if name == "get_youtube_transcript" {
					args["include_timestamps"] = true
				}
				result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				out := structuredContent[map[string]any](t, result)
				if !result.IsError || out["status"] != "unavailable" || out["reason"] != "rate_limited" || out["retry_after_seconds"] != float64(want) {
					t.Fatalf("%s: error=%t output=%v", name, result.IsError, out)
				}
				if got := textContent(t, result); !strings.Contains(got, fmt.Sprintf("%ds", want)) || strings.Contains(got, "private output") {
					t.Fatalf("%s: %q", name, got)
				}
				if out["has_captions"] != nil || out["next_tool"] != nil || out["transcript"] != nil {
					t.Fatalf("unexpected video details or paid fallback: %v", out)
				}
				if name == "get_youtube_transcript" && out["include_timestamps"] != true {
					t.Fatalf("lost timestamp request: %v", out)
				}
			}
		})
	}
}

func TestMCPMetadataPreservesSuccessfulZeroValues(t *testing.T) {
	app := &applicationStub{metadata: &tldw.VideoMetadata{}}
	ctx, session := connectTestMCPClient(t, NewMCPServer(app, "test", nil, nil))
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_youtube_metadata", Arguments: map[string]any{"url": "dQw4w9WgXcQ"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := structuredContent[map[string]any](t, result)
	if result.IsError || out["has_captions"] != false || out["duration_seconds"] != 0.0 || out["title"] != "" || out["retry_after_seconds"] != nil {
		t.Fatalf("unexpected metadata: %v", out)
	}
}
