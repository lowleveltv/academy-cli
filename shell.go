package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
)

// Where `academy shell` keeps its files, inside the workspace.
const (
	shellDir          = ".academy"
	transcriptFile    = "transcript.json"
	shellRCFile       = "bashrc"
	shellSessionFile  = "session.log"
	transcriptUpload  = 100     // most recent commands sent with run/submit
	transcriptOutTail = 8 << 10 // bytes of each command's output sent
)

// shellRC is the bash startup file `academy shell` uses: the learner's own
// ~/.bashrc, then the same markers as the browser sandbox's shell (see
// transcript.go) so each command and its output can be told apart.
const shellRC = `# Written by "academy shell": your usual bash settings, plus invisible
# markers around each command so the lab's checks can see what you ran.
[ -f ~/.bashrc ] && . ~/.bashrc
unset HISTCONTROL HISTIGNORE
# GDB on Ubuntu otherwise asks about debuginfod every time it starts, as it
# doesn't in the browser sandbox.
unset DEBUGINFOD_URLS
__academy_mark_start() {
	local line
	line=$(HISTTIMEFORMAT= builtin history 1 | sed -E '1s/^ *[0-9]+\*? +//')
	printf '\033]6973;C;%s\007' "$(printf '%s' "$line" | base64 | tr -d '\n')"
}
__academy_after() {
	local rc=$?
	printf '\033]6973;D;%s\007' "$rc"
	return $rc
}
PS0='$(__academy_mark_start)'
PROMPT_COMMAND="__academy_after${PROMPT_COMMAND:+; $PROMPT_COMMAND}"
PS1="(academy) ${PS1:-\$ }"
`

var bashVersion = regexp.MustCompile(`version (\d+)\.(\d+)`)

// cmdShell starts a recorded bash in a lab workspace. Labs that check
// commands you ran (GDB sessions, strace, ...) are graded from it.
func cmdShell(u *ui, args []string) error {
	fs := flag.NewFlagSet("shell", flag.ContinueOnError)
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	ws, err := loadWorkspace(dir)
	if err != nil {
		return fmt.Errorf("%s isn't a lab workspace; run `academy init <lab-id>` and then `academy shell` in the folder it creates", dir)
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		return errors.New("academy shell needs bash")
	}
	// PS0, which marks where a command starts, arrived in bash 4.4.
	out, _ := exec.Command(bash, "--version").Output()
	if m := bashVersion.FindSubmatch(out); m != nil {
		major, _ := strconv.Atoi(string(m[1]))
		minor, _ := strconv.Atoi(string(m[2]))
		if major < 4 || (major == 4 && minor < 4) {
			return fmt.Errorf("academy shell needs bash 4.4 or newer; %s is %d.%d", bash, major, minor)
		}
	}
	script, err := exec.LookPath("script")
	if err != nil {
		return errors.New("academy shell needs the `script` command (util-linux on Linux)")
	}

	state := filepath.Join(dir, shellDir)
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	rc := filepath.Join(state, shellRCFile)
	if err := os.WriteFile(rc, []byte(shellRC), 0o644); err != nil {
		return err
	}
	session := filepath.Join(state, shellSessionFile)
	_ = os.Remove(session)

	var cmd *exec.Cmd
	if runtime.GOOS == "linux" {
		cmd = exec.Command(script, "-q", "-f", "-c", fmt.Sprintf("%q --rcfile %q -i", bash, rc), session)
	} else {
		cmd = exec.Command(script, "-q", "-F", session, bash, "--rcfile", rc, "-i")
	}
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	u.printf("%s %s\n", u.bold("Lab shell for"), ws.Title)
	u.println(u.dim("Commands you run here, and their output, are recorded so the lab's checks can see them;"))
	u.println(u.dim("they're sent with `academy run` and `academy submit`. Type `exit` when you're done."))
	_ = cmd.Run() // the shell's exit status is the learner's last command's

	n, err := saveSession(dir, session)
	_ = os.Remove(session)
	if err != nil {
		return err
	}
	u.printf("\nRecorded %d command(s). Run %s to check them.\n", n, u.cyan("academy run"))
	return nil
}

// saveSession splits a recorded session into commands and appends them to
// the workspace's transcript, keeping the most recent.
func saveSession(dir, session string) (int, error) {
	if _, err := os.Stat(session); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	recorded := parseSession(session)

	all := append(loadTranscript(dir), recorded...)
	if len(all) > transcriptMaxCommands {
		all = all[len(all)-transcriptMaxCommands:]
	}
	encoded, err := json.Marshal(all)
	if err != nil {
		return 0, err
	}
	return len(recorded), os.WriteFile(filepath.Join(dir, shellDir, transcriptFile), encoded, 0o644)
}

// loadTranscript returns the commands `academy shell` recorded in a
// workspace, oldest first; none if it was never used.
func loadTranscript(dir string) []TranscriptCommand {
	data, err := os.ReadFile(filepath.Join(dir, shellDir, transcriptFile))
	if err != nil {
		return nil
	}
	var commands []TranscriptCommand
	if json.Unmarshal(data, &commands) != nil {
		return nil
	}
	return commands
}

// parseSession splits a recording into commands; none if it doesn't exist.
func parseSession(path string) []TranscriptCommand {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	log := newTranscriptLog()
	rec := newTranscriptRecorder(log)
	_, _ = io.Copy(rec, f)
	rec.Close()
	return log.Commands()
}

// transcriptForUpload is what run/submit send: the most recent commands,
// each with the tail of its output. That includes the `academy shell` that's
// still open, if any: learners run `academy run` from inside it, before its
// commands are saved on exit (script -f keeps the recording up to date).
func transcriptForUpload(dir string) []TranscriptCommand {
	commands := append(loadTranscript(dir), parseSession(filepath.Join(dir, shellDir, shellSessionFile))...)
	if len(commands) > transcriptUpload {
		commands = commands[len(commands)-transcriptUpload:]
	}
	for i := range commands {
		if out := commands[i].Output; len(out) > transcriptOutTail {
			commands[i].Output = out[len(out)-transcriptOutTail:]
		}
	}
	return commands
}
