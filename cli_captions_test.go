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
    printf '%s\n' '{"id":"dQw4w9WgXcQ","display_id":"12345678901","formats":[{}],"title":"Example","channel":"Example channel","duration":120,"chapters":[{"title":"Details","start_time":60.5,"end_time":90}],"subtitles":{"en":[{"url":"https://example.org/en"}]}}' ;;
  *" --write-subs "*)
    while [ "$1" != "-o" ]; do shift; done
    printf '1\n00:00:58,000 --> 00:01:00,500\nIntro\n\n2\n00:01:05,000 --> 00:01:08,000\nHello world\n\n3\n00:01:30,000 --> 00:01:32,000\nOutro\n' > "$2.en.srt" ;;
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
			if code != 0 || diag != "" || out != "[00:58] Intro\n[01:05] Hello world\n[01:30] Outro\n" {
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
			call := func(name string, args map[string]any, dest any) {
				t.Helper()
				args["url"] = url
				res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
				if err != nil || res.IsError {
					t.Fatalf("offline %s: result=%v err=%v", name, res, err)
				}
				data, err := json.Marshal(res.StructuredContent)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, dest); err != nil {
					t.Fatal(err)
				}
			}

			var metadata tldw.VideoMetadata
			call("get_youtube_metadata", map[string]any{}, &metadata)
			want := tldw.VideoChapter{Title: "Details", StartTime: 60.5, EndTime: 90}
			if len(metadata.Chapters) != 1 || metadata.Chapters[0] != want {
				t.Fatalf("unexpected chapters: %+v", metadata.Chapters)
			}
			chapter := metadata.Chapters[0]
			var excerpt struct{ Transcript string }
			call("get_youtube_transcript", map[string]any{
				"start_time": chapter.StartTime, "end_time": chapter.EndTime,
			}, &excerpt)
			if excerpt.Transcript != "Hello world" {
				t.Fatalf("chapter transcript = %q", excerpt.Transcript)
			}

			// A range request must leave the entire cached transcript available.
			var full struct {
				Transcript, Source, Status string
				Metadata                   tldw.VideoMetadata
			}
			call("get_youtube_transcript", map[string]any{"include_timestamps": true, "include_metadata": true}, &full)
			if full.Status != "ready" || full.Source != "captions" || full.Transcript != strings.TrimSpace(out) {
				t.Fatalf("transcript mismatch: %+v", full)
			}
			if len(full.Metadata.Chapters) != 1 || full.Metadata.Chapters[0] != chapter {
				t.Fatalf("chapters lost: %+v", full.Metadata.Chapters)
			}
		})
	}
}
