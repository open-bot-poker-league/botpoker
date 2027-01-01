package bothelper

import (
	"fmt"
	"os/exec"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// A process stopped from outside is nobody's fault, even if it was telling
// of a crash; one that Windows ended for a crash crashed as it told.
func TestHowAProcessEndedOnWindows(t *testing.T) {
	const text = "SIGABRT: abort\nPC=0x1"
	told := arena.Cause{Kind: arena.FaultCrash, Code: int(syscall.SIGABRT)}
	lost := arena.Cause{Kind: arena.FaultLost}
	for _, c := range []struct {
		code uint32
		text string
		want arena.Cause
	}{
		{1, text, lost},
		{0xC000013A, text, lost},
		{2, text, told},
		{0xC0000005, text, told},
		{0xC0000005, "", arena.Cause{Kind: arena.FaultCrash, Code: 0xC0000005}},
	} {
		p := exec.Command("cmd", "/c", fmt.Sprintf("exit %d", int32(c.code)))
		p.Run()
		if got := uint32(p.ProcessState.ExitCode()); got != c.code {
			t.Fatalf("it ended with %#x, not %#x", got, c.code)
		}
		if got, how := ended(p.ProcessState, c.text); got != c.want || how == "" {
			t.Errorf("%#x, %q: %+v (%s), want %+v", c.code, c.text, got, how, c.want)
		}
	}
}
