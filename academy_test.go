package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTailBufferKeepsLastBytes(t *testing.T) {
	b := newTailBuffer(5)
	b.Write([]byte("abc"))
	b.Write([]byte("defg"))
	if got := b.String(); got != "cdefg" {
		t.Fatalf("got %q, want %q", got, "cdefg")
	}
	b.Write([]byte("0123456789"))
	if got := b.String(); got != "56789" {
		t.Fatalf("got %q, want %q", got, "56789")
	}
}

func TestRunStepCapturesOutputAndExitCode(t *testing.T) {
	var out, errOut bytes.Buffer
	r := runStep(context.Background(), t.TempDir(), CheckStep{Name: "s", Run: "echo hi; echo oops >&2; exit 3", Timeout: 5}, &out, &errOut)
	if r.ExitCode != 3 || r.TimedOut || r.Error != "" {
		t.Fatalf("unexpected result %+v", r)
	}
	if r.Stdout != "hi\n" || r.Stderr != "oops\n" {
		t.Fatalf("captured %q / %q", r.Stdout, r.Stderr)
	}
	// Output is also streamed to the terminal writers.
	if out.String() != "hi\n" || errOut.String() != "oops\n" {
		t.Fatalf("streamed %q / %q", out.String(), errOut.String())
	}
}

func TestRunStepReportsSignalAsShellExitCode(t *testing.T) {
	r := runStep(context.Background(), t.TempDir(), CheckStep{Name: "s", Run: "kill -ABRT $$", Timeout: 5}, io.Discard, io.Discard)
	if r.ExitCode != 134 {
		t.Fatalf("exit code %d, want 134 (128+SIGABRT)", r.ExitCode)
	}
}

func TestRunStepTimeoutKillsChildren(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	// The background child would create the marker after 2s if it survived
	// the timeout; killing the process group must take it down too.
	step := CheckStep{Name: "s", Run: "(sleep 2; touch survived) & sleep 30", Timeout: 1}

	start := time.Now()
	r := runStep(context.Background(), dir, step, io.Discard, io.Discard)
	if !r.TimedOut {
		t.Fatalf("expected a timeout, got %+v", r)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("timeout did not stop the step promptly")
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("child process outlived the step's timeout")
	}
}

func TestSafeJoinRejectsEscapes(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"../x", "a/../../x", "/etc/passwd", "~/.bashrc"} {
		if _, err := safeJoin(dir, bad); err == nil {
			t.Errorf("safeJoin accepted %q", bad)
		}
	}
	got, err := safeJoin(dir, "kv/src/lib.rs")
	if err != nil || got != filepath.Join(dir, "kv", "src", "lib.rs") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReorderFlags(t *testing.T) {
	got := strings.Join(reorderFlags([]string{"45", "-y", "-dir", "work"}), " ")
	if got != "-y -dir work 45" {
		t.Fatalf("got %q", got)
	}
}

func TestWorkspaceName(t *testing.T) {
	c := &ModuleCheck{}
	c.Module.Section, c.Module.Number, c.Module.Title = 3, 3, "Build the Same Target Under Three Sanitizers"
	if got := workspaceName(c); got != "3.3-build-the-same-target-under-three-saniti" {
		t.Fatalf("got %q", got)
	}
	// A terminal lab's folder matches the browser's ~/<workspace>.
	c.Workspace = "lab-setup"
	if got := workspaceName(c); got != "lab-setup" {
		t.Fatalf("got %q", got)
	}
	c.Workspace = "../escape"
	if got := workspaceName(c); got != "3.3-build-the-same-target-under-three-saniti" {
		t.Fatalf("an unsafe name must be ignored, got %q", got)
	}
}

// fakeServer serves one module check and records what the CLI submits.
type fakeServer struct {
	t         *testing.T
	submitted map[string]any
	passed    bool
	// Every live event and the final submit, in the order they arrived.
	mu  sync.Mutex
	log []map[string]any
}

