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
	"strconv"
	"strings"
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

var markerStart = []byte("\x1b]6973;")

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

	open      bool
	command   string
	started   time.Time
	head      bytes.Buffer
	tail      []byte
	truncated bool
}

// NewRecorder returns a recorder writing to log.
func newTranscriptRecorder(log *transcriptLog) *transcriptRecorder {
	return &transcriptRecorder{log: log}
}

// Write feeds terminal output. It never fails.
func (r *transcriptRecorder) Write(p []byte) (int, error) {
	data := p
	if len(r.pending) > 0 {
		data = append(r.pending, p...)
		r.pending = nil
	}
	for len(data) > 0 {
		i := bytes.Index(data, markerStart)
		if i < 0 {
			// Hold back a trailing partial "ESC ] 6973;" so it isn't split.
			keep := partialPrefix(data)
			r.output(data[:len(data)-keep])
			if keep > 0 {
				r.pending = append([]byte(nil), data[len(data)-keep:]...)
			}
			break
		}
		r.output(data[:i])
		rest := data[i+len(markerStart):]
		end := bytes.IndexByte(rest, 0x07)
		if end < 0 {
			if len(data[i:]) <= maxPending {
				r.pending = append([]byte(nil), data[i:]...)
			}
			break
		}
		r.marker(string(rest[:end]))
		data = rest[end+1:]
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
	r.tail = append(r.tail, b...)
	if len(r.tail) > half {
		r.tail = r.tail[len(r.tail)-half:]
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
	out := r.head.String()
	if r.truncated {
		out += "\n[... output truncated ...]\n"
	}
	out += string(r.tail)
	r.log.add(TranscriptCommand{
		Command:    r.command,
		Output:     cleanTerminal(out),
		ExitCode:   code,
		StartedAt:  r.started,
		FinishedAt: r.log.now(),
		Truncated:  r.truncated,
	})
	r.open, r.command, r.truncated, r.tail = false, "", false, nil
	r.head.Reset()
}

// Close records a command still running when the terminal closed.
func (r *transcriptRecorder) Close() { r.finish(nil) }

// cleanTerminal removes terminal escape sequences and carriage returns in a
// single pass, matching the grammar:
//
//	\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|\r
func cleanTerminal(s string) string {
	esc := strings.IndexByte(s, '\x1b')
	cr := strings.IndexByte(s, '\r')
	if esc < 0 {
		if cr < 0 {
			return s
		}
		return strings.ReplaceAll(s, "\r", "")
	}

	var b strings.Builder
	start := 0
	if cr < 0 {
		for i := esc; ; {
			if skip := escapeLen(s, i); skip > 0 {
				if start == 0 {
					b.Grow(len(s) - skip)
				}
				b.WriteString(s[start:i])
				i += skip
				start = i
			} else {
				i++
			}
			next := strings.IndexByte(s[i:], '\x1b')
			if next < 0 {
				break
			}
			i += next
		}
	} else {
		for i := min(esc, cr); i < len(s); {
			for i < len(s) && s[i] != '\x1b' && s[i] != '\r' {
				i++
			}
			if i >= len(s) {
				break
			}
			if s[i] == '\r' {
				if start == 0 {
					b.Grow(len(s) - 1)
				}
				b.WriteString(s[start:i])
				i++
				start = i
			} else if skip := escapeLen(s, i); skip > 0 {
				if start == 0 {
					b.Grow(len(s) - skip)
				}
				b.WriteString(s[start:i])
				i += skip
				start = i
			} else {
				i++
			}
		}
	}
	if start == 0 {
		return s
	}
	b.WriteString(s[start:])
	return b.String()
}

// escapeLen reports the byte length of the terminal escape sequence at s[i]
// (where s[i] == 0x1b), or 0 if no escape sequence starts there.
func escapeLen(s string, i int) int {
	if i+1 >= len(s) {
		return 0
	}
	b := s[i+1]
	switch b {
	case '[':
		// CSI: \x1b\[[0-?]*[ -/]*[@-~]
		j := i + 2
		for j < len(s) && s[j] >= '0' && s[j] <= '?' {
			j++
		}
		for j < len(s) && s[j] >= ' ' && s[j] <= '/' {
			j++
		}
		if j < len(s) && s[j] >= '@' && s[j] <= '~' {
			return j + 1 - i
		}
		return 0
	case ']':
		// OSC: \x1b\][^\x07\x1b]*(?:\x07|\x1b\\)
		// An unterminated OSC still matches the 2-byte ESC rule because ']'
		// is in [\\-_].
		j := i + 2
		for j < len(s) && s[j] != '\x07' && s[j] != '\x1b' {
			j++
		}
		if j < len(s) {
			if s[j] == '\x07' {
				return j + 1 - i
			}
			if j+1 < len(s) && s[j+1] == '\\' {
				return j + 2 - i
			}
		}
		return 2
	default:
		if isEsc2(b) {
			return 2
		}
		return 0
	}
}

func isEsc2(b byte) bool {
	return (b >= '@' && b <= 'Z') || (b >= '\\' && b <= '_')
}

func cutString(s, sep string) (string, string, bool) {
	if i := bytes.Index([]byte(s), []byte(sep)); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
