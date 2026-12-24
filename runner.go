package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// Only the tail of each stream is sent to the server: sanitizer reports and
// fuzzer summaries are at the end, and a fuzzer can print megabytes.
const maxCapturedBytes = 64 * 1024

// tailBuffer keeps the last `limit` bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{limit: limit}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	if len(p) >= t.limit {
		t.buf = append(t.buf[:0], p[len(p)-t.limit:]...)
		return n, nil
	}
	if over := len(t.buf) + len(p) - t.limit; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// runStep runs one command through `sh -c` in dir, streaming its output to
// the given writers while capturing the tail for the server. The command and
// everything it starts are killed when the timeout passes or ctx is cancelled.
func runStep(ctx context.Context, dir string, step CheckStep, stdout, stderr io.Writer) StepResult {
	result := StepResult{Name: step.Name}
	timeout := time.Duration(step.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	outBuf := newTailBuffer(maxCapturedBytes)
	errBuf := newTailBuffer(maxCapturedBytes)

	cmd := exec.Command("sh", "-c", step.Run)
	cmd.Dir = dir
	cmd.Stdout = io.MultiWriter(stdout, outBuf)
	cmd.Stderr = io.MultiWriter(stderr, errBuf)
	setProcessGroup(cmd)

	start := time.Now()
	if err := cmd.Start(); err != nil {
		result.Error = err.Error()
		result.ExitCode = -1
		return result
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer.C:
		result.TimedOut = true
		killProcessGroup(cmd)
		waitErr = <-done
	case <-ctx.Done():
		killProcessGroup(cmd)
		waitErr = <-done
		result.Error = "interrupted"
	}

	result.DurationMS = int(time.Since(start).Milliseconds())
	result.Stdout = outBuf.String()
	result.Stderr = errBuf.String()

	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
		result.ExitCode = 0
	case errors.As(waitErr, &exitErr):
		result.ExitCode = exitCode(exitErr)
	default:
		result.ExitCode = -1
		if result.Error == "" {
			result.Error = waitErr.Error()
		}
	}
	return result
}
