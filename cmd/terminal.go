package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

var errConsentRequired = errors.New("paid transcription requires confirmation; rerun with --allow-paid-transcription to authorize it")
var errConsentDeclined = errors.New("transcription declined")

func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func canAnimate(output io.Writer) bool {
	f, ok := output.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" {
		return false
	}
	if runtime.GOOS == "linux" {
		// Keep the TIOCGWINSZ probe: TCGETS can also succeed on OSS audio devices.
		_, _, err := term.GetSize(int(f.Fd()))
		return err == nil
	}
	return isTerminal(f)
}

func canPrompt(input io.Reader, diagnostic io.Writer, nonInteractive bool) bool {
	ci := strings.ToLower(strings.TrimSpace(os.Getenv("CI")))
	return !nonInteractive && (ci == "" || ci == "false" || ci == "0") && isTerminal(input) && isTerminal(diagnostic)
}

// One scanner per invocation preserves buffered answers across playlist items.
func confirmationPrompt(ctx context.Context, input io.Reader, diagnostic io.Writer, interactive bool) func(string) (bool, error) {
	scanner := bufio.NewScanner(input)
	return func(message string) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !interactive {
			return false, errConsentRequired
		}
		if _, err := fmt.Fprintf(diagnostic, "%s (y/N): ", message); err != nil {
			return false, err
		}
		// Terminal reads can block until the next line even after a signal.
		read := make(chan bool, 1)
		go func() { read <- scanner.Scan() }()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case ok := <-read:
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if !ok {
				return false, scanner.Err()
			}
			answer := strings.ToLower(strings.TrimSpace(scanner.Text()))
			return answer == "y" || answer == "yes", nil
		}
	}
}

func renderMarkdown(output io.Writer, content string) (string, error) {
	f, ok := output.(*os.File)
	if !ok || !isTerminal(f) || os.Getenv("TERM") == "dumb" || os.Getenv("NO_COLOR") != "" {
		return content, nil
	}
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		width = 80
	} else if width > 10 {
		width -= 4
	}
	style := "light"
	if lipgloss.HasDarkBackground(os.Stdin, f) {
		style = "dark"
	}
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return "", fmt.Errorf("creating terminal renderer: %w", err)
	}
	rendered, err := renderer.Render(content)
	if err != nil {
		return "", fmt.Errorf("rendering markdown: %w", err)
	}
	return rendered, nil
}

func writeSummary(output io.Writer, markdown string) error {
	rendered, err := renderMarkdown(output, markdown)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(rendered, "\n") {
		rendered += "\n"
	}
	_, err = lipgloss.Fprint(output, rendered)
	return err
}
