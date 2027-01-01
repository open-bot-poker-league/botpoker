//go:build unix

package report

import (
	"os"
	"syscall"
)

// openNoWait opens path to read without blocking in the open: a FIFO
// with no writer opens at once (and is then refused as no file). A
// regular file reads as ever: O_NONBLOCK does nothing to one.
func openNoWait(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
