package cmd

import (
	"net"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/daemon"
)

func TestParseServerArgs(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "db.sqlite")
	for _, args := range [][]string{
		nil,
		{"--port=8080", "--debug", "*", "--labels", "a,b"},
		{"--database", "~/ffmate.sqlite"},
		{"--database", abs},
		{"--database", "postgresql://user:pass@db/ffmate"},
		{"--ffmpeg", "ffmpeg7"},
	} {
		_, err := parseServerArgs(args)
		assert.NoError(t, err, "%v", args)
	}
	for _, args := range [][]string{
		{"--unknown"},
		{"--help"},
		{"--port=abc"},
		{"8080"},
		{"--basic-auth=user"},
		{"--database", "db.sqlite"},
		{"--ffmpeg", "./ffmpeg"},
		{"--log-file", "ffmate.log"},
	} {
		_, err := parseServerArgs(args)
		assert.Error(t, err, "%v", args)
	}
}

func TestServerURL(t *testing.T) {
	for want, args := range map[string][]string{
		"http://localhost:3000":    nil,
		"http://localhost:8080":    {"--host=::", "--port=8080"},
		"http://192.168.1.10:3000": {"--host=192.168.1.10"},
		"http://[::1]:3000":        {"--host=::1"},
	} {
		flags, err := parseServerArgs(args)
		assert.NoError(t, err)
		assert.Equal(t, want, serverURL(flags))
	}
}

func TestCheckPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer func() { _ = listener.Close() }()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	flags, err := parseServerArgs([]string{"--host=127.0.0.1", "--port=" + port})
	assert.NoError(t, err)

	assert.Equal(t, daemon.CheckFail, checkPort(flags, &daemon.Status{}).Result, "used by another program")
	assert.Equal(t, daemon.CheckOK, checkPort(flags, &daemon.Status{Running: true, URL: serverURL(flags)}).Result, "used by the service itself")
}

func TestRedactCommand(t *testing.T) {
	command := []string{
		"ffmate", "server", "--basic-auth=user:secret", "--basic-auth", "user:secret",
		"--database=postgresql://user:secret@db/ffmate", "--database", "postgresql://user:secret@db/ffmate", "--port=1",
	}
	assert.Equal(t, []string{
		"ffmate", "server", "--basic-auth=***", "--basic-auth", "***",
		"--database=postgresql://user:xxxxx@db/ffmate", "--database", "postgresql://user:xxxxx@db/ffmate", "--port=1",
	}, redactCommand(command))
}
