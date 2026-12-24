package cmd

import (
	"context"
	"errors"
	"testing"

	"github.com/rtzll/tldw/internal"
)

func TestRootAcceptsBareVideoIDContainingCommandName(t *testing.T) {
	oldContext := rootCmd.Context()
	t.Cleanup(func() {
		rootCmd.SetContext(oldContext)
	})
	config := &internal.Config{ConfigDir: t.TempDir(), OpenAIAPIKey: "test", TLDRModel: internal.DefaultTLDRModel, Quiet: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rootCmd.SetContext(ctx)
	// The canceled request reaches the summary engine without making network calls.
	if err := summarize(rootCmd, "abcpDE12345", config); !errors.Is(err, context.Canceled) {
		t.Fatalf("valid video ID did not reach the engine: %v", err)
	}
}
