package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Self-update: every run, academy compares its own binary with the release
// the site publishes (SHA256SUMS.txt, from build-release.sh) and, if they
// differ, installs that release over itself and runs the same command again.
//
// The release lists two checksums per platform: the archive install.sh
// downloads (academy-linux-amd64.tar.gz) and the binary inside it
// (academy-linux-amd64). The binary's is what a running academy compares
// against; the archive's verifies the download.
//
// Never in the way: any failure (offline, a slow site, an old release
// without binary checksums, a folder it can't write) leaves the current
// binary running the command. Development builds (version "dev") and
// ACADEMY_NO_UPDATE=1 never update.

const (
	defaultDownloadURL = "https://lowlevel.academy/downloads/academy"
	updateCheckTimeout = 4 * time.Second
	updateTimeout      = 2 * time.Minute
	maxBinaryBytes     = 64 << 20
)

// downloadURL is where releases are published, as for install.sh.
func downloadURL() string {
	if u := os.Getenv("ACADEMY_DOWNLOAD_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultDownloadURL
}

func updatesDisabled() bool {
	return version == "dev" || os.Getenv("ACADEMY_NO_UPDATE") == "1" || runtime.GOOS == "windows"
}

// releaseSums parses SHA256SUMS.txt: name -> sha256.
func releaseSums(r io.Reader) map[string]string {
	sums := map[string]string{}
	s := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 2 && len(fields[0]) == 64 {
			sums[strings.TrimPrefix(fields[1], "*")] = fields[0]
		}
	}
	return sums
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// selfUpdate brings academy up to date with the published release and, if it
// replaced itself, re-runs args on the new binary (it doesn't return then).
// Problems are reported on u.err but never stop the command.
func selfUpdate(u *ui, args []string) {
	if updatesDisabled() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	updated, err := updateBinary(exe, downloadURL(), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		var notWritable *notWritableError
		if errors.As(err, &notWritable) {
			u.printf("%s A new academy is out, but %s isn't writable. Update with:\n  curl -fsSL https://lowlevel.academy/install.sh | sh\n", u.yellow("!"), filepath.Dir(exe))
		}
		return
	}
	if !updated {
		return
	}
	fmt.Fprintln(u.err, u.dim("academy updated to the latest release"))
	// Run the command again on the new binary, so it's what this run uses.
	_ = syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
}

type notWritableError struct{ dir string }

func (e *notWritableError) Error() string { return e.dir + " is not writable" }

// updateBinary replaces exe with the published build for goos/goarch if its
// checksum differs, verifying both the archive and the binary inside it.
// It reports whether it replaced exe.
func updateBinary(exe, base, goos, goarch string) (bool, error) {
	client := &http.Client{Timeout: updateCheckTimeout}
	resp, err := client.Get(base + "/SHA256SUMS.txt")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("SHA256SUMS.txt: %s", resp.Status)
	}
	sums := releaseSums(resp.Body)
	name := "academy-" + goos + "-" + goarch
	wantBinary, wantArchive := sums[name], sums[name+".tar.gz"]
	if wantBinary == "" || wantArchive == "" {
		return false, nil // a release without binary checksums, or no build for this platform
	}
	have, err := fileSHA256(exe)
	if err != nil {
		return false, err
	}
	if have == wantBinary {
		return false, nil
	}

	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".academy-update-*")
	if err != nil {
		return false, &notWritableError{dir}
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	slow := &http.Client{Timeout: updateTimeout}
	archive, err := slow.Get(base + "/" + name + ".tar.gz")
	if err != nil {
		return false, err
	}
	defer archive.Body.Close()
	if archive.StatusCode != http.StatusOK {
		return false, fmt.Errorf("%s.tar.gz: %s", name, archive.Status)
	}
	archiveHash := sha256.New()
	binaryHash := sha256.New()
	if err := extractAcademy(io.TeeReader(io.LimitReader(archive.Body, maxBinaryBytes), archiveHash), io.MultiWriter(tmp, binaryHash)); err != nil {
		return false, err
	}
	// Drain the rest of the archive so its checksum covers every byte.
	if _, err := io.Copy(archiveHash, io.LimitReader(archive.Body, maxBinaryBytes)); err != nil {
		return false, err
	}
	if hex.EncodeToString(archiveHash.Sum(nil)) != wantArchive {
		return false, errors.New("downloaded archive doesn't match SHA256SUMS.txt")
	}
	if hex.EncodeToString(binaryHash.Sum(nil)) != wantBinary {
		return false, errors.New("downloaded binary doesn't match SHA256SUMS.txt")
	}
	if err := tmp.Chmod(0o755); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	// Atomic on the same filesystem; a running academy keeps its old inode.
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return false, &notWritableError{dir}
	}
	return true, nil
}

// extractAcademy copies the `academy` file out of a release tar.gz.
func extractAcademy(r io.Reader, w io.Writer) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return errors.New("no academy binary in the release archive")
		}
		if err != nil {
			return err
		}
		if filepath.Base(hdr.Name) == "academy" && hdr.Typeflag == tar.TypeReg {
			_, err := io.Copy(w, io.LimitReader(tr, maxBinaryBytes))
			if err != nil {
				return err
			}
			// Read to the end of the gzip stream so the archive hash is complete.
			_, _ = io.Copy(io.Discard, gz)
			return nil
		}
	}
}
