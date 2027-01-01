package bothelper

import (
	"fmt"
	"os"
	"syscall"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// ended is how a helper ended: crashed, or stopped from outside. Windows
// has no signals: a crash the runtime didn't catch exits with the code of
// its exception, an error status (0xC...), and TerminateProcess with
// whatever code it was given, 1 from the Task Manager and from this program.
func ended(p *os.ProcessState, text string) (arena.Cause, string) {
	const killed, ctrlC = 1, 0xC000013A
	switch code := uint32(p.ExitCode()); {
	case code == killed || code == ctrlC: // whatever it wrote, like SIGKILL elsewhere
		return arena.Cause{Kind: arena.FaultLost}, fmt.Sprintf("the process running it was stopped (exit code %#x)", code)
	case code >= failed:
		if cause, how, ok := told(text); ok {
			return cause, how
		}
		return arena.Cause{Kind: arena.FaultCrash, Code: int(code)}, fmt.Sprintf("the process running it crashed (%#x)", code)
	}
	return endedCode(p.ExitCode(), text)
}

// apart keeps a Ctrl-C in the console from a helper: only the program that
// started it decides when it ends. If that program dies, so does the helper
// (see tie).
func apart() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
