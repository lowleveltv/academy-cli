package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func releaseArchive(t *testing.T, binary []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "academy", Mode: 0o755, Size: int64(len(binary)), Typeflag: tar.TypeReg})
	tw.Write(binary)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// A fake download site serving one release for linux/amd64.
func releaseSite(t *testing.T, binary []byte, sums string) *httptest.Server {
	archive := releaseArchive(t, binary)
	if sums == "" {
		sums = fmt.Sprintf("%s  academy-linux-amd64.tar.gz\n%s  academy-linux-amd64\n", sum(archive), sum(binary))
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			fmt.Fprint(w, sums)
		case "/academy-linux-amd64.tar.gz":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
}

func installed(t *testing.T, content string) string {
	exe := filepath.Join(t.TempDir(), "academy")
	os.WriteFile(exe, []byte(content), 0o755)
	return exe
}

func TestUpdateReplacesAnOutdatedBinary(t *testing.T) {
	site := releaseSite(t, []byte("new build"), "")
	defer site.Close()
	exe := installed(t, "old build")
	updated, err := updateBinary(exe, site.URL, "linux", "amd64")
	if err != nil || !updated {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
	got, _ := os.ReadFile(exe)
	info, _ := os.Stat(exe)
	if string(got) != "new build" || info.Mode().Perm() != 0o755 {
		t.Fatalf("binary now %q mode %v", got, info.Mode())
	}
}

func TestUpToDateBinaryIsLeftAlone(t *testing.T) {
	site := releaseSite(t, []byte("same build"), "")
	defer site.Close()
	exe := installed(t, "same build")
	if updated, err := updateBinary(exe, site.URL, "linux", "amd64"); err != nil || updated {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
}

func TestTamperedDownloadIsRejected(t *testing.T) {
	// The checksums promise one binary; the archive holds another.
	promised := fmt.Sprintf("%s  academy-linux-amd64.tar.gz\n%s  academy-linux-amd64\n", sum([]byte("x")), sum([]byte("good")))
	site := releaseSite(t, []byte("evil"), promised)
	defer site.Close()
	exe := installed(t, "old build")
	if updated, err := updateBinary(exe, site.URL, "linux", "amd64"); err == nil || updated {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "old build" {
		t.Fatalf("binary was replaced with %q", got)
	}
}

func TestOldReleasesWithoutBinarySumsAndOfflineSitesChangeNothing(t *testing.T) {
	archiveOnly := releaseSite(t, []byte("new"), fmt.Sprintf("%s  academy-linux-amd64.tar.gz\n", sum([]byte("whatever"))))
	defer archiveOnly.Close()
	exe := installed(t, "old build")
	if updated, err := updateBinary(exe, archiveOnly.URL, "linux", "amd64"); err != nil || updated {
		t.Fatalf("archive-only release: updated=%v err=%v", updated, err)
	}
	if updated, _ := updateBinary(exe, "http://127.0.0.1:1", "linux", "amd64"); updated {
		t.Fatal("updated from an unreachable site")
	}
}

func TestDevBuildsNeverUpdate(t *testing.T) {
	if version == "dev" && !updatesDisabled() {
		t.Fatal("a dev build must not update itself")
	}
	t.Setenv("ACADEMY_NO_UPDATE", "1")
	if !updatesDisabled() {
		t.Fatal("ACADEMY_NO_UPDATE=1 must disable updates")
	}
}
