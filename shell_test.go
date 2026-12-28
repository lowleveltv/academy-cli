package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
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

func makePattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + (i*7+i/26)%26)
	}
	return b
}

func TestTranscriptRecorderBoundaryAndTruncation(t *testing.T) {
	const half = transcriptMaxOutput / 2
	const truncMarker = "\n[... output truncated ...]\n"

	writeChunked := func(r *transcriptRecorder, data []byte, sizes []int) {
		for off, i := 0, 0; off < len(data); i++ {
			sz := sizes[i%len(sizes)]
			end := min(off+sz, len(data))
			orig := append([]byte(nil), data[off:end]...)
			r.Write(data[off:end])
			if !bytes.Equal(data[off:end], orig) {
				t.Fatalf("Write mutated caller slice at offset %d", off)
			}
			off = end
		}
	}

	// 1. Exact transcriptMaxOutput must NOT truncate (both single and chunked writes).
	exact := makePattern(transcriptMaxOutput)
	for _, tc := range []struct {
		name  string
		sizes []int
	}{
		{"single", []int{len(exact) + 128}},
		{"chunked", []int{13, 1009, 4096, 32768}},
	} {
		t.Run("exact_"+tc.name, func(t *testing.T) {
			log := newTranscriptLog()
			r := newTranscriptRecorder(log)
			stream := append([]byte(marker("exact")), exact...)
			stream = append(stream, "\x1b]6973;D;0\x07"...)
			writeChunked(r, stream, tc.sizes)
			got := log.Commands()
			if len(got) != 1 {
				t.Fatalf("got %d commands, want 1", len(got))
			}
			if got[0].Truncated {
				t.Fatalf("exact %d bytes should not set Truncated", transcriptMaxOutput)
			}
			if got[0].Output != string(exact) {
				t.Fatalf("output mismatch at exact boundary: len=%d want %d", len(got[0].Output), len(exact))
			}
		})
	}

	// 2. transcriptMaxOutput + 1 MUST truncate and keep head + marker + tail.
	plusOne := makePattern(transcriptMaxOutput + 1)
	wantPlusOne := string(plusOne[:half]) + truncMarker + string(plusOne[len(plusOne)-half:])
	for _, tc := range []struct {
		name  string
		sizes []int
	}{
		{"single", []int{len(plusOne) + 128}},
		{"chunked", []int{7, 512, 4096, 32767}},
	} {
		t.Run("plus_one_"+tc.name, func(t *testing.T) {
			log := newTranscriptLog()
			r := newTranscriptRecorder(log)
			stream := append([]byte(marker("plus1")), plusOne...)
			stream = append(stream, "\x1b]6973;D;0\x07"...)
			writeChunked(r, stream, tc.sizes)
			got := log.Commands()
			if len(got) != 1 {
				t.Fatalf("got %d commands, want 1", len(got))
			}
			if !got[0].Truncated {
				t.Fatal("transcriptMaxOutput+1 must set Truncated")
			}
			if got[0].Output != wantPlusOne {
				t.Fatalf("output mismatch: len=%d want %d", len(got[0].Output), len(wantPlusOne))
			}
		})
	}

	// 3. Multi-chunk + oversized writes, followed by reset and subsequent commands.
	huge := makePattern(transcriptMaxOutput*4 + 137)
	wantHuge := string(huge[:half]) + truncMarker + string(huge[len(huge)-half:])
	log := newTranscriptLog()
	r := newTranscriptRecorder(log)

	// Command 1: huge output with mixed small, medium, and oversized chunks.
	r.Write([]byte(marker("cmd1")))
	writeChunked(r, huge, []int{17, 1021, 4096, 96 << 10, 333})
	r.Write([]byte("\x1b]6973;D;0\x07"))

	// Command 2: short output after reset must not retain old tail or Truncated.
	r.Write([]byte(marker("cmd2") + "tiny\n\x1b]6973;D;2\x07"))

	// Command 3: exact boundary after reset must not set Truncated.
	r.Write([]byte(marker("cmd3")))
	writeChunked(r, exact, []int{3000, 12000})
	r.Write([]byte("\x1b]6973;D;0\x07"))

	// Command 4: single oversized write on reused tailRing.
	r.Write([]byte(marker("cmd4")))
	r.Write(huge)
	r.Write([]byte("\x1b]6973;D;1\x07"))

	got := log.Commands()
	if len(got) != 4 {
		t.Fatalf("got %d commands, want 4", len(got))
	}
	if !got[0].Truncated || got[0].Output != wantHuge || *got[0].ExitCode != 0 {
		t.Fatalf("cmd1 mismatch: truncated=%v len=%d exit=%v", got[0].Truncated, len(got[0].Output), got[0].ExitCode)
	}
	if got[1].Truncated || got[1].Output != "tiny\n" || *got[1].ExitCode != 2 {
		t.Fatalf("cmd2 mismatch: %+v", got[1])
	}
	if got[2].Truncated || got[2].Output != string(exact) || *got[2].ExitCode != 0 {
		t.Fatalf("cmd3 mismatch: truncated=%v len=%d", got[2].Truncated, len(got[2].Output))
	}
	if !got[3].Truncated || got[3].Output != wantHuge || *got[3].ExitCode != 1 {
		t.Fatalf("cmd4 mismatch: truncated=%v len=%d exit=%v", got[3].Truncated, len(got[3].Output), got[3].ExitCode)
	}
}

func TestParseSessionStreamingLarge(t *testing.T) {
	if got := parseSession(filepath.Join(t.TempDir(), "missing.log")); got != nil {
		t.Fatalf("missing session: got %+v, want nil", got)
	}

	const half = transcriptMaxOutput / 2
	const truncMarker = "\n[... output truncated ...]\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "session.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	// Place markers across 32 KiB io.Copy boundaries with >1 MiB payloads.
	big1 := makePattern((1 << 20) + 32765) // intentionally lands marker across 32 KiB boundary
	big2 := makePattern((2 << 20) + 123)
	for _, part := range [][]byte{
		[]byte(marker("fuzz1")), big1, []byte("\x1b]6973;D;0\x07"),
		[]byte(marker("echo ok")), []byte("ok\r\n"), []byte("\x1b]6973;D;0\x07"),
		[]byte(marker("fuzz2")), big2, []byte("\x1b]6973;D;7\x07"),
	} {
		if _, err := f.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got := parseSession(path)
	if len(got) != 3 {
		t.Fatalf("got %d commands, want 3", len(got))
	}
	want1 := string(big1[:half]) + truncMarker + string(big1[len(big1)-half:])
	want2 := string(big2[:half]) + truncMarker + string(big2[len(big2)-half:])
	if got[0].Command != "fuzz1" || !got[0].Truncated || got[0].Output != want1 || *got[0].ExitCode != 0 {
		t.Fatalf("cmd0 mismatch: cmd=%q trunc=%v len=%d", got[0].Command, got[0].Truncated, len(got[0].Output))
	}
	if got[1].Command != "echo ok" || got[1].Truncated || got[1].Output != "ok\n" || *got[1].ExitCode != 0 {
		t.Fatalf("cmd1 mismatch: %+v", got[1])
	}
	if got[2].Command != "fuzz2" || !got[2].Truncated || got[2].Output != want2 || *got[2].ExitCode != 7 {
		t.Fatalf("cmd2 mismatch: cmd=%q trunc=%v len=%d exit=%v", got[2].Command, got[2].Truncated, len(got[2].Output), fmt.Sprint(got[2].ExitCode))
	}
}
