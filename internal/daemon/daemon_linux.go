package daemon

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// unit is the name of the systemd user unit
const unit = "ffmate.service"

func unitPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "systemd", "user", unit), nil
}

func systemctl(args ...string) error {
	_, err := run("systemctl", append([]string{"--user"}, args...)...)
	return err
}

// Install writes the systemd user unit and starts it. An existing installation is replaced.
// Lingering is enabled for the user, so the service starts at boot and keeps running after logout.
func Install(_ context.Context, spec Spec) error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	if err := writePrivate(path, renderUnit(spec.command(), os.Getenv("PATH"))); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", unit); err != nil {
		return err
	}
	if u, err := user.Current(); err == nil {
		// may be denied by the system policy, which is reported by GetStatus
		_, _ = run("loginctl", "enable-linger", u.Username)
	}
	return systemctl("restart", unit)
}

// Uninstall stops the unit gracefully and removes it. Lingering is kept, other services may depend on it.
func Uninstall(_ context.Context) error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return ErrNotInstalled
	}
	if err := systemctl("disable", "--now", unit); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return systemctl("daemon-reload")
}

// Restart stops the unit gracefully and starts it again
func Restart(_ context.Context) error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return ErrNotInstalled
	}
	return systemctl("restart", unit)
}

// GetStatus reports the installation and running state of the unit
func GetStatus() (*Status, error) {
	path, err := unitPath()
	if err != nil {
		return nil, err
	}
	st := &Status{Manager: "systemd", Name: unit}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Installed = true
	st.Definition = path
	st.Command = parseUnit(string(b))
	st.Logs = "journalctl --user -u " + unit

	out, err := run("systemctl", "--user", "show", unit, "--property=ActiveState,SubState,Result,MainPID")
	if err != nil {
		st.Detail = err.Error()
		return st, nil
	}
	var details []string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if pid, ok := strings.CutPrefix(line, "MainPID="); ok {
			st.PID, _ = strconv.Atoi(pid)
		} else if line != "" {
			details = append(details, line)
		}
	}
	st.Running = st.PID != 0
	if u, err := user.Current(); err == nil {
		if out, err := run("loginctl", "show-user", u.Username, "--property=Linger"); err != nil || strings.TrimSpace(out) != "Linger=yes" {
			details = append(details, "stops at logout and does not start at boot (run: sudo loginctl enable-linger "+u.Username+")")
		}
	}
	st.Detail = strings.Join(details, ", ")
	return st, nil
}

// CheckManager verifies that the systemd instance of the user is reachable
func CheckManager() Check {
	if err := systemctl("show-environment"); err != nil {
		return Check{"service manager", CheckFail, "no systemd session of the current user (log in directly instead of using su or sudo): " + err.Error()}
	}
	return Check{"service manager", CheckOK, "systemd"}
}

func renderUnit(command []string, path string) []byte {
	// % starts a specifier, $ a variable (in commands only)
	args := make([]string, len(command))
	for i, arg := range command {
		args[i] = strings.NewReplacer("%", "%%", "$", "$$").Replace(strconv.Quote(arg))
	}
	return []byte(`[Unit]
Description=ffmate
Documentation=https://ffmate.io

[Service]
ExecStart=` + strings.Join(args, " ") + `
Environment=` + strings.ReplaceAll(strconv.Quote("PATH="+path), "%", "%%") + `
Restart=on-failure
RestartSec=10
TimeoutStopSec=30

[Install]
WantedBy=default.target
`)
}

// parseUnit extracts the command of a unit written by renderUnit
func parseUnit(content string) []string {
	var command []string
	for line := range strings.Lines(content) {
		rest, ok := strings.CutPrefix(line, "ExecStart=")
		if !ok {
			continue
		}
		for rest = strings.TrimSpace(rest); rest != ""; rest = strings.TrimSpace(rest) {
			quoted, err := strconv.QuotedPrefix(rest)
			if err != nil {
				// edited by hand: best effort
				return append(command, strings.Fields(rest)...)
			}
			arg, _ := strconv.Unquote(quoted)
			command = append(command, strings.NewReplacer("%%", "%", "$$", "$").Replace(arg))
			rest = rest[len(quoted):]
		}
	}
	return command
}
