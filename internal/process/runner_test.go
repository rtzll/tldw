package process_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	processadapter "github.com/rtzll/tldw/internal/process"
)

func TestCommandRunnerReturnsInspectableCommandError(t *testing.T) {
	t.Setenv("GO_WANT_PROCESS_HELPER", "1")
	runner := &processadapter.CommandRunner{}

	_, err := runner.Run(context.Background(), os.Args[0], "-test.run=TestProcessHelper", "--", "fail")
	var commandErr *processadapter.CommandError
	if !errors.As(err, &commandErr) {
		t.Fatalf("Run() error = %T %v, want *CommandError", err, err)
	}
	if commandErr.Name != os.Args[0] || !strings.Contains(commandErr.Stderr, "deliberate failure") {
		t.Fatalf("CommandError = %+v", commandErr)
	}
}

func TestCommandRunnerPreservesCancellationAndCommandFailure(t *testing.T) {
	t.Setenv("GO_WANT_PROCESS_HELPER", "1")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	_, err := (&processadapter.CommandRunner{}).Run(ctx, os.Args[0], "-test.run=TestProcessHelper", "--", "block")
	var commandErr *processadapter.CommandError
	if !errors.As(err, &commandErr) {
		t.Fatalf("Run() error = %T %v, want *CommandError", err, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("Run() error = %v, want preserved exec.ExitError", err)
	}
}

func TestCommandRunnerRunWithStdoutStreamsAndCapturesOutput(t *testing.T) {
	t.Setenv("GO_WANT_PROCESS_HELPER", "1")
	var observed bytes.Buffer
	out, err := (&processadapter.CommandRunner{}).RunWithStdout(
		t.Context(),
		strings.NewReader("streamed payload\n"),
		&observed,
		os.Args[0],
		"-test.run=^TestProcessHelper$",
		"--",
		"echo",
	)
	if err != nil {
		t.Fatalf("RunWithStdout() error = %v", err)
	}
	const want = "streamed payload\n"
	if string(out) != want || observed.String() != want {
		t.Fatalf("captured=%q observed=%q, want %q", out, observed.String(), want)
	}
}

func TestCommandRunnerCancellationClosesInheritedOutput(t *testing.T) {
	t.Setenv("GO_WANT_PROCESS_HELPER", "1")
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := (&processadapter.CommandRunner{WaitDelay: 50 * time.Millisecond}).Run(ctx, os.Args[0], "-test.run=^TestProcessHelper$", "--", "spawn", ready)
		result <- err
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not inherit subprocess output")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled command waited on child output")
	}
}

func TestProcessHelper(t *testing.T) {
	if os.Getenv("GO_WANT_PROCESS_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg != "--" || i+1 >= len(os.Args) {
			continue
		}
		switch os.Args[i+1] {
		case "echo":
			if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
				t.Fatal(err)
			}
			os.Exit(0)
		case "fail":
			fmt.Fprintln(os.Stderr, "deliberate failure")
			os.Exit(3)
		case "block":
			time.Sleep(5 * time.Second)
			os.Exit(0)
		case "spawn":
			child := exec.Command(os.Args[0], "-test.run=^TestProcessHelper$", "--", "block")
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Args[i+2], nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := child.Wait(); err != nil {
				t.Fatal(err)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}
