//go:build !windows

package engine

import (
	"os/exec"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

// ownGroup gives cmd a process group of its own, so that terminate reaches the
// processes that it starts, and a Ctrl+C in the terminal of loop does not.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminate asks cmd and the processes that it started to end.
func terminate(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
}

// kill ends cmd and the processes that it started.
func kill(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
