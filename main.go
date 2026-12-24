// academy is the Low Level Academy command line tool.
//
// It runs a module's hands-on work on your machine and reports the result,
// so finishing a lab locally counts towards your course progress. The server
// decides what to run and what passing means; this tool runs the commands,
// shows you their output, and sends the results back to be graded.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
)

// Overridden at release time with -ldflags "-X main.version=...".
var version = "dev"

func goos() string   { return runtime.GOOS }
func goarch() string { return runtime.GOARCH }

const usage = `academy - run Low Level Academy labs from your terminal

Usage:
  academy login                     Link this machine to your account
  academy logout                    Revoke this machine's token
  academy whoami                    Show who you're logged in as
  academy status <course>           Course outline and your progress
  academy doctor <course>           Check your toolchain for a course
  academy init <lab-id> [dir]       Create a workspace with the module's starter files
  academy run [lab-id]              Run the module's checks without recording progress
  academy submit [lab-id]           Run the checks and record completion if they pass
  academy shell [dir]               Start a recorded shell in a workspace, for labs
                                    that check the commands you run

run and submit take the module from the workspace in the current directory
when no id is given. Flags for run and submit:
  -dir <path>   Workspace to run in (default: current directory)
  -y            Don't ask before running the module's commands

Environment:
  ACADEMY_API_URL   API server (default ` + defaultAPIURL + `)
  ACADEMY_WEB_URL   Web app for browser links like login (default: the API
                    URL when it isn't the default, e.g. a local dev server)
  ACADEMY_NO_UPDATE Set to 1 to stop academy updating itself to the release
                    published at ACADEMY_DOWNLOAD_URL (default
                    ` + defaultDownloadURL + `)
  NO_COLOR          Disable colored output
`

func main() {
	// Keep up with the published release first (update.go); if academy
	// replaces itself it re-runs this command on the new binary.
	selfUpdate(newUI(), os.Args[1:])
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	u := newUI()
	if len(args) == 0 {
		fmt.Fprint(u.err, usage)
		return 2
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(u.err, u.red("error:"), err)
		return 1
	}

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "login":
		err = cmdLogin(u, cfg)
	case "logout":
		err = cmdLogout(u, cfg)
	case "whoami":
		err = cmdWhoAmI(u, cfg)
	case "status":
		err = cmdStatus(u, cfg, rest)
	case "doctor":
		err = cmdDoctor(u, cfg, rest)
	case "init":
		err = cmdInit(u, cfg, rest)
	case "run":
		err = cmdRun(u, cfg, rest, "run")
	case "submit":
		err = cmdRun(u, cfg, rest, "submit")
	case "shell":
		err = cmdShell(u, rest)
	case "version", "-v", "--version":
		u.println("academy", version)
	case "help", "-h", "--help":
		fmt.Fprint(u.out, usage)
	default:
		fmt.Fprintf(u.err, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}

	var failed checksFailedError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &failed):
		// Already reported step by step; a distinct exit code lets scripts
		// tell "checks failed" from "academy itself failed".
		return 3
	case errors.Is(err, flag.ErrHelp):
		return 2
	default:
		fmt.Fprintln(u.err, u.red("error:"), err)
		return 1
	}
}
