//go:build unix

package bothelper

import (
	"fmt"
	"os"
	"syscall"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// ended is how a helper ended: crashed, or stopped from outside.
func ended(p *os.ProcessState, text string) (arena.Cause, string) {
	if ws, ok := p.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		switch s := ws.Signal(); s {
		case syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGABRT, syscall.SIGILL, syscall.SIGFPE, syscall.SIGTRAP, syscall.SIGSYS:
			if cause, how, ok := told(text); ok {
				return cause, how
			}
			return arena.Cause{Kind: arena.FaultCrash, Code: int(s)}, fmt.Sprintf("the process running it crashed (%s)", s)
		default: // the system, short of memory, or someone
			return arena.Cause{Kind: arena.FaultLost}, fmt.Sprintf("the process running it was stopped (%s)", s)
		}
	}
	return endedCode(p.ExitCode(), text)
}
