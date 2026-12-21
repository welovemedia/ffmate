//go:build unix && !darwin

package ffmpeg

import (
	"os"
	"syscall"
)

// maxRSSBytes returns the peak resident memory of a finished process (ru_maxrss is in kilobytes on linux and the BSDs)
func maxRSSBytes(state *os.ProcessState) (int64, bool) {
	if ru, ok := state.SysUsage().(*syscall.Rusage); ok && ru != nil {
		return int64(ru.Maxrss) * 1024, true
	}
	return 0, false
}
