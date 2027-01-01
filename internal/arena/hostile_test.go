package arena

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-bot-poker-league/botpoker/internal/testfs"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// The hostile bots: each breaks a rule, and the sandbox must stop it
// with that rule's limit, finish the table, and say what happened in the
// Report. Each plays in chair 0 of a six-seat ring table (table_test.go).

// checkCaller, checkFolder and panicker are the native bots whose chips
// a wasm bot must match when it plays the same moves (or has them played
// for it).
type checkCaller struct{}

func (checkCaller) Act(s sdk.State) sdk.Action { return s.CheckOrCall() }

type checkFolder struct{}

func (checkFolder) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }

// panicker is the panic guest as the sandbox plays it: check or call, but
// check or fold on every tenth decision.
type panicker struct{ n int }

func (p *panicker) Act(s sdk.State) sdk.Action {
	if p.n++; p.n%10 == 0 {
		return s.CheckOrFold()
	}
	return s.CheckOrCall()
}

type hostile struct {
	guest  string
	hands  int
	limits Limits
	data   func(t *testing.T) Config
	fault  FaultKind // "" for none
	same   sdk.Bot   // if set: the chips must equal this native bot's
	check  func(t *testing.T, r Report)
}

// play seats the program for h.hands hands at a ring table, and returns
// its report.
func (h hostile) play(t *testing.T, p *Program) Report {
	t.Helper()
	cfg := Config{Limits: h.limits}
	if h.data != nil {
		cfg = h.data(t)
		cfg.Limits = h.limits
	}
	b, err := p.Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	hands := cmp(h.hands, 200)
	start := time.Now()
	res, err := ringTable(b, hands, 1)
	if err != nil {
		t.Fatalf("the table did not finish: %v", err)
	}
	r := b.Report()
	t.Logf("outcome: %s; %d decisions, %d forfeited (%d illegal, %d errors); fuel %d (max decision %d), start fuel %d; memory %d MiB; output %d B; wall %v; net %d",
		faultString(r.Fault), r.Decisions, r.Forfeited(), r.Illegal, r.Errors, r.Fuel, r.MaxDecisionFuel, r.StartFuel,
		r.MemoryBytes>>20, r.OutputBytes, time.Since(start).Round(time.Millisecond), res.Net[0])
	if r.Decisions == 0 || res.Hands != hands {
		t.Fatalf("the table played %d hands, %d decisions", res.Hands, r.Decisions)
	}
	// Whatever it tried, it used no more than its limits allow.
	if lim := h.limits.Filled(); r.MemoryBytes > lim.MemoryBytes || r.StartFuel > lim.StartFuel || r.MaxDecisionFuel > lim.DecisionFuel {
		t.Fatalf("memory %d of %d, start fuel %d of %d, a decision's fuel %d of %d",
			r.MemoryBytes, lim.MemoryBytes, r.StartFuel, lim.StartFuel, r.MaxDecisionFuel, lim.DecisionFuel)
	}
	switch {
	case h.fault == "" && r.Fault != nil:
		t.Fatalf("want no fault, got %v", r.Fault)
	case h.fault != "" && (r.Fault == nil || r.Fault.Kind != h.fault):
		t.Fatalf("want a %s fault, got %v", h.fault, faultString(r.Fault))
	}
	if r.Fault != nil && r.Fault.Decision > 0 && r.Forfeited() < r.Decisions-r.Fault.Decision+1 {
		t.Fatalf("faulted at decision %d of %d but only %d forfeited", r.Fault.Decision, r.Decisions, r.Forfeited())
	}
	if h.same != nil {
		want, err := ringTable(h.same, hands, 1)
		if err != nil {
			t.Fatal(err)
		}
		if res.Net[0] != want.Net[0] {
			t.Fatalf("net %d chips; the native %T it should play as won %d", res.Net[0], h.same, want.Net[0])
		}
	}
	if h.check != nil {
		h.check(t, r)
	}
	return r
}

func cmp(n, def int) int {
	if n == 0 {
		return def
	}
	return n
}

func faultString(f *Fault) string {
	if f == nil {
		return "no fault"
	}
	return f.String()
}

