//go:build unix

package testchild

import (
	"os/exec"
	"syscall"
)

// Prepare sets cmd, before it starts, to run in a process group of its own.
func Prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = sysProcAttr()
}

// Kill ends cmd's whole process group and waits for cmd.
func Kill(cmd *exec.Cmd) {
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	cmd.Wait()
}
