package ffmpeg

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
)

func TestReadLineCutsLongLines(t *testing.T) {
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", 100)+"\nshort\r\nlast"), 16)
	line, err := readLine(r, 10)
	assert.NoError(t, err)
	assert.Equal(t, strings.Repeat("a", 10), line)
	line, err = readLine(r, 10)
	assert.NoError(t, err)
	assert.Equal(t, "short", line)
	line, err = readLine(r, 10)
	assert.NoError(t, err)
	assert.Equal(t, "last", line)
	_, err = readLine(r, 10)
	assert.Error(t, err)
}

func TestExecuteDoesNotHangOnLongStderrLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	script := filepath.Join(t.TempDir(), "fake-ffmpeg.sh")
	// one 1 MB line, then more output than fits into the pipe, then an error
	body := "#!/bin/sh\nhead -c 1000000 /dev/zero | tr '\\0' A >&2\necho >&2\ni=0; while [ $i -lt 20000 ]; do echo \"x $i\" >&2; i=$((i+1)); done\necho 'real error' >&2\nexit 1\n"
	assert.NoError(t, os.WriteFile(script, []byte(body), 0o755))

	cfg.Set("ffmate.ffmpeg", script)
	defer cfg.Set("ffmate.ffmpeg", "ffmpeg")

	done := make(chan error, 1)
	go func() {
		done <- NewService().Execute(&ExecutionRequest{
			Ctx:        context.Background(),
			Task:       &model.Task{UUID: "long-line-test"},
			Command:    "-i a out.mp4",
			UpdateFunc: func(float64, float64) {},
		})
	}()
	select {
	case err := <-done:
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "real error", "output after the long line is still read")
	case <-time.After(30 * time.Second):
		t.Fatal("ffmpeg execution hangs after a long stderr line")
	}
}
