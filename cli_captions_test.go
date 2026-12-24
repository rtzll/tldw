//go:build darwin || linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/tldw"
)

// Exercise the real yt-dlp process boundary, then start a separate MCP server
// with an empty PATH. It must reproduce the CLI result using only the library.
func TestCLICaptionsSharedWithMCP(t *testing.T) {
	t.Parallel()
	const downloader = `#!/bin/sh
set -eu
case " $* " in
  *" --dump-single-json "*)
    printf '%s\n' '{"id":"dQw4w9WgXcQ","display_id":"12345678901","formats":[{}],"title":"Example","channel":"Example channel","duration":120,"chapters":[{"title":"Details","start_time":60,"end_time":120}],"subtitles":{"en":[{"url":"https://example.org/en"}]}}' ;;
  *" --write-subs "*)
    while [ "$1" != "-o" ]; do shift; done
    printf '1\n00:01:05,000 --> 00:01:08,000\nHello world\n' > "$2.en.srt" ;;
  *) exit 20 ;;
esac
`
	for _, url := range []string{"https://youtu.be/dQw4w9WgXcQ", "https://x.com/example/status/12345678901"} {
		t.Run(url, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(downloader), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := cliCommand(t, dir, "transcribe", url, "--timestamps")
			cmd.Env = append(cmd.Env, "PATH="+dir, "OPENAI_API_KEY=")
			out, diag, code := runCLI(t, cmd)
			if code != 0 || diag != "" || out != "[01:05] Hello world\n" {
				t.Fatalf("exit %d: stdout=%q stderr=%q", code, out, diag)
			}
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			server := cliCommand(t, dir, "mcp")
			server.Env = append(server.Env, "OPENAI_API_KEY=")
			session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: server}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close() }()
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
				Name:      "get_youtube_transcript",
				Arguments: map[string]any{"url": url, "include_timestamps": true, "include_metadata": true},
			})
			if err != nil || res.IsError {
				t.Fatalf("offline transcript: result=%v err=%v", res, err)
			}
			var result struct {
				Transcript, Source, Status string
				Metadata                   tldw.VideoMetadata
			}
			data, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &result); err != nil || result.Status != "ready" ||
				result.Source != "captions" || result.Transcript != strings.TrimSpace(out) {
				t.Fatalf("transcript mismatch: %s (%v)", data, err)
			}
			chapters := result.Metadata.Chapters
			if len(chapters) != 1 || chapters[0].Title != "Details" || chapters[0].StartTime != 60 || chapters[0].EndTime != 120 {
				t.Fatalf("chapters lost: %s", data)
			}
		})
	}
}
