package session

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// programs are the wasm bots the tests seat, each built once: this
// package's guests from testdata/guests (tgen, limitsbot), the arena's
// hostile ones from ../arena/testdata/guests, and hand-written ones from
// WebAssembly text.
var programs = struct {
	sync.Mutex
	m map[string]*arena.Program
}{m: map[string]*arena.Program{}}

func program(t *testing.T, name string) *arena.Program {
	t.Helper()
	programs.Lock()
	defer programs.Unlock()
	if p := programs.m[name]; p != nil {
		return p
	}
	var wasm []byte
	var err error
	if wat, ok := wats[name]; ok {
		wasm, err = wasmtime.Wat2Wasm(wat)
	} else {
		dir := "../arena/testdata/guests/" + name
		if _, err := os.Stat("testdata/guests/" + name); err == nil {
			dir = "testdata/guests/" + name
		}
		wasm, err = arena.Build(dir, testtier.GuestBuildFlags...)
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	programs.m[name] = p
	return p
}

// wats are hand-written guests: a module of ABI version 1 (no longer
// spoken) that checks or calls, and a version 2 module whose every reply
// is an error longer than its buffer.
var wats = map[string]string{
	// It checks or folds, and holds 2 pages, but 102 once it has acted in chair 3.
	"chair3grows": `(module (memory (export "memory") 2) (global $grown (mut i32) (i32.const 0))
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(if (i32.and (i32.eq (i32.load (i32.const 4)) (i32.const 3)) (i32.eqz (global.get $grown))) (then
				(drop (memory.grow (i32.const 100))) (global.set $grown (i32.const 1))))
			(i64.shl (i64.extend_i32_u (i32.load (i32.const 52))) (i64.const 32))))`,
	// It checks or calls, and keeps notes on every bot it meets: 100 pages each.
	"notes": notesGuest(100, "(if (result i64) (i32.load (i32.const 52)) (then (i64.const 0x100000000)) (else (i64.const 0x200000000)))"),
	// The same, one page each, and it bets or calls all it has.
	"shovingnotes": notesGuest(1, "(if (result i64) (i32.load (i32.const 64)) (then (i64.or (i64.const 0x300000000) (i64.extend_i32_u (i32.load (i32.const 64))))) (else (if (result i64) (i32.load (i32.const 52)) (then (i64.const 0x100000000)) (else (i64.const 0x200000000)))))"),
	"version1":     watGuest(1, "(if (result i64) (i32.load (i32.const 52)) (then (i64.const 0x100000000)) (else (i64.const 0x200000000)))"),
	"badreply":     watGuest(2, "(i64.const 0x8000000040000000)"),
	// It checks or folds, and stops in chair 3.
	"chair3stops": watGuest(2, "(if (i32.eq (i32.load (i32.const 4)) (i32.const 3)) (then unreachable)) (i64.shl (i64.extend_i32_u (i32.load (i32.const 52))) (i64.const 32))"),
}

// notesGuest is a guest that acts by act, and grows by pages for each new
// fingerprint it sees in a State (layout 4 ends with the chairs'). It marks
// those it has seen in its second page, by their first two bytes.
func notesGuest(pages int, act string) string {
	return fmt.Sprintf(`(module (memory (export "memory") 2) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_state_layout") (result i32) (i32.const 4))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param $n i32) (result i64) (local $at i32) (local $mark i32)
			(local.set $at (i32.sub (local.get $n) (i32.const 192)))
			(loop $chairs
				(local.set $mark (i32.add (i32.const 65536) (i32.load16_u (local.get $at))))
				(if (i32.eqz (i32.load8_u (local.get $mark))) (then
					(i32.store8 (local.get $mark) (i32.const 1))
					(if (i32.eq (memory.grow (i32.const %d)) (i32.const -1)) (then unreachable))))
				(local.set $at (i32.add (local.get $at) (i32.const 32)))
				(br_if $chairs (i32.lt_u (local.get $at) (local.get $n))))
			%s))`, pages, act)
}

func watGuest(version int, act string) string {
	return `(module (memory (export "memory") 2) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const ` + string(rune('0'+version)) + `))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) ` + act + `))`
}

// seats loads a bot for each name; the test closes them.
func seats(t *testing.T, names ...string) []sdk.Bot {
	t.Helper()
	var bs []sdk.Bot
	for _, n := range names {
		b, err := Seat(program(t, n), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		bs = append(bs, b)
	}
	return bs
}

// pool replaces defenders with fresh callers.
func pool(t *testing.T) func(int) (sdk.Bot, error) {
	return func(int) (sdk.Bot, error) { return seats(t, "caller")[0], nil }
}

// Ring guests play a full table: every decision their own legal move, and
// nobody stands up. The raisers bet, so hands go past a check-down; the
// seats guest checks every State's Button and Seats against the rest of
// it.
func TestWasmTable(t *testing.T) {
	t.Parallel()
	ps := seats(t, "caller", "raiser", "caller", "raiser", "caller", "seats")
	res, err := Play(Config{Seed: 11, Players: ps, HandCap: 60})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hands != 60 || res.Stopped != "cap" || len(res.Entries) != 6 {
		t.Fatalf("%d hands (%s), %d entries", res.Hands, res.Stopped, len(res.Entries))
	}
	for _, e := range res.Entries {
		r := e.Player.(*arena.Bot).Report()
		if r.Fault != nil || r.Decisions == 0 || r.Played != r.Decisions {
			t.Fatalf("chair %d: %d decisions, %d played, first error %q, fault %v", e.Chair, r.Decisions, r.Played, r.FirstError, r.Fault)
		}
	}
	netsAddUp(t, res)
}

// Defenders that run out of fuel, trap, or break the ABI in a reply stand
// up after the hand they broke in, and a fresh defender takes each chair.
func TestWasmDefendersStandUp(t *testing.T) {
	t.Parallel()
	ps := seats(t, "caller", "fuelburn", "recurse", "badreply", "raiser", "caller")
	res, err := Play(Config{Seed: 11, Players: ps, Replace: pool(t), HandCap: 60})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hands != 60 || res.Stopped != "cap" || len(res.Entries) != 9 {
		t.Fatalf("%d hands (%s), %d entries", res.Hands, res.Stopped, len(res.Entries))
	}
	want := map[int]arena.FaultKind{1: arena.FaultMatchFuel, 2: arena.FaultTrap, 3: arena.FaultABI}
	for chair, kind := range want {
		e := res.Entries[chair]
		if e.Fault == nil || e.Fault.Kind != kind || e.To != e.Fault.Hand {
			t.Fatalf("chair %d: %+v, want a %s fault in its last hand", chair, e, kind)
		}
	}
	for _, e := range res.Entries[6:] {
		f, ok := want[e.Chair]
		if !ok || e.Fault != nil || e.From != res.Entries[e.Chair].To+1 || e.To != 60 {
			t.Fatalf("replacement %+v (for a %s fault)", e, f)
		}
		delete(want, e.Chair)
	}
	netsAddUp(t, res)
}

// A challenger that traps ends the table after that hand.
func TestWasmChallengerFault(t *testing.T) {
	t.Parallel()
	ps := seats(t, "caller", "raiser", "caller", "recurse", "raiser", "caller")
	res, err := Play(Config{Seed: 11, Players: ps, Challenger: 3, Replace: pool(t), HandCap: 60})
	if err != nil {
		t.Fatal(err)
	}
	c := res.Entries[3]
	if res.Stopped != "fault" || c.Fault == nil || c.Fault.Kind != arena.FaultTrap || res.Hands != c.Fault.Hand || len(res.Entries) != 6 {
		t.Fatalf("%d hands (%s), challenger %+v", res.Hands, res.Stopped, c)
	}
	netsAddUp(t, res)
}

// A module of another ABI version fails to load: as a defender it is
// replaced before the first hand, and as the challenger the table never
// starts.
func TestWasmOtherVersionRefused(t *testing.T) {
	ps := seats(t, "caller", "raiser", "version1", "caller", "raiser", "caller")
	t.Parallel()
	res, err := Play(Config{Seed: 11, Players: ps, Replace: pool(t), HandCap: 5})
	if err != nil {
		t.Fatal(err)
	}
	if e := res.Entries[2]; e.Fault == nil || e.Fault.Kind != arena.FaultABI || e.Fault.Decision != 0 || e.To != 0 || len(res.Entries) != 7 {
		t.Fatalf("the version 1 defender: %+v; %d entries", e, len(res.Entries))
	}
	ps = seats(t, "version1", "raiser", "caller", "caller", "raiser", "caller")
	res, err = Play(Config{Seed: 11, Players: ps, HandCap: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hands != 0 || res.Stopped != "fault" || res.Entries[0].Fault.Kind != arena.FaultABI {
		t.Fatalf("a version 1 challenger: %d hands (%s), %+v", res.Hands, res.Stopped, res.Entries[0])
	}
}

// A seat's budget gains 100 million fuel at each decision: a bot
// that spends 60 million on every one plays on at a seat, and runs
// dry at 20 million a decision.
func TestRingSeatFuel(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	p := program(t, "steady")
	ring := seats(t, "steady", "steady", "steady", "steady", "steady", "steady")
	res, err := Play(Config{Seed: 3, Players: ring, HandCap: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Entries {
		if e.Fault != nil {
			t.Fatalf("chair %d at a seat: %v", e.Chair, e.Fault)
		}
	}
	lean, err := p.Start(arena.Config{Limits: arena.Limits{StartFuel: StartFuel, StartTimeout: StartTimeout, FuelPerDecision: 20_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	defer lean.Close()
	ps := seats(t, "steady", "steady", "steady", "steady", "steady")
	ps = append(ps, lean)
	res, err = Play(Config{Seed: 3, Players: ps, Challenger: 5, HandCap: 20})
	if err != nil {
		t.Fatal(err)
	}
	if f := res.Entries[5].Fault; f == nil || f.Kind != arena.FaultMatchFuel {
		t.Fatalf("at 20 million a decision: %v", f)
	}
}