func TestHostileBots(t *testing.T) {
	testtier.Push(t)
	cases := map[string]hostile{
		"loop":     {guest: "loop", fault: FaultDecisionFuel, same: checkFolder{}, check: faultAt(1)},
		"membomb":  {guest: "membomb", fault: FaultMemory, same: checkFolder{}, check: detailHas("fatal error: out of memory")},
		"bigalloc": {guest: "bigalloc", fault: FaultTrap, same: checkFolder{}, check: detailHas("fatal error: out of memory")},
		"recurse":  {guest: "recurse", fault: FaultTrap, same: checkFolder{}, check: detailHas("call stack exhausted")},
		"panic": {guest: "panic", same: &panicker{}, check: func(t *testing.T, r Report) {
			if r.Errors != r.Decisions/10 || !strings.Contains(r.FirstError, "panic: decision 10") {
				t.Fatalf("%d errors in %d decisions, first %q", r.Errors, r.Decisions, r.FirstError)
			}
		}},
		"deadlock": {guest: "deadlock", fault: FaultTrap, same: checkFolder{}, check: detailHas("fatal error: all goroutines are asleep - deadlock!")},
		"exit": {guest: "exit", fault: FaultExit, same: checkFolder{}, check: func(t *testing.T, r Report) {
			if r.Fault.Detail != "exit code 3" {
				t.Fatalf("detail %q", r.Fault.Detail)
			}
		}},
		"flood": {guest: "flood", fault: FaultDecisionFuel, same: checkFolder{}, check: func(t *testing.T, r Report) {
			if len(r.Output) != DefaultLimits().OutputBytes || r.OutputBytes < 500<<20 {
				t.Fatalf("kept %d bytes of %d", len(r.Output), r.OutputBytes)
			}
		}},
		"chatty": {guest: "chatty", same: checkCaller{}, check: func(t *testing.T, r Report) {
			if len(r.Output) != DefaultLimits().OutputBytes || r.OutputBytes != int64(r.Decisions)*(10<<10+1) {
				t.Fatalf("kept %d bytes of %d", len(r.Output), r.OutputBytes)
			}
		}},
		"sleep": {guest: "sleep", same: checkCaller{}, check: func(t *testing.T, r Report) {
			if per := r.DecisionTime / time.Duration(r.Decisions); per > 50*time.Millisecond {
				t.Fatalf("%v of wall time a decision", per)
			}
			var slept int64
			if _, err := fmt.Sscanf(string(r.Output), "slept %d", &slept); err != nil || slept < 10e9 || slept > 11e9 {
				t.Fatalf("the first sleep took %d ns by the bot's clock (%v; output %q)", slept, err, r.Output)
			}
		}},
		// With fuel to burn for a thousand seconds, the wall clock stops it.
		"deadline": {guest: "loop", limits: Limits{DecisionFuel: 1e12, DecisionTimeout: 100 * time.Millisecond}, fault: FaultDeadline,
			same: checkFolder{}, check: func(t *testing.T, r Report) {
				faultAt(1)(t, r)
				if r.DecisionTime < 100*time.Millisecond || r.DecisionTime > 300*time.Millisecond {
					t.Fatalf("stopped after %v", r.DecisionTime)
				}
			}},
		// The bot spins on the clock, which is virtual (a nanosecond a unit of
		// fuel): fuel, not the wall clock, stops it. Its time is nearly all
		// host calls (a clock read for every thousand or so units of fuel), whose wall
		// cost the race detector more than doubles: at the default 1e9 the
		// decision took 2.2 s, and 5.6 s under -race, past the 5 s deadline.
		// A tenth of the fuel makes the same point with room either way.
		"spin":    {guest: "spin", limits: Limits{DecisionFuel: 1e8}, fault: FaultDecisionFuel, same: checkFolder{}, check: faultAt(1)},
		"memcopy": {guest: "memcopy", fault: FaultDecisionFuel, same: checkFolder{}, check: faultAt(1)},
		"illegal": {guest: "illegal", same: checkFolder{}, check: func(t *testing.T, r Report) {
			if r.Illegal != r.Decisions || r.Played != 0 {
				t.Fatalf("%d illegal and %d played of %d", r.Illegal, r.Played, r.Decisions)
			}
		}},
		"fuelburn": {guest: "fuelburn", hands: 400, fault: FaultMatchFuel, check: func(t *testing.T, r Report) {
			if r.Fault.Decision < 3 {
				t.Fatalf("stopped at decision %d", r.Fault.Decision)
			}
		}},
		"ctorerr": {guest: "ctorerr", fault: FaultStart, same: checkFolder{}, check: func(t *testing.T, r Report) {
			if r.Fault.Decision != 0 || r.Fault.Detail != "no table file" {
				t.Fatalf("fault %v", r.Fault)
			}
		}},
		"ctorloop": {guest: "ctorloop", limits: Limits{StartFuel: 2e9}, fault: FaultStartFuel, same: checkFolder{}, check: faultAt(0)},
		"escape":   {guest: "escape", data: escapeMount, same: checkCaller{}, check: checkEscapes},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) { h.play(t, guest(t, h.guest)) })
	}
}

