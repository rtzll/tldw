package internal

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestInitConfigDefaultsToGPT6Luna(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TLDW_TLDR_MODEL", "")
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(configPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	config, err := InitConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.TLDRModel != "gpt-6-luna" {
		t.Fatalf("default TLDRModel = %q, want gpt-6-luna", config.TLDRModel)
	}
	if err := ValidateModel(config.TLDRModel); err != nil {
		t.Fatalf("default model failed validation: %v", err)
	}

	// The generated configuration must select the same default as Viper.
	configDir := t.TempDir()
	if err := EnsureDefaultConfig(configDir); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(configDir, "config.toml")
	v := viper.New()
	v.SetConfigFile(generated)
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	if v.InConfig("tldr_model") {
		t.Fatal("generated configuration pins the summary model across upgrades")
	}
	embedded, err := InitConfig(generated)
	if err != nil {
		t.Fatal(err)
	}
	if embedded.TLDRModel != config.TLDRModel {
		t.Fatalf("embedded TLDRModel = %q, want %q", embedded.TLDRModel, config.TLDRModel)
	}
}

func TestInitConfigUsesExplicitFile(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TLDW_TLDR_MODEL", "")
	t.Setenv("TLDW_TRANSCRIPTION_TIMEOUT", "")

	configPath := filepath.Join(t.TempDir(), "custom.toml")
	content := []byte(`
tldr_model = "gpt-5.4-mini"
transcripts_dir = "/tmp/custom-transcripts"
summary_timeout = "45s"
transcription_timeout = "3m"
`)
	if err := os.WriteFile(configPath, content, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	config, err := InitConfig(configPath)
	if err != nil {
		t.Fatalf("InitConfig() error = %v", err)
	}
	if config.TLDRModel != "gpt-5.4-mini" {
		t.Errorf("TLDRModel = %q, want gpt-5.4-mini", config.TLDRModel)
	}
	if config.TranscriptsDir != "/tmp/custom-transcripts" {
		t.Errorf("TranscriptsDir = %q, want /tmp/custom-transcripts", config.TranscriptsDir)
	}
	if config.SummaryTimeout != 45*time.Second {
		t.Errorf("SummaryTimeout = %v, want 45s", config.SummaryTimeout)
	}
	if config.TranscriptionTimeout != 3*time.Minute {
		t.Errorf("TranscriptionTimeout = %v, want 3m", config.TranscriptionTimeout)
	}
}

func TestInitConfigModelSelection(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		env      string
		unsetEnv bool
		want     string
	}{
		{name: "missing model", unsetEnv: true, want: "gpt-6-luna"},
		{name: "empty config", config: `tldr_model = ""`, want: "gpt-6-luna"},
		{name: "whitespace config", config: `tldr_model = "  \t "`, want: "gpt-6-luna"},
		{name: "whitespace environment", config: `tldr_model = "gpt-5.4-mini"`, env: " \t ", want: "gpt-6-luna"},
		{name: "empty environment preserves config", config: `tldr_model = "gpt-5.4-mini"`, want: "gpt-5.4-mini"},
		{name: "environment overrides config", config: `tldr_model = "gpt-6-luna"`, env: "gpt-5.4-mini", want: "gpt-5.4-mini"},
		{name: "unsupported config remains explicit", config: `tldr_model = "gpt-4o"`, want: "gpt-4o"},
		{name: "unsupported environment remains explicit", config: `tldr_model = "gpt-6-luna"`, env: "unknown-model", want: "unknown-model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TLDW_TLDR_MODEL", tt.env)
			if tt.unsetEnv {
				if err := os.Unsetenv("TLDW_TLDR_MODEL"); err != nil {
					t.Fatal(err)
				}
			}
			configPath := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(configPath, []byte(tt.config), 0o644); err != nil {
				t.Fatal(err)
			}
			config, err := InitConfig(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if config.TLDRModel != tt.want {
				t.Fatalf("TLDRModel = %q, want %q", config.TLDRModel, tt.want)
			}
		})
	}
}
