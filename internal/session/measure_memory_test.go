package session

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// lacking is a bot of 2 pages that plays on but for what it does as it loads,
// init and start, and at its decisions in that chair, third and ninth. $say
// writes line; $err is an error reply of it.
func lacking(t *testing.T, chair int, line, init, start, third, ninth string) *arena.Program {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(fmt.Sprintf(`(module
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(memory (export "memory") 2) (global $n (mut i32) (i32.const 0))
		(data (i32.const 100000) "%s\0a")
		(func $say (i32.store (i32.const 99000) (i32.const 100000)) (i32.store (i32.const 99004) (i32.const %d))
			(drop (call $write (i32.const 2) (i32.const 99000) (i32.const 1) (i32.const 99008))))
		(func $err (result i64) (memory.copy (i32.const 0) (i32.const 100000) (i32.const %[3]d)) (i64.const %[4]d))
		(func (export "_initialize") %[9]s)
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) %[5]s (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(if (i32.eq (i32.load (i32.const 4)) (i32.const %[6]d)) (then
				(global.set $n (i32.add (global.get $n) (i32.const 1)))
				(if (i32.eq (global.get $n) (i32.const 3)) (then %[7]s))
				(if (i32.eq (global.get $n) (i32.const 9)) (then %[8]s))))
			(i64.shl (i64.extend_i32_u (i32.load (i32.const 52))) (i64.const 32))))`,
		line, len(line)+1, len(line), int64(abi.PackError(len(line))), start, chair, third, ninth, init))
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// What a stop in the check means, by whether it looks like one for want of
// memory and whether this computer would give the bot what it may use, in the
// chair of the bot itself and in a copy's.
func TestAStopForWantOfMemory(t *testing.T) {
	t.Parallel()
	const (
		stops = "(call $say) unreachable"
		big   = "(drop (memory.grow (i32.const 16200))) unreachable" // near the 16384 pages of a seat
		fails = "(return (call $err))"
	)
	const blamesTheComputer, warns = 1, 2
	for name, c := range map[string]struct {
		line, start, third, ninth string
		short, room               int  // what comes of it if the computer is short of memory, and if not
		measured                  bool // it has a peak, with room
	}{
		"says so, Go":          {"fatal error: out of memory", "", stops, "", blamesTheComputer, warns, false},
		"says so, Go, refused": {"fatal error: runtime: cannot allocate memory", "", stops, "", blamesTheComputer, warns, false},
		"says so, Rust":        {"memory allocation of 4096 bytes failed", "", stops, "", blamesTheComputer, warns, false},
		"near its limit":       {"", "", big, "", blamesTheComputer, warns, false},
		"something else":       {"no such card", "", stops, "", warns, warns, true},
		"a failed decision":    {"MemoryError: ", "", fails, "", blamesTheComputer, 0, true},
		"another failure":      {"ValueError: x", "", fails, "", 0, 0, true},
		"another, then memory": {"MemoryError: ", "", "(return (i64.const 0x7f00000000))", fails, blamesTheComputer, 0, true},
		// What it said in a call that went well says nothing of a later stop.
		"got over it":                 {"recovered MemoryError: a smaller cache", "", "(call $say)", "unreachable", warns, warns, true},
		"got over it, Go":             {"fatal error: out of memory", "", "(call $say)", "unreachable", warns, warns, true},
		"got over it as it loaded":    {"recovered MemoryError: a smaller cache", "(call $say)", "unreachable", "", warns, warns, true},
		"got over it, then its limit": {"fatal error: out of memory", "", "(call $say)", big, blamesTheComputer, warns, false},
	} {
		for _, chair := range []int{0, 3} {
			p := lacking(t, chair, c.line, "", c.start, c.third, c.ninth)
			for _, room := range []bool{true, false} {
				name := fmt.Sprintf("%s, chair %d, room %t", name, chair, room)
				asked := 0
				m, why, err := measure(t.Context(), p, "", "", func(*arena.Bot) bool { asked++; return room })
				want := c.short
				if room {
					want = c.room
				}
				var none *NoMemory
				if errors.As(err, &none) != (want == blamesTheComputer) || err != nil && none == nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if none != nil {
					if text := err.Error(); m.Peak != 0 || why != "" || !strings.Contains(text, "isn't blamed") || !strings.Contains(text, "six copies") ||
						!strings.Contains(text, fmt.Sprintf("in chair %d of 0 to 5", chair)) || (none.Before != "") != strings.HasPrefix(name, "another, then memory") {
						t.Errorf("%s: peak %d, %q, %v", name, m.Peak, why, err)
					}
					continue
				}
				if (m.Stops > 0) != (want == warns) || (why != "") != (want == warns) || m.Short != (want == warns && !room) {
					t.Errorf("%s: %+v, %q", name, m, why)
				}
				if got, want := m.Peak != 0, want == 0 || room && c.measured; got != want {
					t.Errorf("%s: a peak of %d, want one: %t", name, m.Peak, want)
				}
				if asked == 0 && (want == warns || c.line == "MemoryError: ") {
					t.Errorf("%s: the computer wasn't asked", name)
				}
			}
		}
	}
}

// A bot is refused for stopping near its limit only if Go's own line is from the
// call it stopped in. Other words about memory there, after such a line in a call
// that went well, are a warning.
func TestOnlyGosLineOfTheLastCallRefuses(t *testing.T) {
	t.Parallel()
	const (
		big = "(drop (memory.grow (i32.const 16200))) unreachable" // near the 16384 pages of a seat
		// The end of the line alone: "out of memory", which Go doesn't write so.
		other = `(i32.store (i32.const 99000) (i32.const 100013)) (i32.store (i32.const 99004) (i32.const 14))
			(drop (call $write (i32.const 2) (i32.const 99000) (i32.const 1) (i32.const 99008)))`
	)
	for name, c := range map[string]struct {
		third, ninth string
		refused      bool
	}{
		"Go's line":                     {"(nop)", "(call $say)" + big, true},
		"Go's line, in both calls":      {"(call $say)", "(call $say)" + big, true},
		"other words":                   {"(nop)", other + big, false},
		"other words, Go's line before": {"(call $say)", other + big, false},
	} {
		for _, chair := range []int{0, 3} {
			p := lacking(t, chair, fatalOutOfMemory, "", "", c.third, c.ninth)
			m, why, err := measure(t.Context(), p, "", "", func(*arena.Bot) bool { return true })
			var refused *Refused
			if c.refused && (!errors.As(err, &refused) || refused.Reason != OutOfMemory(0)) {
				t.Errorf("%s, chair %d: not refused: %q, %v", name, chair, why, err)
			}
			if !c.refused && (err != nil || why == "" || m.Stops == 0 || m.Stopped != arena.FaultMemory || m.Peak != 0) {
				t.Errorf("%s, chair %d: no warning: %+v, %q, %v", name, chair, m, why, err)
			}
			if _, _, err := measure(t.Context(), p, "", "", func(*arena.Bot) bool { return false }); !errors.As(err, new(*NoMemory)) {
				t.Errorf("%s, chair %d, without room: %v", name, chair, err)
			}
		}
	}
}

// A bot that stops as it loads would not start, unless this computer lacks the
// memory for it: as the bot itself loads, or as a copy does, or one that
// replaces another.
func TestALoadForWantOfMemory(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		line, start string
		lacks       bool // it looks like a want of memory
	}{
		"Go":             {"fatal error: out of memory", "(call $say) unreachable", true},
		"Python":         {"MemoryError: ", "(return (call $err))", true},
		"something else": {"no table file", "(return (call $err))", false},
		"silent":         {"", "unreachable", false},
	} {
		p := lacking(t, 0, c.line, "", c.start, "", "")
		for _, room := range []bool{true, false} {
			_, why, err := measure(t.Context(), p, "", "", func(*arena.Bot) bool { return room })
			var refused *Refused
			var none *NoMemory
			if why != "" || errors.As(err, &none) != (c.lacks && !room) || errors.As(err, &refused) == (c.lacks && !room) {
				t.Errorf("%s, room %t: %q, %v", name, room, why, err)
			} else if refused != nil && (!strings.HasPrefix(refused.Reason, "it would not start: ") || strings.Contains(refused.Reason, shortToo) == room) {
				t.Errorf("%s, room %t: %v", name, room, err)
			}
		}
	}
}

