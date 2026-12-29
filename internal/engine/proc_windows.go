//go:build windows

package engine

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

// hideWindow keeps a child of the window client from opening a console.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// ownGroup does nothing on Windows: kill ends the process tree by its id.
func ownGroup(*exec.Cmd) {}

// terminate ends cmd and the processes that it started. Windows has no
// signal that asks a program without a console to end.
func terminate(cmd *exec.Cmd) { kill(cmd) }

// kill ends cmd and the processes that it started.
func kill(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	tree := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	hideWindow(tree)
	if tree.Run() != nil {
		_ = cmd.Process.Kill()
	}
}
