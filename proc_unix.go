//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// Fuzzers fork workers and shells start children; run each step in its own
// process group so a timeout can stop all of them, not just `sh`.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// exitCode reports a signal death as 128+signal, the way a shell would, so
// "killed by SIGABRT" reads as 134 rather than -1.
func exitCode(err *exec.ExitError) int {
	if status, ok := err.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return err.ExitCode()
}
