//go:build !windows

package board

import (
	"os/exec"
	"syscall"
)

// isolateHook runs the hook in its own process group so a timeout kills the
// shell and everything it started, not just the shell.
func isolateHook(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
