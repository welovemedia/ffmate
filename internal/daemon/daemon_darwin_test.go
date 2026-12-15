package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlistRoundTrip(t *testing.T) {
	spec := Spec{Executable: "/opt/my apps/ffmate", ServerArgs: []string{"--labels=a&b,<c>", `--basic-auth=u:"p'`}}
	command, logFile := parsePlist(renderPlist(spec.command(), "/logs/a&b.log", "/opt/homebrew/bin:/usr/bin"))

	assert.Equal(t, []string{"/opt/my apps/ffmate", "server", "--no-ui", "--labels=a&b,<c>", `--basic-auth=u:"p'`}, command)
	assert.Equal(t, "/logs/a&b.log", logFile)
}

func TestParseLaunchdState(t *testing.T) {
	pid, detail := parseLaunchdState("gui/501/io.ffmate.ffmate = {\n\tstate = running\n\tpid = 42\n\tlast exit code = (never exited)\n\tspawn = {\n\t\tstate = active\n\t}\n}\n")

	assert.Equal(t, 42, pid)
	assert.Equal(t, "state = running, last exit code = (never exited)", detail)
}
