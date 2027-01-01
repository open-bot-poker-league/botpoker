package bothelper

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
)

// crashed is the exit code of a Go program that crashed: a panic, a fatal
// error of the runtime, or a signal such as SIGSEGV or SIGABRT in native
// code, which Go's runtime reports and turns into this.
const crashed = 2

// failed is the first of the codes Windows ends a crash with, its error
// statuses.
const failed = 0xC0000000

// unsaid is how a helper ended of which no crash can be shown to be the same.
const unsaid = "the process running it crashed without saying how"

// unfed is how a helper ended that this computer gave no thread or memory.
const unfed = "the computer gave the process running it no thread or memory"

// The Codes of the Cause of a FaultCrash that are not a signal's number
// or, on Windows, an exit code: two crashes are the same only if these are.
const (
	panicked = -1 - iota // a Go panic
	goFatal              // an error of Go's runtime
)

var signals = map[string]syscall.Signal{"SIGSEGV": syscall.SIGSEGV, "SIGBUS": syscall.SIGBUS, "SIGABRT": syscall.SIGABRT,
	"SIGILL": syscall.SIGILL, "SIGFPE": syscall.SIGFPE, "SIGTRAP": syscall.SIGTRAP}

var (
	// report is a line that Go's runtime begins to tell of a crash with, or
	// names the signal of a panic or a fatal error in. An exception is on
	// Windows what a signal is elsewhere; a panic in a panic is told after a tab.
	report = regexp.MustCompile(`(?m)^(?:(?:\[signal )?(SIG[A-Z]+): |(?:\[signal |Exception )0x([0-9a-f]+) |(fatal error|panic|\t+panic): )`)
	// refused is what Go's runtime, or the native one, says as the computer
	// gives it no thread or memory.
	refused = regexp.MustCompile(`failed to create new OS thread|pthread_create failed|newosproc|out of memory|cannot allocate memory|memory allocation of \d+ bytes failed|kind: OutOfMemory`)
)

// told is how a helper crashed, by text, what it wrote to standard error; it
// is false if that tells of no crash. A process can crash again as it writes
// down its crash, and then ends in another way than after the first alone: with
// another exit code, or by a signal of its own. So the first crash in text goes
// before a later one and before how the process ended. The words returned hold
// none of text's but the name or number of a crash we know: they may be sent
// to the league.
func told(text string) (cause arena.Cause, how string, ok bool) {
	if refused.MatchString(text) {
		return arena.Cause{Kind: arena.FaultLost}, unfed, true
	}
	reports := report.FindAllStringSubmatch(text, -1)
	if len(reports) == 0 {
		return arena.Cause{}, "", false
	}
	first := reports[0]
	if kind := first[3]; kind != "" { // the signal behind it, if any, comes right after it
		rest := reports[1:]
		for len(rest) > 0 && strings.HasPrefix(rest[0][3], "\t") {
			rest = rest[1:]
		}
		switch {
		case len(rest) > 0 && strings.HasPrefix(rest[0][0], "[signal "):
			first = rest[0]
		case kind == "fatal error":
			return arena.Cause{Kind: arena.FaultCrash, Code: goFatal}, "the process running it crashed (an error of its runtime)", true
		default:
			return arena.Cause{Kind: arena.FaultCrash, Code: panicked}, "the process running it crashed (a panic)", true
		}
	}
	if s, ok := signals[first[1]]; ok {
		return arena.Cause{Kind: arena.FaultCrash, Code: int(s)}, fmt.Sprintf("the process running it crashed (%s)", first[1]), true
	}
	if code, err := strconv.ParseUint(first[2], 16, 32); err == nil && code >= failed {
		return arena.Cause{Kind: arena.FaultCrash, Code: int(code)}, fmt.Sprintf("the process running it crashed (%#x)", code), true
	}
	return arena.Cause{Kind: arena.FaultLost}, unsaid, true // SIGQUIT, say, which someone sent
}

// said keeps the start of what a helper wrote to standard error.
type said struct {
	mu sync.Mutex
	b  []byte
}

func (s *said) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b = append(s.b, p[:min(len(p), max(0, 4<<10-len(s.b)))]...)
	return len(p), nil
}

func (s *said) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.b)
}

// first is the first line of it, at most 200 bytes: for a crash, what the
// runtime says happened.
func (s *said) first() string {
	line, _, _ := strings.Cut(strings.TrimSpace(s.String()), "\n")
	return botlabel.Escape(strings.ToValidUTF8(line[:min(len(line), 200)], ""))
}
