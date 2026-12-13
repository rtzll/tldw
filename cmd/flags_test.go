package cmd

import (
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
	"github.com/rtzll/tldw/internal/tldw"
)

func TestApplyOutputFlags(t *testing.T) {
	tests := []struct {
		name        string
		verbose     bool
		quiet       bool
		wantVerbose bool
		wantQuiet   bool
	}{
		{name: "default"},
		{name: "verbose", verbose: true, wantVerbose: true},
		{name: "quiet", quiet: true, wantQuiet: true},
		{name: "quiet overrides verbose", verbose: true, quiet: true, wantQuiet: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().Bool("verbose", tt.verbose, "")
			cmd.Flags().Bool("quiet", tt.quiet, "")
			config := &internal.Config{}

			if err := applyOutputFlags(cmd, config); err != nil {
				t.Fatalf("applyOutputFlags() error = %v", err)
			}
			if config.Verbose != tt.wantVerbose || config.Quiet != tt.wantQuiet {
				t.Fatalf("applyOutputFlags() = verbose:%v quiet:%v, want verbose:%v quiet:%v", config.Verbose, config.Quiet, tt.wantVerbose, tt.wantQuiet)
			}
		})
	}
}

func TestValidateOpenAIRequirementsModelSelection(t *testing.T) {
	tests := []struct {
		name        string
		configModel string
		flagModel   string
		wantModel   string
		wantError   bool
	}{
		{name: "default", configModel: internal.DefaultTLDRModel, wantModel: "gpt-6-luna"},
		{name: "configured override", configModel: "gpt-5.4-mini", wantModel: "gpt-5.4-mini"},
		{name: "flag selects default", configModel: "gpt-5.4-mini", flagModel: "gpt-6-luna", wantModel: "gpt-6-luna"},
		{name: "flag selects alternative", configModel: internal.DefaultTLDRModel, flagModel: "gpt-5.4-mini", wantModel: "gpt-5.4-mini"},
		{name: "flag overrides unsupported config", configModel: "gpt-4o", flagModel: "gpt-6-luna", wantModel: "gpt-6-luna"},
		{name: "unsupported config", configModel: "gpt-4o", wantError: true},
		{name: "unsupported flag", configModel: internal.DefaultTLDRModel, flagModel: "gpt-4o", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			addOpenAIFlags(cmd)
			if tt.flagModel != "" {
				if err := cmd.Flags().Set("model", tt.flagModel); err != nil {
					t.Fatal(err)
				}
			}
			config := &internal.Config{OpenAIAPIKey: "test-key", TLDRModel: tt.configModel}
			err := validateOpenAIRequirements(cmd, config)
			if (err != nil) != tt.wantError {
				t.Fatalf("validateOpenAIRequirements() error = %v, want error: %v", err, tt.wantError)
			}
			if !tt.wantError && config.TLDRModel != tt.wantModel {
				t.Fatalf("selected model = %q, want %q", config.TLDRModel, tt.wantModel)
			}
		})
	}
}

func TestApplyTranscriptionBackendFlag(t *testing.T) {
	tests := []struct {
		name          string
		configBackend string
		flagBackend   string
		setFlag       bool
		wantBackend   string
		wantUsageErr  bool
	}{
		{name: "empty default", wantBackend: ""},
		{name: "configured hex", configBackend: "hex", wantBackend: "hex"},
		{name: "flag enables hex", configBackend: "off", flagBackend: "hex", setFlag: true, wantBackend: "hex"},
		{name: "flag disables hex", configBackend: "hex", flagBackend: "off", setFlag: true, wantBackend: "off"},
		{name: "flag clears backend", configBackend: "hex", flagBackend: "", setFlag: true, wantBackend: ""},
		{name: "unsupported config", configBackend: "whisper", wantUsageErr: true},
		{name: "unsupported flag", configBackend: "hex", flagBackend: "whisper", setFlag: true, wantUsageErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			addTranscriptionBackendFlag(cmd)
			if tt.setFlag {
				if err := cmd.Flags().Set("transcription-backend", tt.flagBackend); err != nil {
					t.Fatal(err)
				}
			}
			config := &internal.Config{TranscriptionBackend: tt.configBackend}
			err := applyTranscriptionBackendFlag(cmd, config)
			if tt.wantUsageErr {
				var usage usageError
				if !errors.As(err, &usage) {
					t.Fatalf("applyTranscriptionBackendFlag() error = %T %v, want usageError", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("applyTranscriptionBackendFlag() error = %v", err)
			}
			if config.TranscriptionBackend != tt.wantBackend {
				t.Fatalf("TranscriptionBackend = %q, want %q", config.TranscriptionBackend, tt.wantBackend)
			}
		})
	}
}

func TestFallbackRequest(t *testing.T) {
	tests := []struct {
		name      string
		backend   string
		allowPaid bool
		want      tldw.TranscriptRequest
	}{
		{name: "captions only by default", want: tldw.CaptionsOnly},
		{name: "hex disabled", backend: "off", want: tldw.CaptionsOnly},
		{name: "hex enabled", backend: "hex", want: tldw.CaptionsThenHex},
		{name: "explicit paid overrides hex", backend: "hex", allowPaid: true, want: tldw.CaptionsThenPaid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := fallbackRequest(&internal.Config{TranscriptionBackend: tt.backend}, tt.allowPaid)
			if got != tt.want {
				t.Fatalf("fallbackRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}
