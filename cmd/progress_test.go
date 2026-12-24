//go:build darwin || linux

package cmd

import (
	"io"
	"os"
	"testing"

	"github.com/creack/pty"
	"github.com/rtzll/tldw/internal"
)

func TestSummarySpinnerOnlyOnInteractiveDiagnostics(t *testing.T) {
	master, terminal, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = master.Close(); _ = terminal.Close() }()
	reader, pipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = pipe.Close() }()

	for _, tc := range []struct {
		name   string
		output io.Writer
		term   string
		config internal.Config
		want   bool
	}{
		{name: "terminal", output: terminal, term: "xterm", want: true},
		{name: "pipe", output: pipe, term: "xterm"},
		{name: "non-file", output: io.Discard, term: "xterm"},
		{name: "dumb", output: terminal, term: "dumb"},
		{name: "quiet", output: terminal, term: "xterm", config: internal.Config{Quiet: true}},
		{name: "verbose", output: terminal, term: "xterm", config: internal.Config{Verbose: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			progress := newSummaryProgress(&tc.config, "Working", tc.output)
			defer progress.finish()
			progress.update("Summarizing")
			if (progress.bar != nil) != tc.want {
				t.Fatalf("spinner enabled = %t, want %t", progress.bar != nil, tc.want)
			}
		})
	}
}
