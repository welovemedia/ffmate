//go:build windows

package task

import "os/exec"

// killProcessTreeOnCancel keeps the default behavior on windows: the process is killed when its context is canceled.
func killProcessTreeOnCancel(_ *exec.Cmd) {}
