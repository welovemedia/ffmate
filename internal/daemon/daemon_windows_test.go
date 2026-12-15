package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTaskRoundTrip(t *testing.T) {
	spec := Spec{Executable: `C:\Program Files\ffmate\ffmate.exe`, ServerArgs: []string{"--labels=a&b,<c>", `--basic-auth=u:"p`, `--database=D:\my data\`}}
	def := renderTask(`PC\user`, spec.command("--service"))

	assert.Equal(t, spec.command("--service"), parseTask(decodeOutput(encodeUTF16(def))))
}
