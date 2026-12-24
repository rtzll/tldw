package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/tldw"
)

// Use explicit wire requests so SDK client fallback cannot hide a discovery
// response that omits the protocol version the caller needs.
func TestMCPHTTPProtocolCompatibility(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/", "/mcp"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			for _, version := range []string{"2026-07-28", "2025-11-25"} {
				t.Run(version, func(t *testing.T) {
					t.Parallel()
					app := &applicationStub{metadata: &tldw.VideoMetadata{
						Title: "HTTP compatibility", Channel: "Test channel", Duration: 42,
					}}
					base, _ := startCompatibilityHTTPServer(t, NewMCPServer(app, "test-build", nil, nil))
					endpoint := base + path
					if version == "2026-07-28" {
						var discovery mcp.DiscoverResult
						requestCompatibilityMCP(t, endpoint, version, "server/discover", nil, &discovery)
						if !slices.Contains(discovery.SupportedVersions, version) {
							t.Fatalf("discovery supportedVersions = %v, want %s", discovery.SupportedVersions, version)
						}
					} else {
						var initialized mcp.InitializeResult
						requestCompatibilityMCP(t, endpoint, version, "initialize", map[string]any{
							"protocolVersion": version,
							"capabilities":    map[string]any{},
							"clientInfo":      map[string]any{"name": "compatibility-test", "version": "1"},
						}, &initialized)
						if initialized.ServerInfo.Version != "test-build" {
							t.Fatalf("initialize reported server version %q", initialized.ServerInfo.Version)
						}
						if initialized.ProtocolVersion != version {
							t.Fatalf("initialize protocolVersion = %q, want %s", initialized.ProtocolVersion, version)
						}
						requestCompatibilityMCP(t, endpoint, version, "notifications/initialized", nil, nil)
					}

					// No session ID is sent, for either protocol generation.
					var listed mcp.ListToolsResult
					requestCompatibilityMCP(t, endpoint, version, "tools/list", nil, &listed)
					if len(listed.Tools) != 2 {
						t.Fatalf("tools/list returned %d tools, want 2", len(listed.Tools))
					}
					for _, tool := range listed.Tools {
						if tool.Name == "transcribe_video_paid" {
							t.Fatal("paid tool registered by default")
						}
					}
					var result mcp.CallToolResult
					requestCompatibilityMCP(t, endpoint, version, "tools/call", map[string]any{
						"name":      "get_youtube_metadata",
						"arguments": map[string]any{"url": "https://youtu.be/dQw4w9WgXcQ"},
					}, &result)
					if result.IsError {
						t.Fatalf("tools/call returned tool error: %s", textContent(t, &result))
					}
					if output := structuredContent[mcpMetadataOutput](t, &result); output.Title == nil || *output.Title != app.metadata.Title {
						t.Fatalf("metadata title = %v, want %q", output.Title, app.metadata.Title)
					}
					if app.metadataCalls != 1 {
						t.Fatalf("metadata calls = %d, want 1", app.metadataCalls)
					}
				})
			}
		})
	}
}

func TestMCPHTTPBodyLimit(t *testing.T) {
	t.Parallel()
	endpoint, _ := startCompatibilityHTTPServer(t, NewMCPServer(&applicationStub{}, "test", nil, nil))
	for _, path := range []string{"/", "/mcp"} {
		body := strings.NewReader(strings.Repeat(" ", maxHTTPBodyBytes+1))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = -1 // Exercise the streaming limit without a declared size.
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status=%d, want 413", path, resp.StatusCode)
		}
	}
}

func TestMCPHTTPRejectsExcessRequestsAndReleasesSlots(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, maxHTTPRequests)
	release := make(chan struct{})
	handler := limitHTTPConcurrency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			started <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	done := make(chan int, maxHTTPRequests)
	for range maxHTTPRequests {
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp", nil))
			done <- w.Code
		}()
	}
	for range maxHTTPRequests {
		<-started
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	close(release)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("excess request: status=%d headers=%v", w.Code, w.Header())
	}
	for range maxHTTPRequests {
		if code := <-done; code != http.StatusNoContent {
			t.Fatalf("admitted request: status=%d", code)
		}
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("slot not released: status=%d", w.Code)
	}
}

