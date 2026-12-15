//go:build darwin || linux

package daemon

import (
	"os"
	"path/filepath"
)

// writePrivate writes a file only readable by the current user, as the server flags may contain credentials
func writePrivate(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return err
	}
	// the mode above only applies to new files
	return os.Chmod(path, 0o600)
}
