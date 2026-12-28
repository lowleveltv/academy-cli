// The transcript recorder: splits a recorded terminal session into the
// commands typed and what each printed, using the same invisible markers as
// the browser sandbox's shell (copied from the sandbox service's
// internal/transcript so both read sessions identically):
//
//	ESC ] 6973 ; C ; <base64 command line> BEL    just before a command runs
//	ESC ] 6973 ; D ; <exit code> BEL              when the next prompt is drawn
//
// `academy shell` records a session; `academy run`/`submit` send the commands,
// so labs that check what you ran are graded the same way as in the browser.

package main

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	// transcriptMaxCommands is how many recent commands a sandbox keeps.
	transcriptMaxCommands = 200
	// transcriptMaxOutput caps the output kept per command; the head and tail are
	// kept, since both a banner and a final result matter.
	transcriptMaxOutput = 64 << 10
	// maxPending bounds an unterminated escape sequence held across reads.
	maxPending = 16 << 10
)

var (
	markerStart     = []byte("\x1b]6973;")
	terminalEscapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|\r`)
)

// Command is one command line the learner ran and what it printed.
type TranscriptCommand struct {
	Command    string    `json:"command"`
	Output     string    `json:"output"` // escape sequences and carriage returns removed
	ExitCode   *int      `json:"exit_code"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Truncated  bool      `json:"truncated,omitempty"`
}

// Log is a sandbox's command history, shared by all its terminals.
type transcriptLog struct {
	mu       sync.Mutex
	commands []TranscriptCommand
	now      func() time.Time
}

// NewLog returns an empty log.
func newTranscriptLog() *transcriptLog { return &transcriptLog{now: time.Now} }

// Commands returns the finished and running commands, oldest first.
func (l *transcriptLog) Commands() []TranscriptCommand {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Never nil, so an empty log encodes as [] rather than null.
	return append(make([]TranscriptCommand, 0, len(l.commands)), l.commands...)
}

func (l *transcriptLog) add(c TranscriptCommand) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.commands = append(l.commands, c)
	if len(l.commands) > transcriptMaxCommands {
		l.commands = l.commands[len(l.commands)-transcriptMaxCommands:]
	}
}

// Recorder parses one terminal's output stream into a Log. Not safe for
// concurrent use; each terminal has its own.
type transcriptRecorder struct {
	log     *transcriptLog
	pending []byte // a marker split across reads
	scratch []byte // reusable buffer for pending+p merges

	open      bool
	command   string
	started   time.Time
	head      bytes.Buffer
	tail      tailRing
	truncated bool
}

// NewRecorder returns a recorder writing to log.
func newTranscriptRecorder(log *transcriptLog) *transcriptRecorder {
	return &transcriptRecorder{
		log:  log,
		tail: tailRing{limit: transcriptMaxOutput / 2},
	}
}

// Write feeds terminal output. It never fails.
func (r *transcriptRecorder) Write(p []byte) (int, error) {
	data := p
	if len(r.pending) > 0 {
		r.scratch = append(r.scratch[:0], r.pending...)
		r.scratch = append(r.scratch, p...)
		r.pending = r.pending[:0]
		data = r.scratch
	}
	for len(data) > 0 {
		i := bytes.Index(data, markerStart)
		if i < 0 {
			// Hold back a trailing partial "ESC ] 6973;" so it isn't split.
			keep := partialPrefix(data)
			r.output(data[:len(data)-keep])
			if keep > 0 {
				r.pending = append(r.pending[:0], data[len(data)-keep:]...)
			}
			break
		}
		r.output(data[:i])
		rest := data[i+len(markerStart):]
		end := bytes.IndexByte(rest, 0x07)
		if end < 0 {
			if len(data[i:]) <= maxPending {
				r.pending = append(r.pending[:0], data[i:]...)
			}
			break
		}
		r.marker(string(rest[:end]))
		data = rest[end+1:]
	}
	if cap(r.scratch) > maxPending*4 {
		r.scratch = nil
	}
	return len(p), nil
}

func partialPrefix(data []byte) int {
	for n := len(markerStart) - 1; n > 0; n-- {
		if len(data) >= n && bytes.Equal(data[len(data)-n:], markerStart[:n]) {
			return n
		}
	}
	return 0
}

func (r *transcriptRecorder) output(b []byte) {
	if !r.open || len(b) == 0 {
		return
	}
	half := transcriptMaxOutput / 2
	if room := half - r.head.Len(); room > 0 {
		n := min(room, len(b))
		r.head.Write(b[:n])
		b = b[n:]
	}
	if len(b) == 0 {
		return
	}
	if r.tail.write(b) {
		r.truncated = true
	}
}

func (r *transcriptRecorder) marker(body string) {
	kind, value, _ := cutString(body, ";")
	switch kind {
	case "C":
		r.finish(nil) // a command that never reported its exit
		cmd, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return
		}
		r.open, r.command, r.started = true, string(bytes.TrimRight(cmd, "\n")), r.log.now()
	case "D":
		if !r.open {
			return // the first prompt, before any command
		}
		if code, err := strconv.Atoi(value); err == nil {
			r.finish(&code)
		} else {
			r.finish(nil)
		}
	}
}

func (r *transcriptRecorder) finish(code *int) {
	if !r.open {
		return
	}
	var out string
	if !r.truncated && r.tail.len() == 0 {
		out = r.head.String()
	} else {
		const truncMarker = "\n[... output truncated ...]\n"
		n := r.head.Len() + r.tail.len()
		if r.truncated {
			n += len(truncMarker)
		}
		buf := make([]byte, 0, n)
		buf = append(buf, r.head.Bytes()...)
		if r.truncated {
			buf = append(buf, truncMarker...)
		}
		buf = r.tail.appendTo(buf)
		out = string(buf)
	}
	r.log.add(TranscriptCommand{
		Command:    r.command,
		Output:     cleanTerminal(out),
		ExitCode:   code,
		StartedAt:  r.started,
		FinishedAt: r.log.now(),
		Truncated:  r.truncated,
	})
	r.open, r.command, r.truncated = false, "", false
	r.head.Reset()
	r.tail.reset()
}

// Close records a command still running when the terminal closed.
func (r *transcriptRecorder) Close() { r.finish(nil) }

// Clean removes terminal escape sequences and carriage returns.
func cleanTerminal(s string) string { return terminalEscapes.ReplaceAllString(s, "") }

func cutString(s, sep string) (string, string, bool) {
	if i := bytes.Index([]byte(s), []byte(sep)); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
