//go:build !unix

package report

import "os"

// openNoWait opens path to read. Off Unix no file in a folder waits in its
// open (Windows' named pipes live under \\.\pipe\, not in a run's folder).
func openNoWait(path string) (*os.File, error) {
	return os.Open(path)
}
