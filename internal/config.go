package internal

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrg/xdg"
	"github.com/rtzll/tldw/internal/atomicfile"
	"github.com/spf13/viper"
)

// Config holds application settings
type Config struct {
	// User configurable settings
	TLDRModel                 string
	TranscriptsDir            string
	SummaryTimeout            time.Duration
	TranscriptionTimeout      time.Duration
	TranscriptionBackend      string
	Verbose                   bool
	Quiet                     bool
	OpenAIAPIKey              string
	Prompt                    string
	MCPLogEnabled             bool
	MCPAllowPaidTranscription bool

	// Fixed XDG paths (not configurable)
	ConfigDir string
	DataDir   string
	CacheDir  string
	TempDir   string
}

//go:embed config.toml prompt.txt
var defaultFS embed.FS

// DefaultTLDRModel is used for summaries when no model is configured.
const DefaultTLDRModel = "gpt-6-luna"

// TranscriptionUploadLimit is the maximum file size accepted by the OpenAI audio transcriptions API (25 MiB)
const TranscriptionUploadLimit int64 = 25 << 20

// ensureDefaultFile checks if a file exists in the specified directory
// and creates it from the embedded default if it doesn't exist
func ensureDefaultFile(configDir, embedFilename, description string) error {
	filePath := filepath.Join(configDir, embedFilename)

	if _, err := os.Stat(filePath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking default %s: %w", description, err)
	}

	// Make sure the config directory exists
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	// Read the embedded default file
	defaultContent, err := defaultFS.ReadFile(embedFilename)
	if err != nil {
		return fmt.Errorf("reading embedded default %s: %w", description, err)
	}

	// Write the default file to the specified directory
	if err := atomicfile.Create(filePath, defaultContent, 0600); os.IsExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("writing default %s: %w", description, err)
	}

	return nil
}

// EnsureDefaultConfig checks if a config file exists in the XDG config directory
// and creates it from the embedded default if it doesn't exist
func EnsureDefaultConfig(configDir string) error {
	return ensureDefaultFile(configDir, "config.toml", "configuration")
}

// EnsureDefaultPrompt checks if a prompt.txt file exists in the XDG config directory
// and creates it from the embedded default if it doesn't exist
func EnsureDefaultPrompt(configDir string) error {
	return ensureDefaultFile(configDir, "prompt.txt", "prompt template")
}

// InitConfig initializes Viper and loads configuration
func InitConfig(configFile string) (*Config, error) {
	return initConfig(configFile, true)
}

// InitMCPConfig only trusts the user's configuration or an explicit --config.
// Starting a server in a project directory must not opt it into paid work.
func InitMCPConfig(configFile string) (*Config, error) {
	return initConfig(configFile, false)
}

func initConfig(configFile string, searchWorkingDir bool) (*Config, error) {
	// XDG standard directories
	configDir := filepath.Join(xdg.ConfigHome, "tldw")
	dataDir := filepath.Join(xdg.DataHome, "tldw")
	cacheDir := filepath.Join(xdg.CacheHome, "tldw")

	// directories for transcripts and temp files
	transcriptsDir := filepath.Join(dataDir, "transcripts")
	tempDir := filepath.Join(cacheDir, "temp_chunks")

	// Initialize viper
	v := viper.New()

	// Set default values for configurable settings.
	v.SetDefault("tldr_model", DefaultTLDRModel)
	v.SetDefault("transcripts_dir", transcriptsDir)
	v.SetDefault("summary_timeout", 2*time.Minute)
	v.SetDefault("transcription_timeout", 10*time.Minute)
	v.SetDefault("transcription_backend", "")
	v.SetDefault("verbose", false)
	v.SetDefault("quiet", false)
	v.SetDefault("prompt", "") // empty => use default prompt template
	v.SetDefault("mcp_log_enabled", false)
	v.SetDefault("mcp_allow_paid_transcription", false)

	// Set config name and paths.
	if configFile != "" {
		v.SetConfigFile(configFile)
	} else {
		v.SetConfigName("config")
		v.SetConfigType("toml")
		v.AddConfigPath(configDir)
		if searchWorkingDir {
			v.AddConfigPath(".")
		}
	}

	// Environment variables.
	v.SetEnvPrefix("TLDW")
	v.AutomaticEnv()
	// Special case for OpenAI API Key - check both Viper and direct env var.
	_ = v.BindEnv("openai_api_key", "OPENAI_API_KEY")

	// Special case for MCP logging - check environment variable.
	_ = v.BindEnv("mcp_log_enabled", "TLDW_MCP_LOG")

	// Read config file.
	if err := v.ReadInConfig(); err != nil {
		if configFile != "" {
			return nil, fmt.Errorf("reading config file %q: %w", configFile, err)
		}
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("reading config file %q: %w", v.ConfigFileUsed(), err)
		}
	}

	model := v.GetString("tldr_model")
	if strings.TrimSpace(model) == "" {
		model = DefaultTLDRModel
	}

	// Create config struct from viper
	config := &Config{
		// User configurable settings.
		TLDRModel:                 model,
		TranscriptsDir:            v.GetString("transcripts_dir"),
		SummaryTimeout:            v.GetDuration("summary_timeout"),
		TranscriptionTimeout:      v.GetDuration("transcription_timeout"),
		TranscriptionBackend:      v.GetString("transcription_backend"),
		Verbose:                   v.GetBool("verbose"),
		Quiet:                     v.GetBool("quiet"),
		OpenAIAPIKey:              v.GetString("openai_api_key"),
		Prompt:                    v.GetString("prompt"),
		MCPLogEnabled:             v.GetBool("mcp_log_enabled"),
		MCPAllowPaidTranscription: v.GetBool("mcp_allow_paid_transcription"),

		// Fixed XDG paths.
		ConfigDir: configDir,
		DataDir:   dataDir,
		CacheDir:  cacheDir,
		TempDir:   tempDir,
	}

	return config, nil
}
