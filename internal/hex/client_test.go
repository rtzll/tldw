package hex_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rtzll/tldw/internal/hex"
)

type runnerStub struct {
	name   string
	args   []string
	output []byte
	err    error
	onRun  func()
}

func (r *runnerStub) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.name = name
	r.args = slices.Clone(args)
	if r.onRun != nil {
		r.onRun()
	}
	return r.output, r.err
}

func TestTranscribeReturnsTranscriptAndPassesExactArguments(t *testing.T) {
	runner := &runnerStub{output: []byte(`{"status":"transcript","text":"Hello from Hex"}`)}
	client := hex.New(runner)

	got, err := client.Transcribe(t.Context(), "-leading-dash.mp3")
	if err != nil {
		t.Fatalf("Transcribe() error = %v", err)
	}
	if got != "Hello from Hex" {
		t.Fatalf("Transcribe() = %q, want %q", got, "Hello from Hex")
	}
	wantArgs := []string{"transcribe", "--json", "--", "-leading-dash.mp3"}
	if runner.name != "hex" || !slices.Equal(runner.args, wantArgs) {
		t.Fatalf("command = %s %v, want hex %v", runner.name, runner.args, wantArgs)
	}
}

func FuzzHexResponse(f *testing.F) {
	f.Add(`{"status":"transcript","text":"Hello"}`, false)
	f.Add(`{"status":"transcript","text":"partial"}`, true)
	f.Add(`{"status":"error","code":"model_missing"}`, true)
	f.Add(`{"text":"incomplete"`, false)
	f.Fuzz(func(t *testing.T, output string, failed bool) {
		runner := &runnerStub{output: []byte(output)}
		if failed {
			runner.err = errors.New("command failed")
		}
		text, err := hex.New(runner).Transcribe(t.Context(), "audio.mp3")
		if err != nil {
			if text != "" {
				t.Fatal("returned partial text on failure")
			}
			return
		}
		if failed || strings.TrimSpace(text) == "" || strings.TrimSpace(text) != text {
			t.Fatalf("accepted invalid transcript: %q", text)
		}
	})
}

func TestTranscribeErrors(t *testing.T) {
	runErr := errors.New("exit status 1")
	for _, tc := range []struct {
		name     string
		output   string
		runErr   error
		wantErr  error
		wantText string
	}{
		{
			name:     "structured backend error",
			output:   `{"status":"error","code":"model_missing","message":"download model first"}`,
			runErr:   runErr,
			wantText: "backend reported model_missing: download model first",
		},
		{
			name:    "unstructured command failure",
			output:  "segmentation fault",
			runErr:  runErr,
			wantErr: runErr,
		},
		{
			name:    "non-error JSON with command failure",
			output:  `{"status":"transcript","text":"ignored"}`,
			runErr:  runErr,
			wantErr: runErr,
		},
		{
			name:     "invalid JSON on zero exit",
			output:   `not json`,
			wantText: "reading Hex response",
		},
		{
			name:     "unexpected status on zero exit",
			output:   `{"status":"ok","text":"Hello"}`,
			wantText: "missing transcript in Hex response",
		},
		{
			name:     "blank transcript text",
			output:   `{"status":"transcript","text":"   \n\t "}`,
			wantText: "missing transcript in Hex response",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := hex.New(&runnerStub{output: []byte(tc.output), err: tc.runErr})
			got, err := client.Transcribe(t.Context(), "audio.mp3")
			if err == nil || got != "" {
				t.Fatalf("Transcribe() = %q, %v; want error", got, err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantText)
			}
		})
	}
}

func TestTranscribeReturnsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	runner := &runnerStub{
		output: []byte(`{"status":"error","code":"interrupted","message":"stopped"}`),
		err:    errors.New("signal: killed"),
		onRun:  cancel,
	}
	_, err := hex.New(runner).Transcribe(ctx, "audio.mp3")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
