package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/rtzll/tldw/internal"
)

func newDoctorCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check local dependencies, configuration and storage paths",
		Args:  arguments(cobra.NoArgs),
		RunE:  runDoctor,
	}
	cmd.Flags().Bool("mcp", false, "Check MCP settings, ignoring implicit working-directory configuration")
	cmd.Flags().Bool("json", false, "Output results as JSON")
	return cmd
}

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func runDoctor(cmd *cobra.Command, _ []string) error {
	mcp, _ := cmd.Flags().GetBool("mcp")
	load := internal.InitConfig
	if mcp {
		load = internal.InitMCPConfig
	}
	cfg, err := readConfig(cmd, load)
	checks := []doctorCheck{{"tldw", "ok", cmd.Root().Version}, checkProgram("yt-dlp", true)}
	if err != nil {
		// Parser errors can contain fragments of the user's config, including secrets.
		checks = append(checks, doctorCheck{"config", "fail", "Check the path, permissions and syntax of config.toml or the file selected with --config."})
	} else {
		checks = append(checks, checkSettings(cfg, mcp)...)
	}

	out := cmd.OutOrStdout()
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		if err := json.NewEncoder(out).Encode(checks); err != nil {
			return err
		}
	} else {
		for _, c := range checks {
			if _, err := fmt.Fprintf(out, "%-4s  %-20s  %s\n", c.Status, c.Name, c.Message); err != nil {
				return err
			}
		}
	}
	for _, c := range checks {
		if c.Status == "fail" {
			return errIncomplete
		}
	}
	return nil
}

func checkSettings(cfg *internal.Config, mcp bool) []doctorCheck {
	mode := "CLI"
	if mcp {
		mode = "MCP"
	}
	checks := []doctorCheck{{"config", "ok", "Loaded " + mode + " settings."}}
	if err := validateTranscriptionBackend(cfg.TranscriptionBackend); err != nil {
		checks = append(checks, doctorCheck{"transcription_backend", "fail", "Choose hex or off."})
	}
	hex := cfg.TranscriptionBackend == "hex"
	paid := mcp && cfg.MCPAllowPaidTranscription
	if mcp {
		status := "Disabled."
		if paid {
			status = "Enabled for all connected clients."
		}
		checks = append(checks, doctorCheck{"paid transcription", "info", status})
	} else {
		if internal.ValidateModel(cfg.TLDRModel) != nil {
			checks = append(checks, doctorCheck{"tldr_model", "warn", "Unsupported summary model. Remove the override to use the default."})
		}
		if cfg.SummaryTimeout < 0 {
			checks = append(checks, doctorCheck{"summary_timeout", "warn", "Use a non-negative duration for summaries."})
		}
	}
	if !mcp || paid {
		key := doctorCheck{"OpenAI key", "ok", "Configured (presence only)."}
		if internal.ValidateOpenAIAPIKey(cfg.OpenAIAPIKey) != nil {
			key = doctorCheck{"OpenAI key", "info", "Optional for captions. Set OPENAI_API_KEY for summaries or paid transcription."}
			if paid {
				key = doctorCheck{"OpenAI key", "fail", "Set OPENAI_API_KEY or disable mcp_allow_paid_transcription."}
			}
		}
		checks = append(checks, key)
	}
	if hex {
		checks = append(checks, checkProgram("hex", true))
	}
	if cfg.TranscriptionTimeout < 0 && (hex || paid || !mcp) {
		status := "warn"
		if hex || paid {
			status = "fail"
		}
		checks = append(checks, doctorCheck{"transcription_timeout", status, "Use a non-negative duration for audio transcription."})
	}
	return append(checks, checkProgram("ffmpeg", hex || paid), checkProgram("ffprobe", hex || paid),
		checkDirectory("transcripts", cfg.TranscriptsDir), checkDirectory("cache", cfg.CacheDir))
}

func checkProgram(name string, required bool) doctorCheck {
	path, err := exec.LookPath(name)
	if err == nil {
		return doctorCheck{name, "ok", path}
	}
	if required {
		return doctorCheck{name, "fail", "Install " + name + " and make sure it is on PATH."}
	}
	if name == "ffmpeg" {
		return doctorCheck{name, "warn", "Missing from PATH. Install for audio transcription and subtitle conversions that require FFmpeg."}
	}
	return doctorCheck{name, "info", "Missing from PATH. Install for audio transcription."}
}

// Missing directories are normal before the first download. Check the nearest
// existing ancestor without creating directories or writing probe files.
func checkDirectory(name, path string) doctorCheck {
	for dir := path; dir != ""; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if os.IsNotExist(err) && filepath.Dir(dir) != dir {
			continue
		}
		if err != nil || !info.IsDir() {
			break
		}
		if dir != path {
			return doctorCheck{name, "info", "Not created yet: " + path}
		}
		return doctorCheck{name, "ok", path}
	}
	return doctorCheck{name, "fail", "Check the directory path and permissions: " + path}
}