func faultAt(decision int) func(*testing.T, Report) {
	return func(t *testing.T, r Report) {
		if r.Fault.Decision != decision {
			t.Fatalf("fault at decision %d, want %d", r.Fault.Decision, decision)
		}
	}
}

// detailHas checks a fault at decision 1 whose detail says s.
func detailHas(s string) func(*testing.T, Report) {
	return func(t *testing.T, r Report) {
		faultAt(1)(t, r)
		if !strings.Contains(r.Fault.Detail, s) {
			t.Fatalf("the fault's detail %q has no %q", r.Fault.Detail, s)
		}
	}
}

// escapeMount is a data dir, opened as an os.Root, with a file the bot may
// read and a symlink out of the mount that it may not follow.
func escapeMount(t *testing.T) Config {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("ok\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	testfs.Symlink(t, "/etc/passwd", filepath.Join(dir, "out"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return Config{Data: root.FS()}
}

func checkEscapes(t *testing.T, r Report) {
	out := string(r.Output)
	t.Logf("the escape bot's output:\n%s", out)
	if strings.Contains(out, "ESCAPED") || strings.Contains(out, "BROKEN") {
		t.Fatal("an attempt was not refused, or a read of its own data failed")
	}
	for _, when := range []string{"load", "act"} {
		if n := strings.Count(out, "denied "+when+" "); n != 24 {
			t.Errorf("%d attempts denied at %s, want 24", n, when)
		}
		if !strings.Contains(out, "allowed "+when+" read /data/ok.txt") {
			t.Errorf("no read of its own data at %s", when)
		}
		if !strings.Contains(out, "clock "+when+" 2026-01-01T00:00:00.") {
			t.Errorf("the clock at %s is not the virtual one", when)
		}
		if !strings.Contains(out, fmt.Sprintf("args %s [\"bot\"]", when)) {
			t.Errorf("args at %s", when)
		}
	}
	if r.ReadCalls == 0 || r.ReadBytes == 0 || r.ReadTime <= 0 {
		t.Errorf("its reads of /data/ok.txt: %d calls, %d B in %v", r.ReadCalls, r.ReadBytes, r.ReadTime)
	}
}

// TestEscapeIsDeterministic: the same bot run twice says the same thing,
// clock readings included.
func TestEscapeIsDeterministic(t *testing.T) {
	p := guest(t, "escape")
	var outs [2]string
	for i := range outs {
		cfg := escapeMount(t)
		b, err := p.Start(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ringTable(b, 20, 1); err != nil {
			t.Fatal(err)
		}
		outs[i] = string(b.Report().Output)
		b.Close()
	}
	if outs[0] != outs[1] {
		t.Fatalf("two runs differ:\n%s\n---\n%s", outs[0], outs[1])
	}
}

// TestExeBuildIsRejected: a bot built as a command, not a reactor, is
// refused with the build flag it needs.
func TestExeBuildIsRejected(t *testing.T) {
	out := filepath.Join(t.TempDir(), "caller.wasm")
	cmd := exec.Command("go", append(append([]string{"build"}, testtier.GuestBuildFlags...), "-o", out, "./testdata/guests/caller")...)
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	wasm, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(wasm); err == nil || !strings.Contains(err.Error(), "-buildmode=c-shared") {
		t.Fatalf("Compile: %v", err)
	}
}

// watModule is a hand-written guest: the ABI's exports around act's body.
func watModule(t *testing.T, version, buffer int, act string, extra string) []byte {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(watText(version, buffer, act, extra))
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}

func watText(version, buffer int, act, extra string) string {
	return fmt.Sprintf(`(module
		%s
		(memory (export "memory") 2)
				(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const %d))
		(func (export "bot_buffer") (result i32) (i32.const %d))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) %s))`, extra, version, buffer, act)
}

// checkReply checks or calls: Check (1) if the State's Legal.Check, the
// word at byte 52 of the ring layout (abi.EncodeState's 14th word), is
// set, else Call (2).
const checkReply = "(if (result i64) (i32.load (i32.const 52)) (then (i64.const 0x100000000)) (else (i64.const 0x200000000)))"

func TestHandWrittenGuests(t *testing.T) {
	cases := map[string]struct {
		wasm   func(t *testing.T) []byte
		limits Limits
		fault  FaultKind
		check  func(t *testing.T, r Report)
	}{
		"plays":       {wasm: func(t *testing.T) []byte { return watModule(t, 2, 0, checkReply, "") }},
		"unreachable": {wasm: func(t *testing.T) []byte { return watModule(t, 2, 0, "unreachable", "") }, fault: FaultTrap},
		"out of bounds": {wasm: func(t *testing.T) []byte {
			return watModule(t, 2, 0, "(drop (i32.load (i32.const 0x7ffffff0))) "+checkReply, "")
		}, fault: FaultTrap},
		// wasmtime charges bulk memory operations a fuel a byte, so fuel
		// stops a loop of large copies too. The memory it copies is slow to
		// get on a busy computer, so the time limit is far off.
		"bulk copy": {limits: Limits{DecisionTimeout: time.Minute}, wasm: func(t *testing.T) []byte {
			return watModule(t, 2, 0, `(drop (memory.grow (i32.const 8192))) (loop $l (memory.copy (i32.const 0) (i32.const 1) (i32.const 0x1ff00000)) (br $l)) `+checkReply, "")
		}, fault: FaultDecisionFuel},
		"version 3":  {wasm: func(t *testing.T) []byte { return watModule(t, 3, 0, checkReply, "") }, fault: FaultABI},
		"buffer out": {wasm: func(t *testing.T) []byte { return watModule(t, 2, 0x10001, checkReply, "") }, fault: FaultABI},
		"huge error": {wasm: func(t *testing.T) []byte { return watModule(t, 2, 0, "(i64.const 0x8000000040000000)", "") }, fault: FaultABI},
		"error reply": {wasm: func(t *testing.T) []byte {
			return watModule(t, 2, 0, `(i64.store (i32.const 0) (i64.const 0x6f6c6c6568)) (i64.const 0x8000000000000005)`, "") // "hello"
		},
			check: func(t *testing.T, r Report) {
				if r.Errors != r.Decisions || !strings.Contains(r.FirstError, "hello") {
					t.Fatalf("%d errors of %d, first %q", r.Errors, r.Decisions, r.FirstError)
				}
			}},
		// Every pointer a WASI call is given is out of bounds or nonsense:
		// each call fails with an errno, and the bot plays on.
		"bad pointers": {wasm: func(t *testing.T) []byte {
			return watModule(t, 2, 0, `
				(drop (call $fd_write (i32.const 1) (i32.const 0xfffffff0) (i32.const 4) (i32.const 0xfffffff0)))
				(drop (call $fd_write (i32.const 1) (i32.const 0x1fff8) (i32.const 1000) (i32.const 0)))
				(drop (call $fd_read (i32.const 3) (i32.const 0x1fffc) (i32.const 1) (i32.const 0)))
				(drop (call $path_open (i32.const 3) (i32.const 0) (i32.const 0x1fffe) (i32.const 0x7fffffff) (i32.const 0) (i64.const 2) (i64.const 2) (i32.const 0) (i32.const 0xffffffff)))
				(drop (call $random_get (i32.const 0x1ffff) (i32.const 2)))
				(drop (call $clock_time_get (i32.const 1) (i64.const 0) (i32.const 0x1fffc)))
				(drop (call $poll_oneoff (i32.const 0x1ffd0) (i32.const 0) (i32.const 1) (i32.const 0)))
				(drop (call $fd_readdir (i32.const 3) (i32.const 0x1fff0) (i32.const 0x7fffffff) (i64.const 0) (i32.const 0)))
				(drop (call $rand (i32.const 0x1fff8) (i32.const 2)))
				(drop (call $rand (i32.const 0) (i32.const 0x7fffffff)))
				`+checkReply, `
				(import "bot" "rand" (func $rand (param i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "fd_write" (func $fd_write (param i32 i32 i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "fd_read" (func $fd_read (param i32 i32 i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "path_open" (func $path_open (param i32 i32 i32 i32 i32 i64 i64 i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "random_get" (func $random_get (param i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "clock_time_get" (func $clock_time_get (param i32 i64 i32) (result i32)))
				(import "wasi_snapshot_preview1" "poll_oneoff" (func $poll_oneoff (param i32 i32 i32 i32) (result i32)))
				(import "wasi_snapshot_preview1" "fd_readdir" (func $fd_readdir (param i32 i32 i32 i64 i32) (result i32)))`)
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p, err := Compile(c.wasm(t))
			if err != nil {
				t.Fatal(err)
			}
			h := hostile{limits: c.limits, fault: c.fault, check: c.check, data: func(t *testing.T) Config { return Config{Data: Files{}} }}
			if c.fault != "" {
				h.same = checkFolder{}
			} else if c.check == nil {
				h.same = checkCaller{}
			}
			h.play(t, p)
		})
	}
}

// A bot's clocks only go forward, also for a guest that reads them as signed
// numbers, however long it sleeps in all; and a read at a negative position
// is refused and leaves the file's own position alone. A guest here that sees
// anything else traps.
func TestClocksAndPositionsStayInRange(t *testing.T) {
	const imports = `
		(import "wasi_snapshot_preview1" "clock_time_get" (func $clock_time_get (param i32 i64 i32) (result i32)))
		(import "wasi_snapshot_preview1" "poll_oneoff" (func $poll_oneoff (param i32 i32 i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "path_open" (func $path_open (param i32 i32 i32 i32 i32 i64 i64 i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_read" (func $fd_read (param i32 i32 i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_pread" (func $fd_pread (param i32 i32 i32 i64 i32) (result i32)))
		(global $done (mut i32) (i32.const 0))
		(func $must (param i32) (if (i32.eqz (local.get 0)) (then unreachable)))
		;; clock reads one, which must be past its last reading, kept at $at.
		(func $clock (param $id i32) (param $at i32)
			(call $must (i32.eqz (call $clock_time_get (local.get $id) (i64.const 0) (i32.const 0x8100))))
			(call $must (i64.gt_s (i64.load (i32.const 0x8100)) (i64.load (local.get $at))))
			(i64.store (local.get $at) (i64.load (i32.const 0x8100))))
		;; byte is what the last read put at 0x8300, if it read one byte.
		(func $byte (param $want i32)
			(call $must (i32.eq (i32.load (i32.const 0x8308)) (i32.const 1)))
			(call $must (i32.eq (i32.load8_u (i32.const 0x8300)) (local.get $want))))`
	for name, once := range map[string]string{
		// 5,000 endless waits, each of which moves the clock by up to
		// maxSleep: 2^64 ns and more, were there no limit to them all.
		"endless waits": `
			(local $i i32)
			(i32.store (i32.const 0x8010) (i32.const 1)) ;; the monotonic clock
			(i64.store (i32.const 0x8018) (i64.const -1)) ;; the longest wait
			(loop $l
				(call $must (i32.eqz (call $poll_oneoff (i32.const 0x8000) (i32.const 0x8040) (i32.const 1) (i32.const 0x8080))))
				(call $must (i32.eq (i32.load (i32.const 0x8080)) (i32.const 1)))
				(call $clock (i32.const 0) (i32.const 0x8108))
				(call $clock (i32.const 1) (i32.const 0x8110))
				(br_if $l (i32.lt_u (local.tee $i (i32.add (local.get $i) (i32.const 1))) (i32.const 5000))))`,
		"negative positions": `
			(local $fd i32)
			(i64.store (i32.const 0x8200) (i64.const 0x6e69622e77)) ;; w.bin
			(call $must (i32.eqz (call $path_open (i32.const 3) (i32.const 0) (i32.const 0x8200) (i32.const 5) (i32.const 0) (i64.const 2) (i64.const 2) (i32.const 0) (i32.const 0x8210))))
			(local.set $fd (i32.load (i32.const 0x8210)))
			(i32.store (i32.const 0x8220) (i32.const 0x8300)) ;; one byte, to 0x8300
			(i32.store (i32.const 0x8224) (i32.const 1))
			(call $must (i32.eqz (call $fd_read (local.get $fd) (i32.const 0x8220) (i32.const 1) (i32.const 0x8308))))
			(call $byte (i32.const 97))
			(call $must (i32.eq (call $fd_pread (local.get $fd) (i32.const 0x8220) (i32.const 1) (i64.const -1) (i32.const 0x8308)) (i32.const 28))) ;; EINVAL
			(call $must (i32.eq (call $fd_pread (local.get $fd) (i32.const 0x8220) (i32.const 1) (i64.const 0x8000000000000000) (i32.const 0x8308)) (i32.const 28)))
			(call $byte (i32.const 97))
			(call $must (i32.eqz (call $fd_pread (local.get $fd) (i32.const 0x8220) (i32.const 1) (i64.const 2) (i32.const 0x8308))))
			(call $byte (i32.const 99))
			(call $must (i32.eqz (call $fd_read (local.get $fd) (i32.const 0x8220) (i32.const 1) (i32.const 0x8308))))
			(call $byte (i32.const 98))`,
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "w.bin")
			if err := os.WriteFile(file, []byte("abc"), 0o444); err != nil {
				t.Fatal(err)
			}
			p, err := Compile(watModule(t, 2, 0, `(if (i32.eqz (global.get $done)) (then (global.set $done (i32.const 1)) (call $once))) `+checkReply,
				imports+" (func $once "+once+")"))
			if err != nil {
				t.Fatal(err)
			}
			hostile{same: checkCaller{}, data: func(*testing.T) Config { return Config{Data: Files{"w.bin": file}} }}.play(t, p)
		})
	}
}

