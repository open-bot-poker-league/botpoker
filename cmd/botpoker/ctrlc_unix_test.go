//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
)

// canPressCtrlC skips t where a test can't press Ctrl-C (Windows).
func canPressCtrlC(t *testing.T) {}

// pressCtrlC sends this process the interrupt Ctrl-C at a terminal sends.
func pressCtrlC() { syscall.Kill(os.Getpid(), syscall.SIGINT) }