func startCompatibilityHTTPServer(t *testing.T, server *MCPServer) (string, func()) {
	t.Helper()
	port := unusedTCPPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Start(ctx, "http", "127.0.0.1", port)
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-errCh; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("HTTP server returned error: %v", err)
		}
	})
	t.Cleanup(stop)
	address := fmt.Sprintf("127.0.0.1:%d", port)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return "http://" + address, stop
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("HTTP server did not become reachable")
	return "", stop
}

func requestCompatibilityMCP(t *testing.T, endpoint, version, method string, params map[string]any, result any, headers ...http.Header) {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if version == "2026-07-28" {
		meta, _ := params["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			params["_meta"] = meta
		}
		meta[mcp.MetaKeyProtocolVersion] = version
		meta[mcp.MetaKeyClientInfo] = map[string]any{"name": "compatibility-test", "version": "1"}
		meta[mcp.MetaKeyClientCapabilities] = map[string]any{}
	}
	notification := strings.HasPrefix(method, "notifications/")
	message := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if !notification {
		message["id"] = method
	}
	body, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("MCP-Method", method)
	if name, ok := params["name"].(string); ok {
		req.Header.Set("MCP-Name", name)
	}
	for _, header := range headers {
		for k, values := range header {
			req.Header[k] = values
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading %s response: %v", method, err)
	}
	if got := resp.Header.Get("Mcp-Session-Id"); got != "" {
		t.Fatalf("%s returned session ID %q, want stateless HTTP", method, got)
	}
	if notification {
		if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
			t.Fatalf("%s status = %d, body = %s; want empty 202", method, resp.StatusCode, body)
		}
		return
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s status = %d, body = %s; want 200", method, resp.StatusCode, body)
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		var data []string
		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(line, "data:") {
				data = append(data, strings.TrimPrefix(line, "data:"))
			}
		}
		body = []byte(strings.Join(data, "\n"))
	} else if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%s unexpected content type %q", method, resp.Header.Get("Content-Type"))
	}
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      string          `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decoding %s response %s: %v", method, body, err)
	}
	if response.JSONRPC != "2.0" || response.ID != method || len(response.Error) != 0 {
		t.Fatalf("invalid %s JSON-RPC response: %s", method, body)
	}
	if err := json.Unmarshal(response.Result, result); err != nil {
		t.Fatalf("decoding %s result: %v", method, err)
	}
}

type cancellationApp struct {
	started  chan struct{}
	canceled chan struct{}
}

func (a *cancellationApp) MetadataFor(ctx context.Context, _ tldw.ContentRef) (*tldw.VideoMetadata, error) {
	close(a.started)
	<-ctx.Done()
	close(a.canceled)
	return nil, ctx.Err()
}

func (a *cancellationApp) Transcript(context.Context, tldw.ContentRef, tldw.TranscriptRequest) (*tldw.Transcript, error) {
	return nil, errors.New("unexpected transcript request")
}

func TestHTTPDisconnectCancelsTool(t *testing.T) {
	t.Parallel()
	app := &cancellationApp{started: make(chan struct{}), canceled: make(chan struct{})}
	base, _ := startCompatibilityHTTPServer(t, NewMCPServer(app, "test-build", nil, nil))
	endpoint := base + "/mcp"
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_youtube_metadata","arguments":{"url":"https://youtu.be/dQw4w9WgXcQ"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("MCP-Method", "tools/call")
	req.Header.Set("MCP-Name", "get_youtube_metadata")
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-app.started:
	case <-time.After(3 * time.Second):
		t.Fatal("tool did not start")
	}
	cancel()
	select {
	case <-app.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("tool context not canceled after disconnect")
	}
	<-done
}
