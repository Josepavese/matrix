//go:build windows

package integration

// processAlive has no portable Windows form; the credential interop test
// skips Windows, where the capability is refused anyway.
func processAlive(pid int) bool { return true }
