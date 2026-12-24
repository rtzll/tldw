package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/store"
	"github.com/rtzll/tldw/internal/tldw"
)

// Re-exec the test binary through the production entry point to observe the
// actual process exit status and file descriptors. Each case gets fresh XDG dirs.
func TestMain(m *testing.M) {
	if os.Getenv("TLDW_TEST_CLI") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func cliCommand(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	c := exec.CommandContext(ctx, exe, args...)
	c.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TLDW_") && !strings.HasPrefix(kv, "OPENAI_") && !strings.HasPrefix(kv, "OTEL_") && !strings.HasPrefix(kv, "PATH=") {
			c.Env = append(c.Env, kv)
		}
	}
	c.Env = append(c.Env, "TLDW_TEST_CLI=1", "PATH="+filepath.Join(dir, "empty-bin"), "OPENAI_API_KEY=test", "OPENAI_BASE_URL=http://127.0.0.1:1", "HOME="+dir,
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"), "XDG_DATA_HOME="+filepath.Join(dir, "data"), "XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"GORACE=atexit_sleep_ms=0")
	return c
}

func runCLI(t *testing.T, c *exec.Cmd) (stdout, stderr string, code int) {
	t.Helper()
	var out, diag bytes.Buffer
	c.Stdout, c.Stderr = &out, &diag
	err := c.Run()
	if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited {
		t.Fatal(err)
	}
	return out.String(), diag.String(), c.ProcessState.ExitCode()
}

func TestCLIErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args   []string
		code   int
		reason string
	}{
		{[]string{"stats", "--json", "--period", "never"}, 2, "invalid_arguments"},
		{[]string{"cache", "prune", "--apply", "--json", "--older-than", "0d"}, 2, "invalid_arguments"},
		{[]string{"cache", "prune", "--older-than=-2h"}, 2, ""},
		{[]string{"cache", "prune", "--older-than=999999999d"}, 2, ""},
		{[]string{"stats", "--unknown", "--json"}, 2, "invalid_arguments"},
		{[]string{"doctor", "--unknown", "--json"}, 2, "invalid_arguments"},
		{[]string{"doctor", "extra"}, 2, ""},
		{[]string{"stats", "--json", "--config", "missing.toml"}, 1, "operation_failed"},
		{[]string{"metadata", "nonsense"}, 2, "invalid_arguments"},
		{[]string{"transcribe"}, 2, ""},
		{[]string{"dQw4w9WgXcQ", "--timestamps"}, 2, ""},
		{[]string{"PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq", "--timestamps"}, 2, ""},
		{[]string{"PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq", "--playlist-token-budget=0"}, 2, ""},
		{[]string{"PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq", "--playlist-max-requests=257"}, 2, ""},
		{[]string{"dQw4w9WgXcQ", "--playlist-max-requests=1"}, 2, ""},
		{[]string{"mcp", "--transport", "unknown"}, 2, ""},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()
			out, diag, code := runCLI(t, cliCommand(t, t.TempDir(), tc.args...))
			if code != tc.code || out != "" || diag == "" {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out, diag)
			}
			if tc.reason != "" {
				var doc struct{ Status, Reason, Message string }
				if err := json.Unmarshal([]byte(diag), &doc); err != nil || doc.Reason != tc.reason || doc.Status == "" || doc.Message == "" {
					t.Fatalf("stderr=%q error=%v", diag, err)
				}
			}
		})
	}
}

func TestLocalCommandsLeaveConfigDirectoryUntouched(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"paths"}, {"stats"}, {"cache", "stats"}, {"cache", "prune"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			cmd := cliCommand(t, dir, args...)
			cmd.Env = append(cmd.Env, "TLDW_TRANSCRIPTION_BACKEND=unsupported", "TLDW_SUMMARY_TIMEOUT=-1s")
			if out, diag, code := runCLI(t, cmd); code != 0 || out == "" || diag != "" {
				t.Fatalf("exit %d: stdout=%q stderr=%q", code, out, diag)
			}
			if _, err := os.Stat(filepath.Join(dir, "config")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected config directory: %v", err)
			}
			// A regular file in place of the config directory prevents writes even as root.
			if err := os.WriteFile(filepath.Join(dir, "config"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "custom.toml"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			cmd = cliCommand(t, dir, append(args, "--config", "custom.toml")...)
			if out, diag, code := runCLI(t, cmd); code != 0 || out == "" || diag != "" {
				t.Fatalf("blocked config directory: exit %d: stdout=%q stderr=%q", code, out, diag)
			}
		})
	}
}

