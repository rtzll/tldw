package cmd

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/adrg/xdg"
	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
	mcpserver "github.com/rtzll/tldw/internal/mcp"
)

func newMCPCommand() *cobra.Command {
	mcpCmd := &cobra.Command{
		Use:   "mcp",
		Args:  arguments(cobra.NoArgs),
		Short: "Run minimal MCP server for TL;DW",
		Long: `Run a Model Context Protocol (MCP) server that exposes TL;DW functionality as tools.

The MCP server provides two video tools by default:
- get_youtube_metadata: Find video details and chapter times
- get_youtube_transcript: Read the full transcript or a time range from timed captions

For a chapter, pass its start_time and end_time in seconds to get_youtube_transcript.
With Hex enabled, full plain-text requests can fall back to local transcription.

To expose transcribe_video_paid, set mcp_allow_paid_transcription = true
in config.toml or pass --allow-paid-transcription. Requires an OpenAI API key.

Transport options:
- stdio (default): Standard MCP transport via stdin/stdout
- http: HTTP transport on specified host and port (use --host and --port to configure)`,
		Example: `  # Run MCP server with stdio transport (e.g. for Claude Desktop)
  tldw mcp

  # Run MCP server with HTTP transport on localhost port 8765
  tldw mcp --transport=http --host=127.0.0.1 --port=8765

  # Set up Claude Desktop integration
  tldw mcp setup-claude`,
		RunE: runMCP,
	}
	addTranscriptionBackendFlag(mcpCmd)
	mcpCmd.Flags().Bool("allow-paid-transcription", false, "Expose the paid OpenAI transcription tool to MCP clients")
	mcpCmd.Flags().String("transport", "stdio", "Transport protocol (stdio or http)")
	mcpCmd.Flags().String("host", "127.0.0.1", "Host for HTTP transport (only used with --transport=http)")
	mcpCmd.Flags().Int("port", 8765, "Port for HTTP transport (only used with --transport=http)")
	mcpCmd.AddCommand(newSetupClaudeCommand())
	return mcpCmd
}

func runMCP(cmd *cobra.Command, _ []string) error {
	config, err := readConfig(cmd, internal.InitMCPConfig)
	if err != nil {
		return err
	}
	if err := applyTranscriptionBackendFlag(cmd, config); err != nil {
		return err
	}
	if cmd.Flags().Changed("allow-paid-transcription") {
		config.MCPAllowPaidTranscription, _ = cmd.Flags().GetBool("allow-paid-transcription")
	}
	// MCP uses stdio protocol, so disable all UI output including spinners
	config.Verbose = false
	config.Quiet = true

	transport, _ := cmd.Flags().GetString("transport")
	host, _ := cmd.Flags().GetString("host")
	port, _ := cmd.Flags().GetInt("port")
	if transport != "http" && transport != "stdio" {
		return usageError{fmt.Errorf("invalid transport %q: use stdio or http", transport)}
	}
	if transport == "http" && (port < 0 || port > 65535) {
		return usageError{fmt.Errorf("invalid port %d: use 0 through 65535", port)}
	}
	if host == "" {
		host = "127.0.0.1"
	}

	var options []mcpserver.Option
	if config.MCPAllowPaidTranscription {
		if err := internal.ValidateOpenAIAPIKey(config.OpenAIAPIKey); err != nil {
			return fmt.Errorf("enabling paid MCP transcription: %w", err)
		}
		options = append(options, mcpserver.WithPaidTranscription())
	}

	path := os.Getenv("TLDW_TRACE_LOG")
	if path == "" && config.MCPLogEnabled {
		path = filepath.Join(config.CacheDir, "mcp.log")
	}
	return withTracing(cmd.Context(), cmd.ErrOrStderr(), path, func(tracer trace.Tracer, output io.Writer) error {
		app, err := newVideoLibrary(config, io.Discard, mediaBackends{
			openAI: config.MCPAllowPaidTranscription, hex: config.TranscriptionBackend == "hex",
		})
		if err != nil {
			return fmt.Errorf("building application: %w", err)
		}
		logger := slog.New(slog.NewJSONHandler(output, nil)).With("service.version", version)
		return mcpserver.NewMCPServer(app, version, logger, tracer, options...).Start(cmd.Context(), transport, host, port)
	})
}

func newSetupClaudeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "setup-claude",
		Args:  arguments(cobra.NoArgs),
		Short: "Configure Claude Desktop to use TL;DW MCP server",
		Long: `Automatically configure Claude Desktop to use TL;DW as an MCP server.

This command will:
- Detect Claude Desktop installation and config location
- Add TL;DW MCP server configuration to claude_desktop_config.json
- Preserve existing MCP server configurations
- Set appropriate XDG environment variables for the current platform`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := setupClaudeDesktop(); err != nil {
				return err
			}
			quiet, _ := cmd.Flags().GetBool("quiet")
			if !quiet {
				cmd.PrintErrln("Configured the TL;DW MCP server. Restart Claude Desktop to use it.")
			}
			return nil
		},
	}
}

type mcpServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// setupClaudeDesktop implements the setup-claude subcommand
func setupClaudeDesktop() error {
	// Get the path to the current binary
	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("getting executable path: %w", err)
	}

	// Only resolve symlinks if not running from Homebrew
	// This preserves the Homebrew symlink path which will always point to latest version
	if !strings.Contains(execPath, "/Cellar/") && !strings.Contains(execPath, "/homebrew/") {
		execPath, err = filepath.EvalSymlinks(execPath)
		if err != nil {
			return fmt.Errorf("resolving executable path: %w", err)
		}
	}

	// Get Claude Desktop config path
	configPath, err := getClaudeDesktopConfigPath()
	if err != nil {
		return fmt.Errorf("getting Claude Desktop config path: %w", err)
	}

	// Get XDG base paths so internal config can add tldw
	paths := map[string]string{
		"HOME":            xdg.Home,
		"XDG_DATA_HOME":   xdg.DataHome,
		"XDG_CONFIG_HOME": xdg.ConfigHome,
		"XDG_CACHE_HOME":  xdg.CacheHome,
	}

	if err := updateClaudeDesktopConfig(configPath, mcpServerConfig{
		Command: execPath,
		Args:    []string{"mcp"},
		Env:     paths,
	}); err != nil {
		return err
	}

	return nil
}

// getClaudeDesktopConfigPath returns the platform-specific config path for Claude Desktop
func getClaudeDesktopConfigPath() (string, error) {
	var configPath string

	switch runtime.GOOS {
	case "darwin":
		// macOS: ~/Library/Application Support/Claude/claude_desktop_config.json
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		configPath = filepath.Join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json")

	case "windows":
		// Windows: %APPDATA%/Claude/claude_desktop_config.json
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return "", fmt.Errorf("APPDATA environment variable not set")
		}
		configPath = filepath.Join(appData, "Claude", "claude_desktop_config.json")

	case "linux":
		// Linux: ~/.config/Claude/claude_desktop_config.json
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		configPath = filepath.Join(homeDir, ".config", "Claude", "claude_desktop_config.json")

	default:
		return "", fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}

	return configPath, nil
}
