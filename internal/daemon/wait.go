//go:build darwin || windows

package daemon

import (
	"context"
	"time"
)

// stopTimeout is the time the server gets to shut down gracefully
const stopTimeout = 60 * time.Second

// waitUntil polls done until it returns true
func waitUntil(ctx context.Context, timeout time.Duration, done func() bool) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for !done() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}