func TestSummaryInstallsMissingDefaultsAndPreservesEdits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run := func() {
		t.Helper()
		cmd := cliCommand(t, dir, "abcpDE12345")
		cmd.Env = append(cmd.Env, "OPENAI_API_KEY=")
		if out, diag, code := runCLI(t, cmd); code != 1 || out != "" || !strings.Contains(diag, "API key is required") {
			t.Fatalf("exit %d: stdout=%q stderr=%q", code, out, diag)
		}
	}
	run()
	configDir := filepath.Join(dir, "config", "tldw")
	for _, name := range []string{"config.toml", "prompt.txt"} {
		data, err := os.ReadFile(filepath.Join(configDir, name))
		if err != nil || len(data) == 0 {
			t.Fatalf("missing default %s: %v", name, err)
		}
	}
	prompt := filepath.Join(configDir, "prompt.txt")
	if err := os.WriteFile(prompt, []byte("Custom: {{.Transcript}}"), 0600); err != nil {
		t.Fatal(err)
	}
	run()
	if data, err := os.ReadFile(prompt); err != nil || string(data) != "Custom: {{.Transcript}}" {
		t.Fatalf("custom prompt changed: %q, %v", data, err)
	}
}

func TestCLICacheCommands(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache", "tldw")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cache, "dQw4w9WgXcQ.mp3")
	if err := os.WriteFile(path, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := cliCommand(t, dir, append([]string{"cache"}, args...)...)
		cmd.Env = append(cmd.Env, "OPENAI_API_KEY=")
		out, diag, code := runCLI(t, cmd)
		if code != 0 || diag != "" {
			t.Fatalf("%v: exit %d: %s", args, code, diag)
		}
		return out
	}
	if out := run("prune"); !strings.Contains(out, "Preview: 1 audio") || !strings.Contains(out, filepath.Base(path)) {
		t.Fatalf("preview = %q", out)
	}
	var stats store.CacheStats
	if err := json.Unmarshal([]byte(run("stats", "--json")), &stats); err != nil || stats.Audio.Bytes != 5 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	var result store.PruneResult
	if err := json.Unmarshal([]byte(run("prune", "--apply", "--older-than", "48h", "--json")), &result); err != nil || result.Preview || result.Bytes != 5 {
		t.Fatalf("prune=%+v err=%v", result, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected file removal, got %v", err)
	}
	if out := run("stats"); !strings.Contains(out, "Total") || strings.Contains(out, "5 bytes") {
		t.Fatalf("stats = %q", out)
	}
}

func TestMCPPaidTranscriptionOptIn(t *testing.T) {
	t.Parallel()
	const id = "dQw4w9WgXcQ"
	for _, tc := range []struct {
		name       string
		configPath string
		env        string
		flags      []string
		enabled    bool
	}{
		{name: "key alone"},
		{name: "working directory ignored", configPath: "config.toml"},
		{name: "user config", configPath: "config/tldw/config.toml", enabled: true},
		{name: "explicit config", configPath: "custom.toml", flags: []string{"--config", "custom.toml"}, enabled: true},
		{name: "environment", env: "true", enabled: true},
		{name: "environment disables config", configPath: "config/tldw/config.toml", env: "false"},
		{name: "flag overrides environment", env: "false", flags: []string{"--allow-paid-transcription"}, enabled: true},
		{name: "negative flag", env: "true", flags: []string{"--allow-paid-transcription=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tc.configPath != "" {
				path := filepath.Join(dir, tc.configPath)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("mcp_allow_paid_transcription = true\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cache := store.NewFile(filepath.Join(dir, "data", "tldw", "transcripts"))
			if err := cache.SaveMetadata(id, &tldw.VideoMetadata{Channel: "Example"}); err != nil {
				t.Fatal(err)
			}
			cmd := cliCommand(t, dir, append([]string{"mcp"}, tc.flags...)...)
			cmd.Env = append(cmd.Env, "TLDW_MCP_ALLOW_PAID_TRANSCRIPTION="+tc.env, "TLDW_SUMMARY_TIMEOUT=-1s")
			if !tc.enabled {
				cmd.Env = append(cmd.Env, "TLDW_TRANSCRIPTION_TIMEOUT=-1s")
			}
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close() }()
			list, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var advertised bool
			for _, tool := range list.Tools {
				if tool.Name == "transcribe_video_paid" {
					advertised = true
				}
			}
			if advertised != tc.enabled {
				t.Fatalf("paid tool advertised=%v, want %v", advertised, tc.enabled)
			}
			if tc.configPath == "" {
				if _, err := os.Stat(filepath.Join(dir, "config")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("MCP created default files: %v", err)
				}
			}
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
				Name: "get_youtube_transcript", Arguments: map[string]any{"url": id},
			})
			if err != nil || !res.IsError {
				t.Fatalf("missing captions: result=%v err=%v", res, err)
			}
			output, _ := res.StructuredContent.(map[string]any)
			wantStatus := "unavailable"
			if tc.enabled {
				wantStatus = "approval_required"
			}
			data, _ := json.Marshal(res)
			if output["status"] != wantStatus || output["reason"] != "captions_unavailable" ||
				(output["next_tool"] == "transcribe_video_paid") != tc.enabled ||
				bytes.Contains(data, []byte("transcribe_video_paid")) != tc.enabled {
				t.Fatalf("missing caption guidance: %s", data)
			}
		})
	}
}

