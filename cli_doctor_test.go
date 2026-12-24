package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDoctor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "empty-bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	install := func(name string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("not a real program"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, key string, args ...string) map[string]string {
		t.Helper()
		cmd := cliCommand(t, dir, append([]string{"doctor", "--json"}, args...)...)
		cmd.Env = append(cmd.Env, "OPENAI_API_KEY="+key)
		out, diag, code := runCLI(t, cmd)
		if strings.Contains(out+diag, "private-value") {
			t.Fatal("doctor disclosed a secret")
		}
		var rows []struct{ Name, Status, Message string }
		if err := json.Unmarshal([]byte(out), &rows); err != nil || code != want || diag != "" {
			t.Fatalf("%v: exit %d: stdout=%q stderr=%q", args, code, out, diag)
		}
		status := map[string]string{}
		for _, row := range rows {
			if row.Name == "" || row.Message == "" || status[row.Name] != "" {
				t.Fatalf("invalid check: %+v", row)
			}
			status[row.Name] = row.Status
		}
		return status
	}
	if got := run(1, ""); got["yt-dlp"] != "fail" || got["OpenAI key"] != "info" {
		t.Fatal(got)
	}
	install("yt-dlp")
	if got := run(0, ""); got["yt-dlp"] != "ok" || got["ffmpeg"] != "warn" || got["transcripts"] != "info" {
		t.Fatal(got)
	}
	config := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(config, []byte("mcp_allow_paid_transcription=true\ntranscription_backend='hex'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := run(0, "", "--mcp"); got["hex"] != "" || got["OpenAI key"] != "" {
		t.Fatalf("trusted working-directory config: %v", got)
	}
	if got := run(1, ""); got["hex"] != "fail" || got["OpenAI key"] != "info" {
		t.Fatal(got)
	}
	explicit := []string{"--mcp", "--config", config}
	if got := run(1, "", explicit...); got["hex"] != "fail" || got["ffprobe"] != "fail" || got["OpenAI key"] != "fail" {
		t.Fatal(got)
	}
	for _, name := range []string{"ffmpeg", "ffprobe", "hex"} {
		install(name)
	}
	if got := run(0, "private-value", explicit...); got["hex"] != "ok" || got["OpenAI key"] != "ok" {
		t.Fatal(got)
	}
	if err := os.WriteFile(config, []byte("openai_api_key='private-value"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := run(1, ""); got["config"] != "fail" || got["yt-dlp"] != "ok" {
		t.Fatal(got)
	}
	for _, name := range []string{"data", "config", "cache"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("doctor created %s: %v", name, err)
		}
	}
}

func TestDoctorReportsAllProblems(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "data"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := cliCommand(t, dir, "doctor")
	cmd.Env = append(cmd.Env, "TLDW_TRANSCRIPTION_BACKEND=unsupported", "TLDW_SUMMARY_TIMEOUT=-1s")
	out, diag, code := runCLI(t, cmd)
	if code != 1 || diag != "" {
		t.Fatalf("exit %d: %s", code, diag)
	}
	for _, want := range []string{"Install yt-dlp", "Choose hex or off", "summary_timeout", "Check the directory path"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}
