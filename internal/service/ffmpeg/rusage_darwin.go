package ffmpeg

import (
	"os"
	"syscall"
)

// maxRSSBytes returns the peak resident memory of a finished process (ru_maxrss is in bytes on macOS)
func maxRSSBytes(state *os.ProcessState) (int64, bool) {
	if ru, ok := state.SysUsage().(*syscall.Rusage); ok && ru != nil {
		return ru.Maxrss, true
	}
	return 0, false
}