func TestMCPPaidOptInRequiresKey(t *testing.T) {
	t.Parallel()
	cmd := cliCommand(t, t.TempDir(), "mcp", "--allow-paid-transcription")
	cmd.Env = append(cmd.Env, "OPENAI_API_KEY=")
	if out, diag, code := runCLI(t, cmd); code != 1 || out != "" || !strings.Contains(diag, "API key is required") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, diag)
	}
}

func TestIncompleteSummaryFailsWithoutWritingPartialOutput(t *testing.T) {
	t.Parallel()
	const id = "dQw4w9WgXcQ"
	for _, tc := range []struct{ reason, content, diagnostic string }{
		{"length", "Partial text", "truncated"},
		{"stop", " \n", "empty summary"},
		{"content_filter", "Filtered text", "did not complete"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			dir := t.TempDir()
			cache := store.NewFile(filepath.Join(dir, "data", "tldw", "transcripts"))
			transcript, err := tldw.NewCaptionTranscript(id, tldw.CaptionTrack{Language: "en", Direct: true}, "Caption", nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := cache.SaveTranscript(transcript); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"finish_reason": tc.reason, "message": map[string]string{"role": "assistant", "content": tc.content},
				}}})
			}))
			defer server.Close()
			c := cliCommand(t, dir, id, "--quiet")
			c.Env = append(c.Env, "OPENAI_BASE_URL="+server.URL)
			out, diag, code := runCLI(t, c)
			if code != 1 || out != "" || !strings.Contains(diag, tc.diagnostic) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out, diag)
			}
		})
	}
}

