package bothelper

import (
	"fmt"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// endedCode is how a helper that exited, with code, ended; text is what it
// wrote to standard error.
func endedCode(code int, text string) (arena.Cause, string) {
	if code == exitProtocol && strings.Contains(text, arena.ErrNoMemory.Error()) {
		return arena.Cause{Kind: arena.FaultHost}, unfed
	}
	if code == exitProtocol {
		return arena.Cause{Kind: arena.FaultHost}, "the process running it failed"
	}
	if cause, how, ok := told(text); ok {
		return cause, how
	}
	if code == crashed {
		return arena.Cause{Kind: arena.FaultLost}, unsaid
	}
	return arena.Cause{Kind: arena.FaultLost}, fmt.Sprintf("the process running it ended (exit code %d)", code)
}
