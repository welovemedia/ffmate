package task

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

func TestLocalFileSize(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "in.mp4")
	assert.NoError(t, os.WriteFile(file, make([]byte, 1234), 0o644))

	size, ok := localFileSize(&dto.RawResolved{Resolved: file})
	assert.True(t, ok)
	assert.Equal(t, int64(1234), size)

	for _, skipped := range []*dto.RawResolved{
		nil,
		{Resolved: ""},
		{Resolved: "https://example.com/in.mp4"},
		{Resolved: filepath.Join(dir, "out_%03d.png")},
		{Resolved: dir},
	} {
		_, ok := localFileSize(skipped)
		assert.False(t, ok, "%+v", skipped)
	}
}