// What the ABI check finds, before the hands, follows the same rule. A wrong
// version has nothing to do with memory.
func TestTheABIForWantOfMemory(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		f           *arena.Fault
		none, short bool // without room
		always      bool // it is this computer's with room too
	}{
		"fine":         {nil, false, false, false},
		"refused":      {&arena.Fault{Kind: arena.FaultHost, Detail: "x", NoMemory: true}, true, false, true},
		"says so":      {&arena.Fault{Kind: arena.FaultTrap, Detail: "x (os error 12): cannot allocate memory"}, true, false, false},
		"said so once": {&arena.Fault{Kind: arena.FaultTrap, Detail: "x; the bot said: fatal error: out of memory"}, false, true, false},
		"traps":        {&arena.Fault{Kind: arena.FaultTrap, Detail: "x"}, false, true, false},
		"version":      {&arena.Fault{Kind: arena.FaultABI, Detail: "x"}, false, false, false},
	} {
		for _, room := range []bool{true, false} {
			f, err := abiFault(c.f, nil, false, func(uint64) bool { return room })
			if errors.As(err, new(*NoMemory)) != (c.none && !room || c.always) {
				t.Errorf("%s, room %t: %v", name, room, err)
			} else if err == nil && (f == nil) != (c.f == nil) || f != nil && strings.Contains(f.Detail, shortToo) != (c.short && !room) {
				t.Errorf("%s, room %t: %+v", name, room, f)
			}
		}
	}
}

