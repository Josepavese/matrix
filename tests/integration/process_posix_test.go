//go:build !windows

package integration

import "syscall"

// processAlive reports whether a child process is still running.
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
