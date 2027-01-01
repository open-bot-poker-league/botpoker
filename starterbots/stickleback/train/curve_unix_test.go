//go:build unix

package main

import (
	"syscall"
	"testing"
)

// A pipe never ends: it is refused, not read.
func TestResumeRefusesACurveThatIsAPipe(t *testing.T) {
	refusesCurve(t, func(path, _ string) {
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	})
}
