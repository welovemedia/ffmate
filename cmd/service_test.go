package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceServerArgs(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	args, err := serviceServerArgs(nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"server", "--no-ui", "--database", filepath.Join(home, ".ffmate", "db.sqlite")}, args, "no ui, absolute default database")

	args, err = serviceServerArgs([]string{"--port", "3001", "--labels=gpu,fast", "--database", "data/db.sqlite", "--send-telemetry=false"})
	require.NoError(t, err)
	assert.Equal(t, []string{"server", "--port", "3001", "--labels=gpu,fast", "--database", filepath.Join(cwd, "data", "db.sqlite"), "--send-telemetry=false", "--no-ui"}, args)

	args, err = serviceServerArgs([]string{"--database=~/ffmate.sqlite", "--no-ui"})
	require.NoError(t, err)
	assert.Equal(t, []string{"server", "--database=" + filepath.Join(home, "ffmate.sqlite"), "--no-ui"}, args)

	// postgres is left untouched
	args, err = serviceServerArgs([]string{"--database", "postgresql://u:p@db:5432/ffmate"})
	require.NoError(t, err)
	assert.Equal(t, []string{"server", "--database", "postgresql://u:p@db:5432/ffmate", "--no-ui"}, args)

	_, err = serviceServerArgs([]string{"--nope"})
	assert.ErrorContains(t, err, "invalid server flags")
	_, err = serviceServerArgs([]string{"--port"})
	assert.ErrorContains(t, err, "invalid server flags")
	_, err = serviceServerArgs([]string{"extra"})
	assert.ErrorContains(t, err, "come after --")

	// the flags of the server command are not changed
	assert.False(t, serverCmd.Flags().Changed("port"))
	assert.Equal(t, "3000", serverCmd.Flags().Lookup("port").Value.String())
}

func TestNewService(t *testing.T) {
	s, err := newService(serviceInstallCmd, []string{"server", "--no-ui"})
	require.NoError(t, err)
	assert.Equal(t, "FFmate", s.String())
	assert.Equal(t, "running", statusText(service.StatusRunning))
	assert.Equal(t, "stopped", statusText(service.StatusStopped))
	assert.Equal(t, "unknown", statusText(service.StatusUnknown))
}
