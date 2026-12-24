package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A lab whose binary is downloaded rather than sent inline.
func downloadServer(t *testing.T, served []byte, listedSHA string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer lla_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.Contains(r.Header.Get("X-Academy-Features"), "file-downloads") {
			t.Errorf("%s sent without the file-downloads feature", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/cli/modules/8/":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"module":  map[string]any{"id": 8, "title": "Keygen", "section": 1, "number": 1},
				"version": 1,
				"files": []map[string]any{
					{"path": "keygen.py", "content": "print(0)\n", "mode": "644"},
					{"path": "keygenme", "mode": "755", "url": "modules/8/files/1/", "size": len("\x7fELF-binary"), "sha256": listedSHA},
				},
				"steps": []map[string]any{{"name": "run", "run": "true", "timeout": 5}},
			})
		case "/api/cli/modules/8/files/1/":
			w.Write(served)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func initInto(t *testing.T, srvURL string) (string, error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ACADEMY_CONFIG", filepath.Join(home, "config.json"))
	t.Setenv("ACADEMY_API_URL", srvURL)
	cfg := &Config{Token: "lla_test", Approved: map[string]int{}}
	work := filepath.Join(home, "ws")
	return work, cmdInit(&ui{out: io.Discard, err: io.Discard}, cfg, []string{"8", work})
}

func TestInitDownloadsAndVerifiesLabFiles(t *testing.T) {
	binary := []byte("\x7fELF-binary")
	srv := downloadServer(t, binary, sha(binary))
	defer srv.Close()

	work, err := initInto(t, srv.URL)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(work, "keygenme"))
	if err != nil || string(got) != string(binary) {
		t.Fatalf("binary not written: %q %v", got, err)
	}
	info, _ := os.Stat(filepath.Join(work, "keygenme"))
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode %v, want 0755", info.Mode().Perm())
	}
	// Inline files still work alongside downloads.
	if data, _ := os.ReadFile(filepath.Join(work, "keygen.py")); string(data) != "print(0)\n" {
		t.Fatalf("starter file not written: %q", data)
	}
	assertNoTempFiles(t, work)
}

func TestInitRefusesATamperedDownload(t *testing.T) {
	listed := []byte("\x7fELF-binary")
	served := []byte("\x7fELF-patchd") // same size, different bytes
	srv := downloadServer(t, served, sha(listed))
	defer srv.Close()

	work, err := initInto(t, srv.URL)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(work, "keygenme")); !os.IsNotExist(statErr) {
		t.Fatalf("a file that failed its checksum was left in place")
	}
	assertNoTempFiles(t, work)
}

func TestInitRefusesADownloadOfTheWrongSize(t *testing.T) {
	listed := []byte("\x7fELF-binary")
	served := append([]byte("\x7fELF-binary"), "-and-more"...)
	srv := downloadServer(t, served, sha(listed))
	defer srv.Close()

	work, err := initInto(t, srv.URL)
	if err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("expected a size error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(work, "keygenme")); !os.IsNotExist(statErr) {
		t.Fatalf("an oversized download was left in place")
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".academy-download-") {
			t.Fatalf("temporary download left behind: %s", e.Name())
		}
	}
}

// A server that lists one download with whatever size and checksum it's given.
func listingServer(t *testing.T, size int64, sum string, fileHandler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cli/modules/8/":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"module":  map[string]any{"id": 8, "title": "Keygen", "section": 1, "number": 1},
				"version": 1,
				"files":   []map[string]any{{"path": "keygenme", "mode": "755", "url": "modules/8/files/0/", "size": size, "sha256": sum}},
				"steps":   []map[string]any{{"name": "run", "run": "true", "timeout": 5}},
			})
		case "/api/cli/modules/8/files/0/":
			fileHandler(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestInitRejectsAMalformedChecksumWithoutCrashing(t *testing.T) {
	for _, sum := range []string{"", "abc", strings.Repeat("Z", 64)} {
		srv := listingServer(t, 4, sum, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("data")) })
		_, err := initInto(t, srv.URL)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "malformed checksum") {
			t.Fatalf("checksum %q: expected a malformed-checksum error, got %v", sum, err)
		}
	}
}

func TestInitRejectsAnImplausibleSize(t *testing.T) {
	for _, size := range []int64{-1, maxDownloadBytes + 1, 50 << 30} {
		srv := listingServer(t, size, sha([]byte("x")), func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("size %d: the file was requested anyway", size)
		})
		_, err := initInto(t, srv.URL)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "implausible size") {
			t.Fatalf("size %d: expected an implausible-size error, got %v", size, err)
		}
	}
}

func TestDownloadsDontFollowRedirects(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("followed a redirect (Authorization: %q)", r.Header.Get("Authorization"))
	}))
	defer elsewhere.Close()
	srv := listingServer(t, 4, sha([]byte("data")), func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/file", http.StatusFound)
	})
	defer srv.Close()
	if _, err := initInto(t, srv.URL); err == nil {
		t.Fatal("expected the redirect to be refused")
	}
}

func TestInitWithForceRefusesToWriteThroughASymlink(t *testing.T) {
	binary := []byte("\x7fELF-binary")
	srv := downloadServer(t, binary, sha(binary))
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("ACADEMY_CONFIG", filepath.Join(home, "config.json"))
	t.Setenv("ACADEMY_API_URL", srv.URL)

	// keygenme in the workspace is a link to a file outside it.
	work := filepath.Join(home, "ws")
	os.MkdirAll(work, 0o755)
	victim := filepath.Join(home, "victim")
	os.WriteFile(victim, []byte("precious"), 0o644)
	os.Symlink(victim, filepath.Join(work, "keygenme"))

	cfg := &Config{Token: "lla_test", Approved: map[string]int{}}
	err := cmdInit(&ui{out: io.Discard, err: io.Discard}, cfg, []string{"8", work, "-force"})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected a symlink refusal, got %v", err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "precious" {
		t.Fatalf("wrote through a symlink outside the workspace: %q", data)
	}
}

func TestCheckRealPathRefusesASymlinkedDirectory(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, "ws")
	outside := filepath.Join(home, "outside")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(outside, 0o755)
	os.Symlink(outside, filepath.Join(work, "src"))
	if err := checkRealPath(work, filepath.Join(work, "src", "authorized_keys")); err == nil {
		t.Fatal("a write through a symlinked directory was allowed")
	}
	if err := checkRealPath(work, filepath.Join(work, "keygen.py")); err != nil {
		t.Fatalf("an ordinary path was refused: %v", err)
	}
}
