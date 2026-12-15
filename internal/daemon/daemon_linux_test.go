package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUnitRoundTrip(t *testing.T) {
	spec := Spec{Executable: "/opt/my apps/ffmate", ServerArgs: []string{"--database=postgresql://u:p%40$$x@db/ffmate", `--basic-auth=u:"p\'`, "--labels=ä b"}}
	content := string(renderUnit(spec.command(), "/usr/bin:/opt/100%"))

	assert.Equal(t, spec.command(), parseUnit(content))
	assert.Contains(t, content, "p%%40$$$$x@db")
	assert.Contains(t, content, `Environment="PATH=/usr/bin:/opt/100%%"`)
}
