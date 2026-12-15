package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// taskName is the name of the scheduled task
const taskName = "ffmate"

func system32(exe string) string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", exe)
}

func schtasks(args ...string) (string, error) {
	return run(system32("schtasks.exe"), args...)
}

func taskExists() bool {
	_, err := schtasks("/Query", "/TN", taskName)
	return err == nil
}

// Install creates a scheduled task started at each logon of the current user and starts it. The server runs
// in a headless console (no window) and logs to a file. An existing installation is replaced.
func Install(ctx context.Context, spec Spec) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	dir, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return err
	}
	if err := stop(ctx); err != nil {
		return err
	}

	command := spec.command("--service", "--log-file", filepath.Join(dir, "ffmate", "ffmate.log"))
	def, err := os.CreateTemp("", "ffmate-task-*.xml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(def.Name()) }()
	_, err = def.Write(encodeUTF16(renderTask(u.Username, command)))
	if closeErr := def.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if _, err := schtasks("/Create", "/TN", taskName, "/XML", def.Name(), "/F"); err != nil {
		return err
	}
	_, err = schtasks("/Run", "/TN", taskName)
	return err
}

// Uninstall stops the server gracefully and deletes the task
func Uninstall(ctx context.Context) error {
	if !taskExists() {
		return ErrNotInstalled
	}
	if err := stop(ctx); err != nil {
		return err
	}
	_, err := schtasks("/Delete", "/TN", taskName, "/F")
	return err
}

// Restart stops the server gracefully and runs the task again
func Restart(ctx context.Context) error {
	if !taskExists() {
		return ErrNotInstalled
	}
	if err := stop(ctx); err != nil {
		return err
	}
	_, err := schtasks("/Run", "/TN", taskName)
	return err
}

// GetStatus reports the installation and running state of the task
func GetStatus() (*Status, error) {
	st := &Status{Manager: "Task Scheduler", Name: taskName}
	out, err := schtasks("/Query", "/TN", taskName, "/XML")
	if err != nil {
		return st, nil
	}
	st.Installed = true
	st.Command = parseTask(decodeOutput([]byte(out)))
	if event, err := openStopEvent(); err == nil {
		_ = windows.CloseHandle(event)
		st.Running = true
	}
	return st, nil
}

// CheckManager verifies that the tools required to run the service exist
func CheckManager() Check {
	for _, exe := range []string{"schtasks.exe", "conhost.exe"} {
		if _, err := os.Stat(system32(exe)); err != nil {
			return Check{"service manager", CheckFail, err.Error()}
		}
	}
	return Check{"service manager", CheckOK, "Task Scheduler"}
}

// The task scheduler can only kill a program. To stop gracefully, the server running as a service waits for a
// named event. The event exists as long as the server is running, and only the same user can signal it.

func stopEventName() (*uint16, error) {
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(`Global\ffmate-service-stop-` + u.Uid)
}

func openStopEvent() (windows.Handle, error) {
	name, err := stopEventName()
	if err != nil {
		return 0, err
	}
	return windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
}

// OnStop calls fn once the service is asked to stop
func OnStop(fn func()) error {
	name, err := stopEventName()
	if err != nil {
		return err
	}
	event, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil {
		if event != 0 {
			_ = windows.CloseHandle(event)
		}
		return fmt.Errorf("failed to create the stop event (is the service running already?): %w", err)
	}
	// the handle is kept open until the process exits
	go func() {
		if _, err := windows.WaitForSingleObject(event, windows.INFINITE); err == nil {
			fn()
		}
	}()
	return nil
}

// stop asks the running server to stop, waits until it has exited and ends the task
func stop(ctx context.Context) error {
	if event, err := openStopEvent(); err == nil {
		err = windows.SetEvent(event)
		_ = windows.CloseHandle(event)
		if err != nil {
			return fmt.Errorf("failed to stop the service: %w", err)
		}
		err = waitUntil(ctx, stopTimeout, func() bool {
			event, err := openStopEvent()
			if err != nil {
				return true
			}
			_ = windows.CloseHandle(event)
			return false
		})
		if err != nil {
			return fmt.Errorf("failed to stop the service: %w", err)
		}
	}
	// fails if the task is not running (anymore)
	_, _ = schtasks("/End", "/TN", taskName)
	return nil
}

// renderTask returns the definition of a task started at the logon of userID, without elevation
func renderTask(userID string, command []string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>ffmate server</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + esc(userID) + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(userID) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc(system32("conhost.exe")) + `</Command>
      <Arguments>` + esc(windows.ComposeCommandLine(append([]string{"--headless"}, command...))) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
}

var taskArguments = regexp.MustCompile(`(?s)<Arguments>.*?</Arguments>`)

// parseTask extracts the command of a task written by renderTask
func parseTask(def string) []string {
	var arguments string
	if err := xml.Unmarshal([]byte(taskArguments.FindString(def)), &arguments); err != nil {
		return nil
	}
	command, err := windows.DecomposeCommandLine(arguments)
	if err != nil || len(command) < 2 {
		return nil
	}
	return command[1:] // --headless
}

// encodeUTF16 encodes a task definition as UTF-16LE with a BOM, the encoding schtasks expects
func encodeUTF16(s string) []byte {
	b := []byte{0xFF, 0xFE}
	for _, c := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

// decodeOutput decodes the output of schtasks, which may be UTF-16 for /XML queries
func decodeOutput(b []byte) string {
	if !bytes.HasPrefix(b, []byte{0xFF, 0xFE}) {
		return string(b)
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2+2*i:])
	}
	return string(utf16.Decode(u))
}
