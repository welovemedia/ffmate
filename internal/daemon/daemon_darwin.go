package daemon

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// label of the LaunchAgent
const label = "io.ffmate.ffmate"

const launchctl = "/bin/launchctl"

func domain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func target() string {
	return domain() + "/" + label
}

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), nil
}

// Install writes the LaunchAgent and starts it. An existing installation is replaced.
func Install(ctx context.Context, spec Spec) error {
	plist, err := plistPath()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	logFile := filepath.Join(home, "Library", "Logs", "ffmate", "ffmate.log")
	if err := os.MkdirAll(filepath.Dir(logFile), 0o755); err != nil {
		return err
	}
	if err := unload(ctx); err != nil {
		return err
	}
	if err := writePrivate(plist, renderPlist(spec.command(), logFile, os.Getenv("PATH"))); err != nil {
		return err
	}
	return load(plist)
}

// Uninstall stops the LaunchAgent gracefully and removes it
func Uninstall(ctx context.Context) error {
	plist, err := plistPath()
	if err != nil {
		return err
	}
	if err := unload(ctx); err != nil {
		return err
	}
	if err := os.Remove(plist); errors.Is(err, os.ErrNotExist) {
		return ErrNotInstalled
	} else if err != nil {
		return err
	}
	return nil
}

// Restart stops the LaunchAgent gracefully and starts it again
func Restart(ctx context.Context) error {
	plist, err := plistPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(plist); err != nil {
		return ErrNotInstalled
	}
	if err := unload(ctx); err != nil {
		return err
	}
	return load(plist)
}

// GetStatus reports the installation and running state of the LaunchAgent
func GetStatus() (*Status, error) {
	plist, err := plistPath()
	if err != nil {
		return nil, err
	}
	st := &Status{Manager: "launchd", Name: label}
	b, err := os.ReadFile(plist)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Installed = true
	st.Definition = plist
	st.Command, st.Logs = parsePlist(b)
	out, err := run(launchctl, "print", target())
	if err != nil {
		st.Detail = "not loaded"
		return st, nil
	}
	st.PID, st.Detail = parseLaunchdState(out)
	st.Running = st.PID != 0
	return st, nil
}

// CheckManager verifies that launchd can run the service
func CheckManager() Check {
	if _, err := run(launchctl, "print", domain()); err != nil {
		return Check{"service manager", CheckFail, "no graphical login session of the current user"}
	}
	return Check{"service manager", CheckOK, "launchd"}
}

func load(plist string) error {
	// a service disabled by the user can not be loaded
	if _, err := run(launchctl, "enable", target()); err != nil {
		return err
	}
	_, err := run(launchctl, "bootstrap", domain(), plist)
	return err
}

// unload stops the service (launchd sends SIGTERM) and waits until it is gone, as launchd does so asynchronously
func unload(ctx context.Context) error {
	loaded := func() bool {
		_, err := run(launchctl, "print", target())
		return err == nil
	}
	if !loaded() {
		return nil
	}
	_, bootoutErr := run(launchctl, "bootout", target())
	if err := waitUntil(ctx, stopTimeout, func() bool { return !loaded() }); err != nil {
		return fmt.Errorf("failed to stop the service: %w", errors.Join(err, bootoutErr))
	}
	return nil
}

// parseLaunchdState extracts the pid and a summary from `launchctl print`
func parseLaunchdState(out string) (pid int, detail string) {
	var parts []string
	for line := range strings.SplitSeq(out, "\n") {
		// nested sections are indented deeper and have a state of their own
		line, ok := strings.CutPrefix(line, "\t")
		if !ok {
			continue
		}
		if v, ok := strings.CutPrefix(line, "pid = "); ok {
			pid, _ = strconv.Atoi(v)
		}
		if strings.HasPrefix(line, "state = ") || strings.HasPrefix(line, "last exit code = ") {
			parts = append(parts, line)
		}
	}
	return pid, strings.Join(parts, ", ")
}

func renderPlist(command []string, logFile string, path string) []byte {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var args strings.Builder
	for _, arg := range command {
		args.WriteString("\t\t<string>" + esc(arg) + "</string>\n")
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + label + `</string>
	<key>ProgramArguments</key>
	<array>
` + args.String() + `	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ExitTimeOut</key>
	<integer>30</integer>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>` + esc(path) + `</string>
	</dict>
	<key>StandardOutPath</key>
	<string>` + esc(logFile) + `</string>
	<key>StandardErrorPath</key>
	<string>` + esc(logFile) + `</string>
</dict>
</plist>
`)
}

// parsePlist extracts the command and the log file of a plist written by renderPlist
func parsePlist(b []byte) (command []string, logFile string) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var key string
	for {
		tok, err := dec.Token()
		if err != nil {
			return command, logFile
		}
		el, ok := tok.(xml.StartElement)
		if !ok || (el.Name.Local != "key" && el.Name.Local != "string") {
			continue
		}
		var v string
		if err := dec.DecodeElement(&v, &el); err != nil {
			return command, logFile
		}
		switch {
		case el.Name.Local == "key":
			key = v
		case key == "ProgramArguments":
			command = append(command, v)
		case key == "StandardErrorPath":
			logFile = v
		}
	}
}
