// Package daemon installs ffmate as a background service of the current user:
// a launchd LaunchAgent on macOS, a systemd user unit on Linux and a scheduled task
// started at logon on Windows. No administrator rights are needed.
package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrNotInstalled is returned if an operation requires an installed service
var ErrNotInstalled = errors.New("the service is not installed")

// Spec describes the service to install
type Spec struct {
	// Executable is the absolute path of the ffmate binary
	Executable string
	// ServerArgs are the flags of the server command, e.g. "--port=8080"
	ServerArgs []string
}

// command returns the command line of the service. The server args come last, so they win over the defaults.
func (s Spec) command(extra ...string) []string {
	args := append([]string{s.Executable, "server", "--no-ui"}, extra...)
	return append(args, s.ServerArgs...)
}

// Status of the installed service
type Status struct {
	// Manager is the service manager, e.g. "launchd"
	Manager string `json:"manager"`
	// Name of the service in its manager
	Name string `json:"name"`
	// Definition is the path of the service definition, if it is a file
	Definition string   `json:"definition,omitempty"`
	Command    []string `json:"command,omitempty"`
	// Logs is the log file, or the command showing the logs
	Logs string `json:"logs,omitempty"`
	URL  string `json:"url,omitempty"`
	// Detail is extra information from the service manager
	Detail string `json:"detail,omitempty"`
	// PID of the running service, if the service manager knows it
	PID       int  `json:"pid,omitempty"`
	Installed bool `json:"installed"`
	Running   bool `json:"running"`
}

// CheckResult is the outcome of a check
type CheckResult string

const (
	CheckOK   CheckResult = "ok"
	CheckWarn CheckResult = "warn" // does not prevent the installation
	CheckFail CheckResult = "fail"
)

// Check is a checked prerequisite of the service
type Check struct {
	Name   string      `json:"name"`
	Result CheckResult `json:"result"`
	Detail string      `json:"detail"`
}

// Executable returns the absolute path of the running binary. The path it was invoked by is preferred over
// the resolved one, as package managers like homebrew link a stable path to a versioned folder that is
// removed on update.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if invoked, err := exec.LookPath(os.Args[0]); err == nil {
		if abs, err := filepath.Abs(invoked); err == nil && SameFile(abs, exe) {
			return abs, nil
		}
	}
	return exe, nil
}

// SameFile reports whether both paths point to the same existing file
func SameFile(a string, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// run executes a command of the service manager, the error contains its output
func run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
