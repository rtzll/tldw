package cmd

import (
	"context"
	"errors"
	"testing"

	"github.com/rtzll/tldw/internal"
)

func TestRootAcceptsBareVideoIDContainingCommandName(t *testing.T) {
	rootCmd := newRootCommand()
	config := &internal.Config{ConfigDir: t.TempDir(), OpenAIAPIKey: "test", TLDRModel: internal.DefaultTLDRModel, Quiet: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rootCmd.SetContext(ctx)
	// The canceled request reaches the summary engine without making network calls.
	if err := summarize(rootCmd, "abcpDE12345", config); !errors.Is(err, context.Canceled) {
		t.Fatalf("valid video ID did not reach the engine: %v", err)
	}
}

func TestCommandFlagsAreIsolatedBetweenInvocations(t *testing.T) {
	t.Parallel()
	first := newRootCommand("mcp", "--allow-paid-transcription", "--quiet", "--transport=http", "extra")
	executed, err := first.ExecuteContextC(t.Context())
	if err == nil || !executed.Flags().Changed("allow-paid-transcription") || !first.PersistentFlags().Changed("quiet") {
		t.Fatalf("expected flags parsed before argument validation: %v", err)
	}
	second := newRootCommand()
	server, _, err := second.Find([]string{"mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if server.Flags().Changed("allow-paid-transcription") || server.Flags().Changed("transport") || second.PersistentFlags().Changed("quiet") {
		t.Fatal("MCP flags leaked into a fresh command tree")
	}
}
