// Package hex adapts the Hex command-line file transcriber.
package hex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rtzll/tldw/internal/process"
)

type Client struct {
	runner process.Runner
}

func New(runner process.Runner) *Client {
	return &Client{runner: runner}
}

func (c *Client) Transcribe(ctx context.Context, audioFile string) (string, error) {
	output, runErr := c.runner.Run(ctx, "hex", "transcribe", "--json", "--", audioFile)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var reply struct {
		Status  string `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Text    string `json:"text"`
	}
	decodeErr := json.Unmarshal(output, &reply)
	if runErr != nil {
		if decodeErr == nil && reply.Status == "error" {
			return "", fmt.Errorf("backend reported %s: %s", reply.Code, reply.Message)
		}
		return "", runErr
	}
	if decodeErr != nil {
		return "", fmt.Errorf("reading Hex response: %w", decodeErr)
	}
	if reply.Status != "transcript" || strings.TrimSpace(reply.Text) == "" {
		return "", fmt.Errorf("missing transcript in Hex response")
	}
	return reply.Text, nil
}
