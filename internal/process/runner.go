// Package process provides the shared external process execution adapter.
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type CommandRunner struct {
	// Interrupt gives a command a chance to clean up its child processes.
	Interrupt bool
	// WaitDelay bounds how long Run waits for inherited I/O pipes after
	// cancellation. Zero defaults to 2 seconds.
	WaitDelay time.Duration
}

// CommandError preserves the command context needed to diagnose a failed
// external process while still supporting errors.Is and errors.As.
type CommandError struct {
	Name   string
	Stderr string
	Err    error
}

func (err *CommandError) Error() string {
	message := fmt.Sprintf("%s failed: %v", err.Name, err.Err)
	if stderr := strings.TrimSpace(err.Stderr); stderr != "" {
		message += ": " + stderr
	}
	return message
}

func (err *CommandError) Unwrap() error { return err.Err }

func (r *CommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return r.RunWithInput(ctx, nil, name, args...)
}

func (r *CommandRunner) RunWithInput(ctx context.Context, input io.Reader, name string, args ...string) ([]byte, error) {
	return r.run(ctx, input, nil, name, args...)
}

// RunWithStdout copies stdout to observer as it arrives and still returns the
// captured output. Stderr remains available on CommandError.
func (r *CommandRunner) RunWithStdout(ctx context.Context, input io.Reader, observer io.Writer, name string, args ...string) ([]byte, error) {
	return r.run(ctx, input, observer, name, args...)
}

func (r *CommandRunner) run(ctx context.Context, input io.Reader, observer io.Writer, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// A descendant can keep an output pipe open after cancellation.
	cmd.WaitDelay = r.WaitDelay
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	if r.Interrupt {
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
	cmd.Stdin = input
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	if observer != nil {
		cmd.Stdout = io.MultiWriter(&stdout, observer)
	}
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), commandError(ctx, name, stderr.String(), err)
	}
	return stdout.Bytes(), nil
}

func commandError(ctx context.Context, name, stderr string, err error) *CommandError {
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = errors.Join(err, ctxErr)
	}
	return &CommandError{Name: name, Stderr: stderr, Err: err}
}
