//go:build !windows

package task

import (
	"os/exec"
	"syscall"
)

// killProcessTreeOnCancel runs the command in its own process group and kills the whole group
// when its context is canceled, so child processes of a script (e.g. a sleep in a shell script) stop too.
func killProcessTreeOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