// What the module itself writes in the ABI check counts, in whatever language.
func TestTheABICheckReadsTheBotsWords(t *testing.T) {
	t.Parallel()
	for line, lacks := range map[string]bool{
		"fatal error: out of memory":             true,
		"MemoryError: ":                          true,
		"memory allocation of 4096 bytes failed": true,
		"no such card":                           false,
	} {
		p := lacking(t, 0, line, "(call $say) unreachable", "", "", "")
		for _, room := range []bool{true, false} {
			f, err := checkABI(p, func(uint64) bool { return room })
			if none := errors.As(err, new(*NoMemory)); none != (lacks && !room) || !none && (err != nil || f == nil || strings.Contains(f.Detail, shortToo) == room) {
				t.Errorf("%s, room %t: %+v, %v", line, room, f, err)
			}
		}
	}
}

func TestWords(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 5000)
	for _, c := range []struct {
		lacks bool
		wrote []string
	}{
		{true, []string{"Memory", "Error", ": \n"}},
		{true, []string{"MemoryError"}},
		{true, []string{"fatal error: out of memory\n\ngoroutine 1:\n" + strings.Repeat(long+"\n", 3), "end"}},
		{true, []string{long + " MemoryError"}},
		{true, []string{long, long, " MemoryError\nx\n"}},
		{false, []string{"Memory\nError\n"}},
		{false, []string{"all well\n", "\n", ""}},
	} {
		var w words
		for _, s := range c.wrote {
			if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
				t.Fatal(n, err)
			}
		}
		if w.lacks() != c.lacks || len(w.line) > 4096 {
			t.Errorf("%.60q: %t, %d bytes kept", c.wrote, w.lacks(), len(w.line))
		}
		if w.forget(); w.lacks() {
			t.Errorf("%.60q: not forgotten", c.wrote)
		}
	}
}

// What the system itself said as the bot loaded needs no second asking.
func TestASystemRefusal(t *testing.T) {
	t.Parallel()
	p := lacking(t, 0, "", "", "unreachable", "", "")
	b, err := SeatWithin(p, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.Fault().Kind, b.Fault().NoMemory = arena.FaultHost, true
	all := tally{spare: func(*arena.Bot) bool { return true }, said: map[*arena.Bot]*words{b: {}}}
	if all.stop("", b); !errors.As(all.end, new(*NoMemory)) || !all.unmeasured {
		t.Errorf("%v", all.end)
	}
}
