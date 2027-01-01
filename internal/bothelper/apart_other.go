//go:build unix && !linux

package bothelper

import "syscall"

// apart keeps a Ctrl-C in the terminal from a helper: only the program that
// started it decides when it ends. If that program dies, the helper ends as
// its input closes. One that is stopped then is woken for it: its process
// group, which is its own, has lost its last parent outside, so the system
// sends it SIGHUP and SIGCONT (POSIX, and _exit(2) on macOS).
func apart() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
