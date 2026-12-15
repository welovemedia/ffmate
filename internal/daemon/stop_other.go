//go:build !windows

package daemon

// OnStop is only needed on Windows: all other service managers stop the server with SIGTERM
func OnStop(func()) error { return nil }
