package bothelper

import (
	"errors"
	"strings"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// A Check whose process the system refuses memory says so of a bot that lacks
// it, and of its own end for want of it; once there is memory, the same bot is
// measured.
func TestACheckRefusedMemory(t *testing.T) {
	if testtier.Apart(t) { // it limits the memory of the processes it starts
		return
	}
	const grows = `(if (i32.ne (memory.size) (i32.const 8002)) (then
		(if (i32.eq (memory.grow (i32.const 8000)) (i32.const -1)) (then unreachable))
		(memory.fill (i32.const 131072) (i32.const 1) (i32.const 524288000)))) (i64.const 0)`
	path := guestPath(t, "(i32.const 2)", grows, "(i64.const 0)")
	c, _ := newCheck(t, t.Context(), path)
	if m, why, err := c.Measure("", ""); err != nil || why != "" || m.Peak != 8002<<16 {
		t.Fatalf("with memory: %d pages, %q, %v", m.Peak>>16, why, err)
	}
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &was); err != nil {
		t.Fatal(err)
	}
	defer syscall.Setrlimit(syscall.RLIMIT_DATA, &was)
	if err := syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: 1500 << 20, Max: was.Max}); err != nil {
		t.Fatal(err)
	}
	c, _ = newCheck(t, t.Context(), path)
	var refused *session.Refused
	// It says nothing as it stops, so it is the bot's stop, with a word on the computer.
	if _, _, err := c.Measure("", ""); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "This computer was short of memory too") {
		t.Errorf("refused: %v", err)
	}
	c, _ = newCheck(t, t.Context(), path)
	c.stderr.Write([]byte("fatal error: runtime: cannot allocate memory\n"))
	c.cmd.Process.Signal(syscall.SIGSEGV)
	var none *session.NoMemory
	if _, _, err := c.Measure("", ""); !errors.As(err, &none) || none.What != "" {
		t.Errorf("its process had none: %v", err)
	}
}
