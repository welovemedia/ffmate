//go:build !unix

package ffmpeg

import "os"

// maxRSSBytes is not available on this platform (e.g. windows has no ru_maxrss)
func maxRSSBytes(_ *os.ProcessState) (int64, bool) {
	return 0, false
}
