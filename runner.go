package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Only the tail of each stream is sent to the server: sanitizer reports and
// fuzzer summaries are at the end, and a fuzzer can print megabytes.
const maxCapturedBytes = 64 * 1024

// tailRing keeps the last `limit` bytes written to it in O(len(p)) time.
// Its backing buffer grows lazily up to `limit`, so small outputs never
// allocate a full ring.
type tailRing struct {
	limit int
	buf   []byte
	pos   int
	full  bool
}

// write appends p to the ring and reports whether any bytes were evicted
// (that is, total bytes written so far exceed limit).
func (t *tailRing) write(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	if t.limit <= 0 {
		return true
	}
	if !t.full && len(p) <= t.limit-len(t.buf) {
		if need := len(t.buf) + len(p); need > cap(t.buf) && need > t.limit/2 {
			buf := make([]byte, len(t.buf), t.limit)
			copy(buf, t.buf)
			t.buf = buf
		}
		t.buf = append(t.buf, p...)
		return false
	}
	if len(p) >= t.limit {
		src := p[len(p)-t.limit:]
		if cap(t.buf) < t.limit {
			t.buf = append([]byte(nil), src...)
		} else {
			t.buf = t.buf[:t.limit]
			copy(t.buf, src)
		}
		t.pos = 0
		t.full = true
		return true
	}
	if !t.full {
		n := len(t.buf)
		if cap(t.buf) < t.limit {
			buf := make([]byte, t.limit)
			copy(buf, t.buf)
			t.buf = buf
		} else {
			t.buf = t.buf[:t.limit]
		}
		if n < t.limit {
			t.pos = n
		} else {
			t.pos = 0
		}
		t.full = true
	}
	n := copy(t.buf[t.pos:], p)
	if n < len(p) {
		t.pos = copy(t.buf, p[n:])
	} else {
		t.pos += n
		if t.pos == t.limit {
			t.pos = 0
		}
	}
	return true
}

func (t *tailRing) len() int {
	return len(t.buf)
}

func (t *tailRing) appendTo(dst []byte) []byte {
	if !t.full || t.pos == 0 {
		return append(dst, t.buf...)
	}
	dst = append(dst, t.buf[t.pos:]...)
	return append(dst, t.buf[:t.pos]...)
}

func (t *tailRing) string() string {
	if !t.full || t.pos == 0 {
		return string(t.buf)
	}
	var b strings.Builder
	b.Grow(len(t.buf))
	b.Write(t.buf[t.pos:])
	b.Write(t.buf[:t.pos])
	return b.String()
}

func (t *tailRing) reset() {
	t.buf = t.buf[:0]
	t.pos = 0
	t.full = false
}

// tailBuffer keeps the last `limit` bytes written to it.
type tailBuffer struct {
	mu   sync.Mutex
	ring tailRing
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{ring: tailRing{limit: limit}}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ring.write(p)
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ring.string()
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
