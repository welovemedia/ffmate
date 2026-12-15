//go:build !darwin && !linux && !windows

package daemon

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("running as a service is supported on macOS, Linux and Windows only")

// Install is not supported on this platform
func Install(context.Context, Spec) error { return errUnsupported }

// Uninstall is not supported on this platform
func Uninstall(context.Context) error { return errUnsupported }

// Restart is not supported on this platform
func Restart(context.Context) error { return errUnsupported }

// GetStatus is not supported on this platform
func GetStatus() (*Status, error) { return nil, errUnsupported }

// CheckManager is not supported on this platform
func CheckManager() Check {
	return Check{"service manager", CheckFail, errUnsupported.Error()}
}
