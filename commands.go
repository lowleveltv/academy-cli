package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// checksFailedError means the commands ran and the server graded them as
// failing. The details have already been printed.
type checksFailedError struct{}

func (checksFailedError) Error() string { return "checks failed" }

// --- login / logout / whoami ---------------------------------------------

func cmdLogin(u *ui, cfg *Config) error {
	client := newClient(cfg)
	client.Token = ""

	hostname, _ := os.Hostname()
	var start DeviceStart
	if err := client.do("POST", "device/", map[string]string{"client_name": "academy on " + hostname}, &start); err != nil {
		return err
	}

	// On the site this CLI is using, not necessarily the server's FRONTEND_URL.
	activate := webLink(client.BaseURL, start.VerificationURIComplete)
	u.println("To link this machine to your Low Level Academy account, open")
	u.println()
	u.printf("    %s\n", u.cyan(activate))
	u.println()
	u.printf("and check that it shows the code %s\n", u.bold(start.UserCode))
	if isTerminal(os.Stdout) {
		openBrowser(activate)
	}
	u.println(u.dim("Waiting for approval..."))

	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)

	for time.Now().Before(deadline) {
		time.Sleep(interval)
		var tok DeviceToken
		err := client.do("POST", "device/token/", map[string]string{"device_code": start.DeviceCode}, &tok)
		if err == nil {
			cfg.Token = tok.Token
			cfg.Username = tok.Username
			if env := os.Getenv("ACADEMY_API_URL"); env != "" {
				cfg.APIURL = env
			}
			if err := cfg.save(); err != nil {
				return fmt.Errorf("logged in, but could not save the token: %w", err)
			}
			u.printf("%s Logged in as %s\n", u.green("✓"), u.bold(tok.Username))
			return nil
		}

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			return err
		}
		switch apiErr.Code {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return errors.New("login was declined in the browser")
		case "expired_token":
			return errors.New("the code expired; run `academy login` again")
		default:
			return err
		}
	}
	return errors.New("the code expired; run `academy login` again")
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch goos() {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	_ = cmd.Start()
}

func cmdLogout(u *ui, cfg *Config) error {
	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		u.println("Not logged in.")
		return nil
	}
	err := client.do("POST", "logout/", nil, nil)
	var apiErr *APIError
	if err != nil && !(errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized) {
		return err
	}
	cfg.Token, cfg.Username = "", ""
	if err := cfg.save(); err != nil {
		return err
	}
	u.println("Logged out; this machine's token is revoked.")
	return nil
}

func cmdWhoAmI(u *ui, cfg *Config) error {
	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		return err
	}
	var me WhoAmIResponse
	if err := client.do("GET", "whoami/", nil, &me); err != nil {
		return err
	}
	plan := "free"
	if me.Paid {
		plan = "subscribed"
	}
	u.printf("%s  %s XP  %s  %s\n", u.bold(me.Username), strconv.Itoa(me.XP), plan, u.dim(client.BaseURL))
	return nil
}

// --- status / doctor -----------------------------------------------------

func parseID(args []string, what string) (LabID, error) {
	if len(args) < 1 {
		return "", fmt.Errorf("missing %s id", what)
	}
	parse, example := parseLabID, "a UUID like 3f2b9c1e-..."
	if what == "course" {
		parse, example = parseCourseID, "a course name like computer-fundamentals"
	}
	id, ok := parse(args[0])
	if !ok {
		return "", fmt.Errorf("%s id must be a number or %s, got %q", what, example, args[0])
	}
	return id, nil
}

func cmdStatus(u *ui, cfg *Config, args []string) error {
	courseID, err := parseID(args, "course")
	if err != nil {
		return err
	}
	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		return err
	}
	var progress CourseProgress
	if err := client.do("GET", fmt.Sprintf("courses/%s/", courseID), nil, &progress); err != nil {
		return err
	}

	done, total := 0, 0
	u.println(u.bold(progress.Course.Title))
	for _, m := range progress.Modules {
		if m.Type == "header" {
			u.printf("\n  %s\n", u.bold(fmt.Sprintf("%d. %s", m.Section, m.Title)))
			continue
		}
		total++
		mark := u.dim("○")
		switch {
		case m.Complete:
			mark = u.green("✓")
			done++
		case m.Locked:
			mark = u.dim("🔒")
		}
		line := fmt.Sprintf("  %s %d.%d %s", mark, m.Section, m.Number, m.Title)
		if m.HasCheck && !m.Locked && m.ID != "" {
			line += "  " + u.cyan(fmt.Sprintf("academy init %s", m.ID))
		}
		u.println(line)
	}
	u.printf("\n%d of %d modules complete.", done, total)
	if progress.HasToolchain {
		u.printf(" Check your setup with %s", u.cyan(fmt.Sprintf("academy doctor %s", courseID)))
	}
	u.println()
	return nil
}