func (f *fakeServer) handler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer lla_test" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/cli/modules/7/":
		json.NewEncoder(w).Encode(map[string]any{
			"module":  map[string]any{"id": 7, "title": "Demo", "section": 1, "number": 2, "course_title": "Course"},
			"version": 2,
			"files":   []map[string]any{{"path": "src/hello.txt", "content": "hello\n", "mode": "644"}},
			"steps": []map[string]any{
				{"name": "read", "run": "cat src/hello.txt", "timeout": 5},
				{"name": "fail", "run": "exit 1", "timeout": 5},
			},
		})
	case r.Method == "POST" && r.URL.Path == "/api/cli/modules/7/runs/live/":
		var event map[string]any
		json.NewDecoder(r.Body).Decode(&event)
		f.mu.Lock()
		f.log = append(f.log, event)
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	case r.Method == "POST" && r.URL.Path == "/api/cli/modules/7/runs/":
		json.NewDecoder(r.Body).Decode(&f.submitted)
		f.mu.Lock()
		f.log = append(f.log, map[string]any{"event": "submit", "run_id": f.submitted["run_id"]})
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"passed": f.passed, "mode": f.submitted["mode"], "completed": f.passed, "xp": 125, "xp_awarded": 25,
			"steps":   []map[string]any{{"name": "read", "status": "passed"}, {"name": "fail", "status": "passed"}},
			"metrics": map[string]any{"execs": 10},
		})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestInitThenSubmitAgainstServer(t *testing.T) {
	fake := &fakeServer{t: t, passed: true}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("ACADEMY_CONFIG", filepath.Join(home, "config.json"))
	t.Setenv("ACADEMY_API_URL", srv.URL)
	cfg := &Config{Token: "lla_test", Approved: map[string]int{}}
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(home, "ws")
	u := &ui{out: io.Discard, err: io.Discard}
	if err := cmdInit(u, cfg, []string{"7", work}); err != nil {
		t.Fatalf("init: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(work, "src", "hello.txt")); string(data) != "hello\n" {
		t.Fatalf("starter file not written: %q", data)
	}

	// Without -y and without a terminal, the CLI must refuse to run commands.
	if err := cmdRun(u, cfg, []string{"-dir", work}, "submit"); err == nil || !strings.Contains(err.Error(), "-y") {
		t.Fatalf("expected a confirmation error, got %v", err)
	}

	if err := cmdRun(u, cfg, []string{"-dir", work, "-y"}, "submit"); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if fake.submitted["mode"] != "submit" || fake.submitted["version"].(float64) != 2 {
		t.Fatalf("unexpected submission %v", fake.submitted)
	}
	// Live progress went out in order, before the final submit, all tagged
	// with the run id the submit carries.
	var events []string
	for _, entry := range fake.log {
		if entry["run_id"] != fake.submitted["run_id"] {
			t.Fatalf("event %v has a different run id from the submit (%v)", entry, fake.submitted["run_id"])
		}
		name, _ := entry["name"].(string)
		events = append(events, strings.TrimSpace(entry["event"].(string)+" "+name))
	}
	want := "started,step_started read,step_finished read,step_started fail,step_finished fail,submit"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("live events\n got %s\nwant %s", got, want)
	}
	if fake.log[0]["mode"] != "submit" || fake.log[0]["version"].(float64) != 2 {
		t.Fatalf("live events should carry mode and version: %v", fake.log[0])
	}
	if result := fake.log[2]["result"].(map[string]any); result["stdout"] != "hello\n" {
		t.Fatalf("step_finished should carry the step result: %v", result)
	}

	results := fake.submitted["results"].([]any)
	first := results[0].(map[string]any)
	second := results[1].(map[string]any)
	// The CLI runs every step and leaves grading to the server.
	if first["stdout"] != "hello\n" || first["exit_code"].(float64) != 0 || second["exit_code"].(float64) != 1 {
		t.Fatalf("unexpected results %v", results)
	}

	fake.passed = false
	err := cmdRun(u, cfg, []string{"7", "-dir", work, "-y"}, "run")
	if _, ok := err.(checksFailedError); !ok {
		t.Fatalf("expected checksFailedError, got %v", err)
	}

	// Failed checks get their own exit code, distinct from academy erroring.
	if code := run([]string{"run", "7", "-dir", work, "-y"}); code != 3 {
		t.Fatalf("exit code %d, want 3", code)
	}
}

func TestLiveReporterStopsAfterClientError(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	live := newLiveReporter(&Client{BaseURL: srv.URL, Token: "lla_test", HTTP: http.DefaultClient}, "7", 1, "run", newRunID())
	live.started()
	live.stepStarted("build")
	live.stepFinished(StepResult{Name: "build"})
	live.close(5 * time.Second)

	// An older server without the endpoint gets one request, not one per event.
	if requests != 1 {
		t.Fatalf("got %d requests, want 1", requests)
	}
}

// A terminal lab done the CLI way: `academy run` from inside an open
// `academy shell` sends what that shell has recorded so far.
func TestRunInsideAcademyShellSendsTheOpenSession(t *testing.T) {
	var submitted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/cli/modules/9/":
			json.NewEncoder(w).Encode(map[string]any{
				"module": map[string]any{"id": 9, "title": "Lab", "section": 1, "number": 2}, "version": 1,
				"uses_shell": true, "workspace": "lab-setup",
				"files": []map[string]any{}, "steps": []map[string]any{{"name": "built", "run": "true", "timeout": 5}},
			})
		case r.URL.Path == "/api/cli/modules/9/runs/live/":
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.URL.Path == "/api/cli/modules/9/runs/":
			json.NewDecoder(r.Body).Decode(&submitted)
			json.NewEncoder(w).Encode(map[string]any{"passed": true, "mode": "run", "steps": []map[string]any{}})
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("ACADEMY_CONFIG", filepath.Join(home, "config.json"))
	t.Setenv("ACADEMY_API_URL", srv.URL)
	cfg := &Config{Token: "lla_test", Approved: map[string]int{}}
	cfg.save()

	work := filepath.Join(home, "lab-setup")
	os.MkdirAll(filepath.Join(work, shellDir), 0o755)
	live := marker("./hello") + "Hello from the lab\r\n\x1b]6973;D;0\x07" + marker("academy run")
	os.WriteFile(filepath.Join(work, shellDir, shellSessionFile), []byte(live), 0o644)

	if err := cmdRun(&ui{out: io.Discard, err: io.Discard}, cfg, []string{"9", "-dir", work, "-y"}, "run"); err != nil {
		t.Fatalf("run: %v", err)
	}
	sent, _ := submitted["transcript"].([]any)
	if len(sent) == 0 || sent[0].(map[string]any)["command"] != "./hello" {
		t.Fatalf("transcript sent: %v", submitted["transcript"])
	}
}
