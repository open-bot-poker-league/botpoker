package bothelper

import "syscall"

// apart keeps a Ctrl-C in the terminal from a helper: only the program that
// started it decides when it ends. If that program is killed, so is the
// helper (see compilechild's dieWithParent); elsewhere it ends as its input
// closes.
func apart() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