func TestStatsOnlyNeedsTheConfiguredMetadataDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	config := []byte("transcripts_dir = 'library'\nsummary_timeout = '-1s'\ntranscription_timeout = '-1s'\n")
	if err := os.WriteFile(filepath.Join(dir, "custom.toml"), config, 0600); err != nil {
		t.Fatal(err)
	}
	cache := store.NewFile(filepath.Join(dir, "library"))
	if err := cache.SaveMetadata("dQw4w9WgXcQ", &tldw.VideoMetadata{Duration: 42}); err != nil {
		t.Fatal(err)
	}
	cmd := cliCommand(t, dir, "stats", "--json", "--config", "custom.toml")
	cmd.Env = append(cmd.Env, "OPENAI_API_KEY=")
	out, diag, code := runCLI(t, cmd)
	var report tldw.StatsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || code != 0 || diag != "" || report.VideoCount != 1 || report.DurationSeconds != 42 {
		t.Fatalf("stats: %d %q %q", code, out, diag)
	}
}

func TestStatsDistinguishesEmptyFromPartial(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out, diag, code := runCLI(t, cliCommand(t, dir, "stats", "--json"))
	if code != 0 || diag != "" || !strings.Contains(out, `"video_count": 0`) {
		t.Fatalf("empty: %d %q %q", code, out, diag)
	}
	cache := filepath.Join(dir, "data", "tldw", "transcripts")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"dQw4w9WgXcQ.meta.json": `{"duration":42}`, "tAP1eZYEuKA.meta.json": "invalid"} {
		if err := os.WriteFile(filepath.Join(cache, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, diag, code = runCLI(t, cliCommand(t, dir, "stats", "--json"))
	var doc struct {
		Count      int     `json:"video_count"`
		Duration   float64 `json:"duration_seconds"`
		Incomplete bool
		Warnings   []string
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 1 || diag != "" || doc.Count != 1 || doc.Duration != 42 || !doc.Incomplete || len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "tAP1eZYEuKA") {
		t.Fatalf("partial: %d %q %q", code, out, diag)
	}
	out, diag, code = runCLI(t, cliCommand(t, dir, "stats", "-q"))
	if code != 1 || !strings.Contains(out, "1 unique video") || !strings.Contains(diag, "Incomplete stats:") {
		t.Fatalf("text: %d %q %q", code, out, diag)
	}
}

func TestCLIFileExports(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const id = "dQw4w9WgXcQ"
	cache := store.NewFile(filepath.Join(dir, "data", "tldw", "transcripts"))
	track := tldw.CaptionTrack{Language: "en", Direct: true}
	if err := cache.SaveMetadata(id, &tldw.VideoMetadata{
		Title:            "Example",
		Channel:          "Example Channel",
		HasCaptions:      true,
		CaptionLanguages: []string{"en"},
		CaptionTracks:    []tldw.CaptionTrack{track},
	}); err != nil {
		t.Fatal(err)
	}
	transcript, err := tldw.NewCaptionTranscript(id, track, "", []tldw.TranscriptSegment{{Start: 65, Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveTranscript(transcript); err != nil {
		t.Fatal(err)
	}
	timed := cliCommand(t, dir, "transcribe", id, "--timestamps", "--allow-paid-transcription", "--transcription-backend=hex")
	timed.Env = append(timed.Env, "TLDW_TRANSCRIPTION_TIMEOUT=-1s", "TLDW_SUMMARY_TIMEOUT=-1s")
	if out, diag, code := runCLI(t, timed); code != 0 || out != "[01:05] hello\n" {
		t.Fatalf("timestamps: %d %q %q", code, out, diag)
	}
	for _, name := range []string{"metadata", "transcribe"} {
		t.Run(name, func(t *testing.T) {
			cmd := cliCommand(t, dir, name, id, "-o", "-")
			cmd.Env = append(cmd.Env, "OPENAI_API_KEY=", "TLDW_SUMMARY_TIMEOUT=-1s", "TLDW_TRANSCRIPTION_TIMEOUT=-1s")
			out, diag, code := runCLI(t, cmd)
			if code != 0 || diag != "" || out == "" {
				t.Fatalf("stdout: %d %q %q", code, out, diag)
			}
			if name == "metadata" && (!json.Valid([]byte(out)) || !strings.Contains(out, `"Example"`)) || name == "transcribe" && out != "hello\n" {
				t.Fatalf("unexpected stdout %q", out)
			}
			dest := filepath.Join(dir, name+".out")
			for i, flags := range [][]string{nil, nil, {"--force"}} {
				args := append([]string{name, id, "-o", dest}, flags...)
				stdout, stderr, exit := runCLI(t, cliCommand(t, dir, args...))
				if stdout != "" || i != 1 && (exit != 0 || stderr != "") || i == 1 && (exit != 1 || !strings.Contains(stderr, "--force")) {
					t.Fatalf("export %d: %d %q %q", i, exit, stdout, stderr)
				}
			}
			data, err := os.ReadFile(dest)
			if err != nil || string(data) != strings.TrimSuffix(out, "\n") {
				t.Fatalf("file %q, err %v", data, err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "-")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected file named dash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exports created a config directory: %v", err)
	}
}

func TestTimeoutValidationForRequestedWork(t *testing.T) {
	t.Parallel()
	const id = "dQw4w9WgXcQ"
	for _, args := range [][]string{{id}, {"transcribe", id, "--allow-paid-transcription"}, {"transcribe", id, "--transcription-backend=hex"}} {
		cmd := cliCommand(t, t.TempDir(), args...)
		cmd.Env = append(cmd.Env, "TLDW_SUMMARY_TIMEOUT=-1s", "TLDW_TRANSCRIPTION_TIMEOUT=-1s")
		want := "transcription timeout must not be negative"
		if args[0] == id {
			want = "configuring OpenAI adapter: timeout must not be negative"
		}
		if out, diag, code := runCLI(t, cmd); code != 1 || out != "" || !strings.Contains(diag, want) {
			t.Fatalf("%v: exit %d: stdout=%q stderr=%q", args, code, out, diag)
		}
	}
}

func TestFailedRefreshPreservesExportAndMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const id = "dQw4w9WgXcQ"
	cache := store.NewFile(filepath.Join(dir, "data", "tldw", "transcripts"))
	if err := cache.SaveMetadata(id, &tldw.VideoMetadata{Title: "Saved title", Channel: "Example"}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "metadata.json")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	out, diag, code := runCLI(t, cliCommand(t, dir, "metadata", id, "--refresh", "-o", file, "--force"))
	if code != 1 || out != "" || !json.Valid([]byte(diag)) || !strings.Contains(diag, "yt-dlp") {
		t.Fatalf("refresh: exit %d: %q %q", code, out, diag)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "original" {
		t.Fatalf("overwrote export: %q, %v", data, err)
	}
	out, diag, code = runCLI(t, cliCommand(t, dir, "metadata", id))
	if code != 0 || diag != "" || !strings.Contains(out, "Saved title") {
		t.Fatalf("lost cached metadata: exit %d: %q %q", code, out, diag)
	}
}

func TestDiscoveryWorksBeforeConfiguration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var version string
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--version"}, "tldw "}, {[]string{"version"}, "tldw "},
		{[]string{"--help"}, "<video-or-playlist-id-or-url>"}, {[]string{"help", "transcribe"}, "<video-id-or-url>"},
		{[]string{"metadata", "--help"}, "--force"},
		{[]string{"doctor", "--help"}, "--mcp"},
	} {
		args := append([]string{"--config", "unreadable.toml"}, tc.args...)
		out, diag, code := runCLI(t, cliCommand(t, dir, args...))
		if code != 0 || diag != "" || !strings.Contains(out, tc.want) {
			t.Fatalf("%v: %d %q %q", tc.args, code, out, diag)
		}
		if tc.want == "tldw " {
			if version != "" && version != out {
				t.Fatalf("version mismatch %q %q", version, out)
			}
			version = out
		}
	}
	for _, args := range [][]string{{"version", "extra"}, {"paths", "extra"}, {"mcp", "extra"}, {"mcp", "setup-claude", "extra"}} {
		out, _, code := runCLI(t, cliCommand(t, dir, args...))
		if out != "" || code != 2 {
			t.Fatalf("%v: %d %q", args, code, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "config")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discovery created a config directory: %v", err)
	}
}