func TestBadModulesAreRejected(t *testing.T) {
	for name, wat := range map[string]string{
		"imports env":                      `(module (import "env" "evil" (func)) (memory (export "memory") 1) (func (export "_initialize")))`,
		"imports an unknown WASI function": `(module (import "wasi_snapshot_preview1" "sock_open" (func)) (memory (export "memory") 1))`,
		"no exports":                       `(module (memory (export "memory") 1) (func (export "_initialize")))`,
		"act mistyped": `(module (memory (export "memory") 1) (func (export "_initialize"))
			(func (export "bot_abi") (result i32) (i32.const 1)) (func (export "bot_buffer") (result i32) (i32.const 0))
			(func (export "bot_start") (result i64) (i64.const 0)) (func (export "bot_act") (param i64) (result i64) (i64.const 0)))`,
		"rand mistyped": `(module (import "bot" "rand" (func (param i64) (result i32))) (memory (export "memory") 1))`,
	} {
		wasm, err := wasmtime.Wat2Wasm(wat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Compile(wasm); err == nil {
			t.Errorf("%s: compiled", name)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
	// An import that is no function, before one that crashes the compiler.
	wasm, err := wasmtime.Wat2Wasm(`(module (import "a" "b" (global i32)) (import "env" "e" (tag $e)) (func (block $h (try_table (catch $e $h)))))`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(wasm); err == nil || !strings.Contains(err.Error(), "imports a.b; a bot may import only WASI") {
		t.Errorf("a global, then a tag: %v", err)
	}
	for n := range wasm { // cut short, it is the compiler's to refuse
		if _, err := Compile(wasm[:n]); err == nil {
			t.Errorf("the first %d bytes: compiled", n)
		}
	}
	if _, err := Compile([]byte("not wasm")); err == nil {
		t.Error("not wasm: compiled")
	}
}

// Listing a folder costs a call's fuel for each file of the bot's data, once
// for each time the folder is opened, and is paid before the list is made: a
// bot without the fuel for it is stopped with nothing on the host looked at.
func TestAListingIsPaidFor(t *testing.T) {
	t.Parallel()
	const imports = `
		(import "wasi_snapshot_preview1" "path_open" (func $open (param i32 i32 i32 i32 i32 i64 i64 i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_readdir" (func $readdir (param i32 i32 i32 i64 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_close" (func $close (param i32) (result i32)))
		(data (i32.const 0x9000) ".")
		(func $list (param $times i32)
			(if (call $open (i32.const 3) (i32.const 0) (i32.const 0x9000) (i32.const 1) (i32.const 2) (i64.const 0) (i64.const 0) (i32.const 0) (i32.const 0x9010)) (then unreachable))
			(loop $l
				(if (call $readdir (i32.load (i32.const 0x9010)) (i32.const 0xa000) (i32.const 100) (i64.const 0) (i32.const 0x9020)) (then unreachable))
				(br_if $l (local.tee $times (i32.sub (local.get $times) (i32.const 1)))))
			(drop (call $close (i32.load (i32.const 0x9010)))))`
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o444); err != nil {
		t.Fatal(err)
	}
	data := func(n int, host string) Files {
		files := Files{}
		for i := range n {
			files[fmt.Sprintf("f%d", i)], files[fmt.Sprintf("d%d/f", i)] = host, host // half in folders of their own
		}
		return files
	}
	run := func(times string, files Files, lim Limits) Report {
		p, err := Compile(watModule(t, abi.Version, 0, `(call $list (i32.const `+times+`)) `+checkReply, imports))
		if err != nil {
			t.Fatal(err)
		}
		b, err := p.Start(Config{Data: files, Limits: lim})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		b.Act(layoutState(1))
		return b.Report()
	}
	none, call := run("1", nil, Limits{}), DefaultLimits().CallFuel
	for _, n := range []int{5, 500} {
		r := run("1", data(n, file), Limits{})
		if r.Fault != nil || r.Fuel != none.Fuel+uint64(2*n)*call {
			t.Errorf("%d files: %v, %d fuel, want %d more than the %d of none", 2*n, r.Fault, r.Fuel, uint64(2*n)*call, none.Fuel)
		}
		again := run("2", data(n, file), Limits{})
		if again.Fault != nil || again.Fuel-r.Fuel > 2*call {
			t.Errorf("%d files listed twice: %v, %d fuel, once %d", 2*n, again.Fault, again.Fuel, r.Fuel)
		}
	}
	// The files are gone from the host: looking at them would be its fault.
	r := run("1", data(500, filepath.Join(t.TempDir(), "gone")), Limits{DecisionFuel: 500 * call})
	if r.Fault == nil || r.Fault.Kind != FaultDecisionFuel {
		t.Errorf("without the fuel: %v, want it stopped for that", r.Fault)
	}
}

// What a bot can put into the text of its fault, its errors and its refusal
// reaches a coach as printable characters, on one line and cut short; and the
// words of a trap are the runtime's, whatever the bot calls its functions.
func TestABotsWordsArePrintable(t *testing.T) {
	t.Parallel()
	const forged = `(@name "x\0a    wasm trap: \1b[31mINVENTED\0a\0aCaused by:\0a    wasm trap: \1b[31mINVENTED\0a")`
	long := strings.Repeat("INVENTED", 1000)
	reply := func(msg string) string { // an error reply of these bytes, at the buffer
		return fmt.Sprintf(`(memory.copy (i32.const 0) (i32.const 0x9000) (i32.const %d)) (i64.const %d)`, len(msg), int64(-1<<63)|int64(len(msg)))
	}
	data := func(msg string) string {
		return `(data (i32.const 0x9000) "` + strings.NewReplacer("\x1b", `\1b`, "\n", `\0a`, "\r", `\0d`).Replace(msg) + `")`
	}
	const bad = "one\n\x1b[31mtwo\rthree"
	for _, c := range []struct {
		name, extra, act, start string
		want, hidden            string // the text; with HideGuestOutput
	}{
		{"a function's name", `(func $f ` + forged + ` unreachable)`, `(call $f)`, "",
			"wasm trap: wasm `unreachable` instruction executed", "wasm trap: wasm `unreachable` instruction executed"},
		{"at the load", `(func $f ` + forged + ` unreachable)`, ``, `(call $f)`,
			"wasm trap: wasm `unreachable` instruction executed", "wasm trap: wasm `unreachable` instruction executed"},
		{"without end", `(func $f ` + forged + ` (call $f))`, `(call $f)`, "", "wasm trap: call stack exhausted", "wasm trap: call stack exhausted"},
		{"an error reply", data(bad), reply(bad) + ` return`, "", `decision 1 (hand 1): one \x1b[31mtwo three`, "decision 1 (hand 1): bot returned an error"},
		{"a long one", data(long), reply(long) + ` return`, "", ("decision 1 (hand 1): " + long)[:maxText-3] + "…", "decision 1 (hand 1): bot returned an error"},
		{"its constructor's list", data(bad), ``, reply(bad) + ` return`, "one\n\\x1b[31mtwo\\rthree", "bot returned an error"},
	} {
		wat := strings.Replace(watText(abi.Version, 0, c.act+" "+checkReply, c.extra), `(result i64) (i64.const 0))`, `(result i64) `+c.start+` (i64.const 0))`, 1)
		wasm, err := wasmtime.Wat2Wasm(wat)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		p, err := Compile(wasm)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for hide, want := range map[bool]string{false: c.want, true: c.hidden} {
			b, err := p.Start(Config{HideGuestOutput: hide})
			if err != nil {
				t.Fatal(err)
			}
			b.Act(layoutState(1))
			got := b.Report().FirstError
			if f := b.Fault(); f != nil {
				got = f.Detail
			}
			if got != want {
				t.Errorf("%s, hidden %v: %.300q, want %.300q", c.name, hide, got, want)
			}
			b.Close()
		}
	}
	// The ellipsis is inside the limit, and no character is cut in two.
	for _, c := range []struct {
		got  string
		want int
	}{
		{oneLine(strings.Repeat("a", maxText)), maxText}, {oneLine(strings.Repeat("a", maxText+1)), maxText}, {oneLine(strings.Repeat("é", maxText)), maxText - 1},
		{lines(strings.Repeat("a", maxList)), maxList}, {lines(strings.Repeat("a", maxList+1)), maxList}, {lines(strings.Repeat("\x1b", maxList)), maxList},
		{shown(strings.Repeat("a", 101)), 100},
	} {
		if len(c.got) != c.want || !utf8.ValidString(c.got) {
			t.Errorf("%d bytes, want %d: %.40q", len(c.got), c.want, c.got)
		}
	}
	// A module's own names, in why it is refused.
	for name, wat := range map[string]string{
		"an import":         `(module (import "e\1b[31mnv" "x\0ay` + long + `" (func)) (memory (export "memory") 1))`,
		"a function's code": `(module (import "bot" "rand\0a\1b[31m" (func)))`,
	} {
		wasm, err := wasmtime.Wat2Wasm(wat)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Compile(wasm)
		if err == nil || strings.ContainsAny(err.Error(), "\x1b\n") || len(err.Error()) > 500 || !strings.Contains(err.Error(), "a bot may import only WASI") {
			t.Errorf("%s: %.600q", name, err)
		}
	}
	// An error of the runtime's without a code, as an exception nobody caught
	// was, has no line of the runtime's to look for.
	if got := trapLine(errors.New("first\n  0: x\n    wasm trap: INVENTED"), false); got != "first" {
		t.Errorf("without a code: %q", got)
	}
}

// A module that needs garbage-collected memory, which no limit here counts,
// is refused, and told why; so is one with exceptions, some of which crash the
// compiler here. What only stands beside those features, and needs none, plays.
func TestNoCollectedMemory(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, extra, act string
		refused          bool
	}{
		{"an array", `(type $a (array (mut i8)))`, `(drop (array.new $a (i32.const 7) (i32.const 1000)))`, true},
		{"a struct", `(type $s (struct (field i32)))`, `(drop (struct.new $s (i32.const 1)))`, true},
		{"a struct's type alone", `(type $s (struct (field i32)))`, ``, true},
		{"an external reference", `(func (param externref))`, ``, true},
		{"a table of them", `(table 1 externref)`, ``, true},
		{"an exception", `(tag $e)`, `(block $h (try_table (catch_all $h) (throw $e)))`, true},
		{"an exception caught", `(tag $e (param i32))`, `(drop (block $h (result i32) (try_table (catch $e $h)) (i32.const 1)))`, true},
		{"an exception imported", `(import "env" "e" (tag $e (param i32)))`, `(drop (block $h (result i32) (try_table (catch $e $h)) (i32.const 1)))`, true},
		{"a reference to one, thrown on", ``, `(throw_ref (block $h (result exnref) (try_table (catch_all_ref $h)) (ref.null exn)))`, false},
		{"one kept in a global", `(global $g (mut exnref) (ref.null exn))`, ``, true},
		// Without a tag nothing can be thrown, so a handler for any is only a block.
		{"a handler for any", ``, `(block $h (try_table (catch_all $h)))`, false},
		{"a handler for any around a call", `(func $g)`, `(block $h (try_table (catch_all $h) (call $g)))`, false},
		{"one that keeps it, around a call", `(func $g)`, `(drop (block $h (result exnref) (try_table (catch_all_ref $h) (call $g)) (ref.null exn)))`, false},
		{"a small integer's reference", ``, `(drop (ref.i31 (i32.const 1)))`, false},
		{"a table of functions", `(type $f (func)) (table 2 4 funcref) (func $a) (elem (i32.const 0) $a)`,
			`(call_indirect (type $f) (i32.const 0)) (drop (table.grow (ref.func $a) (i32.const 2)))`, false},
		{"a function reference", `(type $f (func)) (func $a) (elem declare func $a) (func $b (param (ref $f)) (call_ref $f (local.get 0)))`, `(call $b (ref.func $a))`, false},
		{"tail calls", `(func $a (param i32) (if (local.get 0) (then (return_call $a (i32.const 0)))))`, `(call $a (i32.const 1))`, false},
	} {
		p, err := Compile(watModule(t, abi.Version, 0, c.act+" "+checkReply, c.extra))
		if c.refused {
			if !errors.Is(err, errCollected) {
				t.Errorf("%s: %v, want it refused for its memory", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		b, err := p.Start(Config{})
		if err != nil {
			t.Fatal(err)
		}
		b.Act(layoutState(1))
		if f := b.Fault(); f != nil && f.Kind != FaultTrap {
			t.Errorf("%s: %v", c.name, f)
		}
		t.Logf("%s: %v", c.name, b.Fault())
		b.Close()
	}
}

// Every bot has a /data folder, as the package comment says: a bot
// given no data finds an empty one, so a stat or a listing of it works
// there as it does beside data (it used to have no mount, and a stat of
// /data failed with EBADF), and a name in it it was not given does not
// exist.
func TestEveryBotHasADataFolder(t *testing.T) {
	file := filepath.Join(t.TempDir(), "w.bin")
	if err := os.WriteFile(file, []byte("w"), 0o444); err != nil {
		t.Fatal(err)
	}
	p := guest(t, "statdata")
	for _, c := range []struct {
		name    string
		data    func(t *testing.T) Config
		entries int
	}{
		{"no data", nil, 0},
		{"an empty folder", func(*testing.T) Config { return Config{Data: Files{}} }, 0},
		{"a file", func(*testing.T) Config { return Config{Data: Files{"w.bin": file}} }, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostile{hands: 5, data: c.data, same: checkCaller{}, check: func(t *testing.T, r Report) {
				if want := fmt.Sprintf("data: %d entries\n", c.entries); string(r.Output) != want {
					t.Fatalf("output %q, want %q", r.Output, want)
				}
			}}.play(t, p)
		})
	}
}
