//go:build !unix

package bisync

// processRunning reports whether a process with this PID exists.
//
// Not implemented on this platform, so locks are assumed to be live and
// only expire via --max-lock.
func processRunning(pid int) bool {
	return true
}
