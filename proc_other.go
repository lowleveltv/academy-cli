//go:build !unix

package main

import "os/exec"

// The course toolchains are Linux and macOS only; on other platforms steps
// still run, but a timeout stops only the top-level process.
func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func exitCode(err *exec.ExitError) int {
	return err.ExitCode()
}
