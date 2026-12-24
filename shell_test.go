package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func marker(cmd string) string {
	return "\x1b]6973;C;" + base64.StdEncoding.EncodeToString([]byte(cmd)) + "\x07"
}

func TestTranscriptRecorderSplitsCommands(t *testing.T) {
	log := newTranscriptLog()
	r := newTranscriptRecorder(log)
	stream := "\x1b]6973;D;0\x07(academy) $ " + marker("gdb -q ./regs") +
		"(gdb) p/x $rax\r\n$1 = 0x12347\r\n" + "\x1b]6973;D;0\x07" + marker("./nope") + "bash: ./nope: No such file\r\n\x1b]6973;D;127\x07"
	for i := 0; i < len(stream); i++ { // split reads must still parse
		r.Write([]byte{stream[i]})
	}
	got := log.Commands()
	if len(got) != 2 || got[0].Command != "gdb -q ./regs" || !strings.Contains(got[0].Output, "$1 = 0x12347") || *got[1].ExitCode != 127 {
		t.Fatalf("got %+v", got)
	}
}

func TestSaveSessionAppendsAndCaps(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, shellDir), 0o755)
	session := filepath.Join(dir, shellDir, shellSessionFile)
	os.WriteFile(session, []byte(marker("nm regs")+"T _start\r\n\x1b]6973;D;0\x07"), 0o644)
	for i := 0; i < 2; i++ {
		if n, err := saveSession(dir, session); err != nil || n != 1 {
			t.Fatalf("save: %d %v", n, err)
		}
	}
	if got := loadTranscript(dir); len(got) != 2 || got[1].Command != "nm regs" {
		t.Fatalf("transcript: %+v", got)
	}

	big := strings.Repeat("x", transcriptOutTail*2)
	os.WriteFile(session, []byte(strings.Repeat(marker("yes")+big+"\x1b]6973;D;0\x07", transcriptUpload+5)), 0o644)
	saveSession(dir, session)
	up := transcriptForUpload(dir)
	if len(up) != transcriptUpload || len(up[0].Output) != transcriptOutTail {
		t.Fatalf("upload: %d commands, first output %d bytes", len(up), len(up[0].Output))
	}
}

func TestNoTranscriptWithoutAcademyShell(t *testing.T) {
	if got := loadTranscript(t.TempDir()); got != nil {
		t.Fatalf("got %+v", got)
	}
}

func TestUploadIncludesTheShellStillOpen(t *testing.T) {
	// `academy run` from inside `academy shell`: nothing saved yet, only the
	// live recording.
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, shellDir), 0o755)
	live := marker("./hello") + "Hello from the lab\r\n\x1b]6973;D;0\x07" + marker("academy run")
	os.WriteFile(filepath.Join(dir, shellDir, shellSessionFile), []byte(live), 0o644)
	up := transcriptForUpload(dir)
	if len(up) != 2 || up[0].Command != "./hello" || !strings.Contains(up[0].Output, "Hello from the lab") {
		t.Fatalf("upload: %+v", up)
	}
}
