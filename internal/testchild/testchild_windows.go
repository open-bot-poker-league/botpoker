package testchild

import "os/exec"

// Prepare does nothing on Windows: both emulators run as one process.
func Prepare(cmd *exec.Cmd) {}

// Kill ends cmd and waits for it.
func Kill(cmd *exec.Cmd) {
	cmd.Process.Kill()
	cmd.Wait()
}
