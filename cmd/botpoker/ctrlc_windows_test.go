package main

import "testing"

// canPressCtrlC skips t: Windows delivers Ctrl-C to every process on the
// console, so a test can't press it for botpoker alone without stopping
// go test too.
func canPressCtrlC(t *testing.T) {
	t.Helper()
	t.Skip("a test can't press Ctrl-C for its own process alone on Windows")
}

// pressCtrlC is never reached: every test that calls it calls canPressCtrlC
// first.
func pressCtrlC() { panic("pressCtrlC on Windows: call canPressCtrlC first") }