func cmdDoctor(u *ui, cfg *Config, args []string) error {
	courseID, err := parseID(args, "course")
	if err != nil {
		return err
	}
	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		return err
	}
	var toolchain Toolchain
	if err := client.do("GET", fmt.Sprintf("courses/%s/toolchain/", courseID), nil, &toolchain); err != nil {
		return err
	}

	u.printf("Checking your toolchain for %s\n", u.bold(toolchain.Course.Title))
	results := make([]StepResult, 0, len(toolchain.Tools))
	for _, tool := range toolchain.Tools {
		step := CheckStep{Name: tool.Name, Run: tool.Command, Timeout: 30}
		results = append(results, runStep(context.Background(), ".", step, io.Discard, io.Discard))
	}

	var verdict DoctorResponse
	body := map[string]any{"results": results, "client": clientInfo()}
	if err := client.do("POST", fmt.Sprintf("courses/%s/toolchain/", courseID), body, &verdict); err != nil {
		return err
	}

	for _, t := range verdict.Tools {
		status := u.green("✓")
		if !t.OK {
			status = u.red("✗")
			if !t.Required {
				status = u.yellow("!")
			}
		}
		line := fmt.Sprintf("  %s %-22s", status, t.Name)
		if t.Version != "" {
			line += " " + t.Version
		}
		if t.Problem != "" {
			line += "  " + t.Problem
			if !t.Required {
				line += u.dim(" (needed later in the course)")
			}
		}
		u.println(line)
		if !t.OK && t.InstallHint != "" {
			u.printf("      %s\n", u.dim(wrap(t.InstallHint, 70, "      ")))
		}
	}
	if !verdict.OK {
		u.println("\nSome required tools are missing; fix those before starting the labs.")
		return checksFailedError{}
	}
	u.println("\nReady.")
	return nil
}

// --- init ------------------------------------------------------------------

var slugUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

func workspaceName(check *ModuleCheck) string {
	if w := check.Workspace; w != "" && !strings.ContainsAny(w, `/\`) && w != "." && w != ".." {
		return w
	}
	slug := strings.Trim(slugUnsafe.ReplaceAllString(strings.ToLower(check.Module.Title), "-"), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	return fmt.Sprintf("%d.%d-%s", check.Module.Section, check.Module.Number, slug)
}

// safeJoin resolves a server-supplied relative path inside dir, refusing
// anything that would land outside it.
func safeJoin(dir, rel string) (string, error) {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "~") {
		return "", fmt.Errorf("refusing absolute path %q", rel)
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	back, err := filepath.Rel(dir, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("refusing path %q outside the workspace", rel)
	}
	return full, nil
}

func cmdInit(u *ui, cfg *Config, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing files")
	// Accept flags before or after the positional arguments.
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	moduleID, err := parseID(fs.Args(), "lab")
	if err != nil {
		return err
	}

	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		return err
	}
	check, err := fetchCheck(client, moduleID)
	if err != nil {
		return err
	}

	dir := workspaceName(check)
	if fs.NArg() > 1 {
		dir = fs.Arg(1)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for _, f := range check.Files {
		path, err := safeJoin(dir, f.Path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); err == nil && !*force {
			u.printf("  %s %s %s\n", u.yellow("!"), f.Path, u.dim("exists, kept (use -force to overwrite)"))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		// A symlink in the workspace mustn't redirect the write elsewhere.
		if err := checkRealPath(dir, path); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if f.Mode == "755" {
			mode = 0o755
		}
		if f.URL != "" {
			if err := downloadFile(client, f, path, mode); err != nil {
				return fmt.Errorf("%s: %w", f.Path, err)
			}
			u.printf("  %s %s %s\n", u.green("+"), f.Path, u.dim(fmt.Sprintf("(downloaded, %s, sha256 verified)", humanSize(f.Size))))
			continue
		}
		if err := os.WriteFile(path, []byte(f.Content), mode); err != nil {
			return err
		}
		u.printf("  %s %s\n", u.green("+"), f.Path)
	}

	ws := &Workspace{ModuleID: check.Module.ID, Title: check.Module.Title}
	if err := ws.save(dir); err != nil {
		return err
	}

	u.printf("\n%s %d.%d %s\n", u.bold("Workspace ready:"), check.Module.Section, check.Module.Number, check.Module.Title)
	u.printf("Read the module at %s\n\n", u.cyan(webLink(client.BaseURL, check.Module.URL)))
	u.printf("  cd %s\n", dir)
	if check.UsesShell {
		u.printf("  academy shell    %s\n", u.dim("# do the lab in here: it checks commands you run"))
	}
	u.printf("  academy run      %s\n", u.dim("# try it; nothing is recorded"))
	u.printf("  academy submit   %s\n", u.dim("# record completion when it passes"))
	return nil
}

// reorderFlags moves -flags ahead of positional arguments, since the flag
// package stops at the first non-flag and `academy run 45 -y` is natural to type.
func reorderFlags(args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			// -dir takes a value unless written as -dir=...
			if (a == "-dir" || a == "--dir") && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

// checkRealPath refuses a write that symlinks would take outside the
// workspace: a symlinked directory on the way (src -> ~/.ssh), or a symlink
// at the file itself, which os.WriteFile would follow under -force.
func checkRealPath(workspace, path string) error {
	realRoot, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(realRoot, realDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to write %s: a symlink points it outside the workspace", path)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to write %s: it's a symlink", path)
	}
	return nil
}

// Bounds on what the server may ask us to download: a lab file is at most
// 50 MB on the server, so anything far past that is a broken response.
const maxDownloadBytes = 100 << 20

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// downloadFile fetches a lab file into a temporary file beside path,
// checks its size and sha256 against what the lab listed, and only then
// moves it into place, so a failed or tampered download leaves nothing.
func downloadFile(client *Client, f CheckFile, path string, mode os.FileMode) error {
	if f.Size < 0 || f.Size > maxDownloadBytes {
		return fmt.Errorf("the server listed an implausible size (%d bytes)", f.Size)
	}
	if !sha256Hex.MatchString(f.SHA256) {
		return fmt.Errorf("the server sent a malformed checksum")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".academy-download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once it's been renamed

	hash := sha256.New()
	// One byte past the listed size, so an oversized file is caught.
	n, err := client.download(f.URL, io.MultiWriter(tmp, hash), f.Size+1)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != f.Size {
		return fmt.Errorf("download was %d bytes, expected %d; try again", n, f.Size)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("download doesn't match its checksum (got %s, expected %s); try again", got[:12], f.SHA256[:12])
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func fetchCheck(client *Client, moduleID LabID) (*ModuleCheck, error) {
	var check ModuleCheck
	if err := client.do("GET", fmt.Sprintf("modules/%s/", moduleID), nil, &check); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden {
			if url, ok := apiErr.Body["upgrade_url"].(string); ok {
				return nil, fmt.Errorf("%s: %s", apiErr.Code, webLink(client.BaseURL, url))
			}
		}
		return nil, err
	}
	return &check, nil
}

// --- run / submit -------------------------------------------------------

func cmdRun(u *ui, cfg *Config, args []string, mode string) error {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	dir := fs.String("dir", ".", "workspace directory")
	yes := fs.Bool("y", false, "don't ask before running commands")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}

	var moduleID LabID
	if fs.NArg() > 0 {
		id, err := parseID(fs.Args(), "lab")
		if err != nil {
			return err
		}
		moduleID = id
	} else {
		ws, err := loadWorkspace(*dir)
		if err != nil {
			return fmt.Errorf("no lab id given and %s has no %s; run `academy init <lab-id>` first or pass an id", *dir, workspaceFile)
		}
		moduleID = ws.ModuleID
	}

	client := newClient(cfg)
	if err := client.requireAuth(); err != nil {
		return err
	}
	check, err := fetchCheck(client, moduleID)
	if err != nil {
		return err
	}

	u.printf("%s %d.%d %s\n", u.bold(check.Module.CourseTitle+" ·"), check.Module.Section, check.Module.Number, check.Module.Title)
	if mode == "submit" && check.Complete {
		u.println(u.dim("You've already completed this module; submitting again won't change your progress."))
	}

	if err := confirmCommands(u, cfg, check, *dir, *yes); err != nil {
		return err
	}

	// Ctrl-C stops the current command and abandons the run without
	// sending anything.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	runID := newRunID()
	live := newLiveReporter(client, moduleID, check.Version, mode, runID)
	live.started()

	results := make([]StepResult, 0, len(check.Steps))
	for i, step := range check.Steps {
		u.printf("\n%s %s %s\n", u.cyan(fmt.Sprintf("[%d/%d]", i+1, len(check.Steps))), u.bold(step.Name), u.dim(fmt.Sprintf("(timeout %ds)", step.Timeout)))
		for _, line := range strings.Split(strings.TrimRight(step.Run, "\n"), "\n") {
			u.printf("%s %s\n", u.dim("$"), u.dim(line))
		}
		live.stepStarted(step.Name)
		result := runStep(ctx, *dir, step, u.out, u.err)
		if ctx.Err() != nil {
			live.close(0)
			return errors.New("interrupted; nothing was submitted")
		}
		live.stepFinished(result)
		status := fmt.Sprintf("exit %d in %.1fs", result.ExitCode, float64(result.DurationMS)/1000)
		if result.TimedOut {
			status = fmt.Sprintf("timed out after %ds", step.Timeout)
		}
		if result.Error != "" {
			status = "could not run: " + result.Error
		}
		u.println(u.dim("→ " + status))
		results = append(results, result)
	}

	live.close(5 * time.Second)

	var resp RunResponse
	body := map[string]any{"mode": mode, "version": check.Version, "results": results, "client": clientInfo(), "run_id": runID}
	var transcript []TranscriptCommand
	if check.UsesShell {
		// What `academy shell` recorded in this workspace; [] if never used.
		transcript = transcriptForUpload(*dir)
		if transcript == nil {
			transcript = []TranscriptCommand{}
		}
		body["transcript"] = transcript
	}
	if err := client.do("POST", fmt.Sprintf("modules/%s/runs/", moduleID), body, &resp); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
			return errors.New("this module's checks were updated while you were running them; run the command again")
		}
		return err
	}

	u.printEvaluation(&resp)
	u.println()

	if !resp.Passed {
		u.println(u.red("Not passing yet.") + " Fix the first failing step and run again.")
		if check.UsesShell && len(transcript) == 0 {
			u.printf("This lab checks commands you run: do them inside %s in this folder.\n", u.cyan("academy shell"))
		}
		return checksFailedError{}
	}

	switch {
	case mode == "run":
		u.printf("%s Run %s to record it.\n", u.green("All checks pass."), u.cyan("academy submit"))
	case resp.Completed:
		u.printf("%s +%d XP (%d total)\n", u.green("Module complete!"), resp.XPAwarded, resp.XP)
	case resp.AlreadyComplete:
		u.println(u.green("All checks pass.") + " This module was already complete.")
	}

	if next := resp.NextModule; next != nil {
		u.printf("Next up: %d.%d %s", next.Section, next.Number, next.Title)
		if next.HasCheck && next.ID != "" {
			u.printf("  %s", u.cyan(fmt.Sprintf("academy init %s", next.ID)))
		}
		u.println()
	}
	return nil
}

// confirmCommands shows the commands about to run and asks before running
// them, once per version of a module's check. The commands come from the
// server, so the user should see what will execute on their machine.
func confirmCommands(u *ui, cfg *Config, check *ModuleCheck, dir string, yes bool) error {
	if yes || cfg.approvedVersion(check.Module.ID) == check.Version {
		return nil
	}

	u.println("\nThis will run the following commands in " + u.bold(dir) + ":")
	for _, step := range check.Steps {
		u.printf("\n  %s\n", u.bold(step.Name))
		for _, line := range strings.Split(strings.TrimRight(step.Run, "\n"), "\n") {
			u.printf("    %s\n", line)
		}
	}
	u.println()

	if !isTerminal(os.Stdin) {
		return errors.New("not a terminal; re-run with -y to accept these commands")
	}
	fmt.Fprint(u.out, "Run them? [y/N] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "y" && answer != "yes" {
		return errors.New("cancelled")
	}

	cfg.approve(check.Module.ID, check.Version)
	if err := cfg.save(); err != nil {
		u.printf("%s could not remember this approval: %v\n", u.yellow("warning:"), err)
	}
	return nil
}
