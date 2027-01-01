package session

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// noPauses drops the waits between tries, for the test.
func noPauses(t *testing.T) {
	old := pauses
	pauses = make([]time.Duration, len(old))
	t.Cleanup(func() { pauses = old })
}

// counting is a module that counts its decisions in a global $n (1 in the
// first) and folds or calls on what it draws. grow is how many pages it
// asks for at decision 20, where it traps if refused.
func counting(t *testing.T, grow int) *Module { return countingBut(t, grow, "(i32.const 0)", "") }

// countingBut is counting that also does what in the decisions where when
// is not 0.
func countingBut(t *testing.T, grow int, when, what string) *Module {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module
		(import "bot" "rand" (func $rand (param i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(memory (export "memory") 2) (global $n (mut i32) (i32.const 0)) (global $x (mut i32) (i32.const 0)) (global $f (mut i32) (i32.const 0))
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (local $i i32)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(if ` + when + ` (then ` + what + `))
			(drop (call $rand (i32.const 70000) (i32.const 1)))
			(global.set $x (i32.add (global.get $x) (i32.and (i32.load (i32.const 70000)) (i32.const 1023))))
			(if (i32.eq (global.get $n) (i32.const 20)) (then
				(if (i32.eq (memory.grow (i32.const ` + fmt.Sprint(grow) + `)) (i32.const -1)) (then unreachable))))
			(drop (call $rand (i32.const 70000) (i32.const 1)))
			(loop $l ;; work that depends on every draw so far
				(local.set $i (i32.add (local.get $i) (i32.const 1)))
				(br_if $l (i32.lt_u (local.get $i) (global.get $x))))
			(i64.shl (i64.extend_i32_u (i32.and (i32.xor (global.get $x) (global.get $f)) (i32.const 1))) (i64.const 33))))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	return &Module{prog: p}
}

// repeatLimits are those of a bot started again.
var repeatLimits = arena.Limits{StartTimeout: RepeatTimeout, DecisionTimeout: RepeatTimeout}

// settled starts a bot of m's as a run does (Settle), in this process.
func settled(t *testing.T, m *Module) (*arena.Bot, error) {
	return Settle(t.Context(), new(Tries), 0, func(again bool) (*arena.Bot, error) {
		if again {
			return m.StartSeat(true, nil, nil, repeatLimits)
		}
		return m.StartSeat(true, nil, nil, arena.Limits{})
	})
}

// playAgain plays 60 hands of six of m's bots, any of which may be started
// again. first, if set, starts the bots first seated in place of m. again,
// if set, is called before each decision of a bot started again; short, if
// set, whenever such a bot finds this computer short of memory for it.
func playAgain(t *testing.T, m *Module, first func() *arena.Bot, again, short func()) (res Result, hands []HandRecord, repeats int, err error) {
	t.Helper()
	bots := make([]*arena.Bot, 6)
	players := make([]sdk.Bot, 6)
	for i := range bots {
		var err error
		if first != nil && i == 2 {
			bots[i] = first()
		} else if bots[i], err = settled(t, m); err != nil {
			t.Fatal(err)
		}
		players[i] = Name(bots[i], fmt.Sprintf("%064d", i))
	}
	defer func() {
		for _, b := range bots {
			b.Close()
		}
	}()
	var timeouts []time.Duration
	defer func() {
		played := 0
		for _, e := range res.Entries {
			if _, ok := e.Player.(timed); ok && e.Fault == nil && err == nil {
				played++
			}
		}
		if len(timeouts) < played {
			t.Errorf("%d bots started again play on, with deadlines %v", played, timeouts)
		}
		for _, d := range timeouts {
			if d != arena.DefaultLimits().DecisionTimeout {
				t.Errorf("a bot that has caught up is given %v", d)
			}
		}
	}()
	res, err = Play(Config{Seed: 7, Players: players, Challenger: 0, ChallengerStandsUp: true, HandCap: 60, Context: t.Context(),
		Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
		OnHand:  func(h HandRecord) { hands = append(hands, h) },
		Again: func(e int) (Repeater, error) {
			repeats++
			b, err := m.StartSeat(true, nil, nil, repeatLimits)
			if err != nil {
				return nil, err
			}
			bots[e] = b
			return timed{Name(b, fmt.Sprintf("%064d", e)), &timeouts, again, short}, nil
		}})
	return res, hands, repeats, err
}

// timed notes the deadline a bot started again is given once it has caught
// up.
type timed struct {
	Named
	got   *[]time.Duration
	act   func() // before each decision, nil for nothing
	short func() // after each Spare that is false, nil for nothing
}

func (b timed) Spare() bool {
	spare := b.Named.Spare()
	if !spare && b.short != nil {
		b.short()
	}
	return spare
}

func (b timed) Act(s sdk.State) sdk.Action {
	if b.act != nil {
		b.act()
	}
	return b.Named.Act(s)
}

func (b timed) SetDecisionTimeout(d time.Duration) {
	*b.got = append(*b.got, d)
	b.Named.SetDecisionTimeout(d)
}

type folder struct{}

func (folder) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }

func sameHands(t *testing.T, a, b []HandRecord) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%d hands, %d", len(a), len(b))
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			t.Fatalf("hand %d differs", i+1)
		}
	}
}

// A bot that stops for good reason of its own stops again: it is at fault
// as if it had been asked once, and a stand-in plays on.
func TestABotThatStopsAgainIsAtFault(t *testing.T) {
	noPauses(t)
	m := counting(t, 20000) // more than a seat holds
	res, _, repeats, err := playAgain(t, m, nil, nil, nil)
	if err != nil || res.Stopped != "cap" {
		t.Fatalf("stopped %q, %v", res.Stopped, err)
	}
	if repeats == 0 || len(res.Entries) != 6+repeats {
		t.Fatalf("%d repeats, %d entries", repeats, len(res.Entries))
	}
	for i, e := range res.Entries[:6] {
		if e.Fault != nil && (e.Fault.Kind != arena.FaultTrap || e.Fault.Decision != 20) {
			t.Errorf("entry %d: %v", i, e.Fault)
		}
	}
}

// A bot this computer refused memory that its limit allows is not at
// fault: started again with the memory there, it plays on, and the table
// is the one it would have been.
func TestABotRefusedMemoryPlaysOn(t *testing.T) {
	noPauses(t)
	m := counting(t, 200)
	clean, want, repeats, err := playAgain(t, m, nil, nil, nil)
	if err != nil || repeats != 0 {
		t.Fatalf("clean: %d repeats, %v", repeats, err)
	}
	// Its first start is given less memory than a seat's: it is refused at
	// decision 20, as a computer short of it would.
	res, got, repeats, err := playAgain(t, m, func() *arena.Bot {
		b, err := SeatWithin(m.prog, nil, 64<<16)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}, nil, nil)
	if err != nil || repeats != 1 || res.Stopped != "cap" || len(res.Entries) != 6 || res.Entries[2].Fault != nil {
		t.Fatalf("%d repeats, %d entries, %v, %v", repeats, len(res.Entries), res.Entries[2].Fault, err)
	}
	sameHands(t, want, got)
	if a, b := clean.Entries[2], res.Entries[2]; a.Net != b.Net || a.To != b.To {
		t.Errorf("entry %+v, want %+v", b, a)
	}
}

// A bot that plays differently once started again, in a move or only in
// its fuel, is blamed for nothing, though it stops at the same decision,
// and the table ends.
func TestABotThatPlaysApartIsNotBlamed(t *testing.T) {
	noPauses(t)
	early, last := "(i32.lt_u (global.get $n) (i32.const 10))", "(i32.eq (global.get $n) (i32.const 20))"
	for name, c := range map[string]struct {
		when, was, what string
		starts          int
	}{
		"fuel":             {early, "", "(drop (i32.const 1))", maxStarts},
		"move":             {early, "(global.set $f (i32.const 0))", "(global.set $f (i32.const 1))", maxStarts},
		"fuel as it stops": {last, "", "(drop (i32.const 1))", TableTries}, // the free one, and what the first play leaves
	} {
		m, other := countingBut(t, 20000, c.when, c.was), countingBut(t, 20000, c.when, c.what)
		bots := make([]sdk.Bot, 6)
		for i := range bots {
			b, err := settled(t, m)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			bots[i] = b
		}
		seat, repeats := 0, 0
		res, err := Play(Config{Seed: 7, Players: bots, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again: func(e int) (Repeater, error) {
				seat, repeats = e, repeats+1
				return other.StartSeat(true, nil, nil, repeatLimits)
			}})
		var u *Undecided
		if !errors.As(err, &u) || u.Why != playsApart || u.Entry != seat || u.Fault.Decision != 20 || repeats != c.starts {
			t.Fatalf("%s: %v (entry %d, %d repeats)", name, err, seat, repeats)
		}
		if res.Stopped != "error" || res.Entries[seat].Fault != nil {
			t.Errorf("%s: stopped %q, fault %v", name, res.Stopped, res.Entries[seat].Fault)
		}
	}
}

// Two stops are one by what stopped the bot, not by the name it goes by:
// near the memory limit two different crashes are both FaultMemory.
func TestSameStop(t *testing.T) {
	fault := func(kind, cause arena.FaultKind, code, decision int) *arena.Fault {
		return &arena.Fault{Kind: kind, Decision: decision, Hand: 1, Cause: arena.Cause{Kind: cause, Code: code}}
	}
	a := arena.Answer{Fuel: 9}
	first := fault(arena.FaultMemory, arena.FaultExit, 2, 7)
	for _, c := range []struct {
		name string
		f    *arena.Fault
		a    arena.Answer
		want bool
	}{
		{"the same", fault(arena.FaultMemory, arena.FaultExit, 2, 7), a, true},
		{"holding less", fault(arena.FaultExit, arena.FaultExit, 2, 7), a, true},
		{"another code", fault(arena.FaultMemory, arena.FaultExit, 3, 7), a, false},
		{"a trap", fault(arena.FaultMemory, arena.FaultTrap, 2, 7), a, false},
		{"another decision", fault(arena.FaultMemory, arena.FaultExit, 2, 8), a, false},
		{"other fuel", fault(arena.FaultMemory, arena.FaultExit, 2, 7), arena.Answer{Fuel: 8}, false},
		{"none", nil, a, false},
	} {
		if (stop{first, a}).same(stop{c.f, c.a}) != c.want {
			t.Errorf("%s: not %v", c.name, c.want)
		}
	}
}

// The cause of a stop is what wasmtime saw, a code for each kind of trap.
func TestAStopsCause(t *testing.T) {
	seen := map[arena.Cause]string{}
	for _, what := range []string{"(unreachable)", "(drop (i32.div_u (i32.const 1) (i32.const 0)))", "(drop (i32.load (i32.const -8)))"} {
		b, err := countingBut(t, 1, "(i32.const 1)", what).StartSeat(true, nil, nil, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		b.Act(sdk.State{Seats: make([]sdk.SeatState, 6), Legal: sdk.Legal{Fold: true}})
		f := b.Fault()
		if f == nil || f.Cause.Kind != arena.FaultTrap || f.Cause.Code < 0 || seen[f.Cause] != "" {
			t.Errorf("%s: %+v, seen for %q", what, f, seen[f.Cause])
			continue
		}
		seen[f.Cause] = what
	}
}

// failing is a bot that has fault f, if any, from its decision 5.
type failing struct {
	Named
	n *int
	f *arena.Fault
}

func (b failing) Act(s sdk.State) sdk.Action { *b.n++; return b.Named.Act(s) }

func (b failing) Fault() *arena.Fault {
	if *b.n < 5 {
		return nil
	}
	return b.f
}

// What a stop, and then the bot started again, come to: whether the bot is
// at fault, or why nobody is.
func TestWhoseFaultAStopIs(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	of := func(k arena.FaultKind) *arena.Fault {
		return &arena.Fault{Kind: k, Decision: 5, Cause: arena.Cause{Kind: k}}
	}
	trap, exit, host, lost, crash, late := of(arena.FaultTrap), of(arena.FaultExit), of(arena.FaultHost), of(arena.FaultLost), of(arena.FaultCrash), of(arena.FaultDeadline)
	stalled := of(arena.FaultDeadline)
	stalled.Stalled = true
	segv, abort := of(arena.FaultCrash), of(arena.FaultCrash)
	segv.Cause.Code, abort.Cause.Code = 11, 6
	const all = TableTries // the free one, and what the first play leaves
	for _, c := range []struct {
		name   string
		stops  []*arena.Fault // of each start; the last of any more
		starts int            // again
		fault  arena.FaultKind
		why    string
	}{
		{"a trap, twice", []*arena.Fault{trap, trap}, 1, arena.FaultTrap, ""},
		{"a trap, once", []*arena.Fault{trap, nil}, 1, "", ""},
		{"a trap, then an exit each time", []*arena.Fault{trap, exit}, all, "", playsApart},
		{"botpoker's own, twice", []*arena.Fault{host, host}, 1, "", hostFailed},
		{"a timeout", []*arena.Fault{late}, 0, arena.FaultDeadline, ""},
		{"a trap, then a timeout", []*arena.Fault{trap, late}, 1, arena.FaultDeadline, ""},
		{"a timeout as botpoker stood still, once", []*arena.Fault{stalled, nil}, 1, "", ""},
		{"and then an ordinary one", []*arena.Fault{stalled, late}, 1, arena.FaultDeadline, ""},
		{"and each time", []*arena.Fault{stalled}, TableTries - 1, "", stoodStill},
		{"its process stopped each time", []*arena.Fault{lost}, TableTries - 1, "", wasLost},
		{"its process crashed, twice", []*arena.Fault{crash, crash}, 1, arena.FaultCrash, ""},
		{"its process crashed, then in another way, once", []*arena.Fault{segv, abort, nil}, 2, "", ""},
		{"its process crashed, then in another way, twice", []*arena.Fault{segv, abort, abort}, 2, arena.FaultCrash, ""},
		{"its process crashed in another way each time", []*arena.Fault{segv, abort, segv, abort, segv}, all, "", playsApart},
		{"its process crashed, was stopped, then crashed so again", []*arena.Fault{segv, lost, segv}, 2, arena.FaultCrash, ""},
		{"botpoker's own, then a trap twice", []*arena.Fault{host, trap, trap}, 2, arena.FaultTrap, ""},
		{"its process stopped, then a trap twice", []*arena.Fault{lost, trap, trap}, 2, arena.FaultTrap, ""},
	} {
		n := 0
		start := func() failing {
			b, err := m.StartSeat(true, nil, nil, arena.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close() })
			f := c.stops[min(n, len(c.stops)-1)]
			n++
			return failing{Name(b, ""), new(int), f}
		}
		res, err := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, start(), folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return start(), nil }})
		var u *Undecided
		why := ""
		if errors.As(err, &u) {
			why = u.Why
		} else if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var fault arena.FaultKind
		if f := res.Entries[2].Fault; f != nil {
			fault = f.Kind
		}
		if n-1 != c.starts || why != c.why || fault != c.fault || (len(res.Entries) == 7) != (c.fault != "") {
			t.Errorf("%s: %d starts again, fault %q, %q, %d entries", c.name, n-1, fault, why, len(res.Entries))
		}
	}
}

// A bot that runs out of time is at fault without being asked again, but not
// once its files have changed: then its table is given up.
func TestATimeoutWithChangedFilesIsNotTheBots(t *testing.T) {
	noPauses(t)
	for _, what := range []string{"", "its data file \"f\" has changed"} {
		b, err := counting(t, 1).StartSeat(true, nil, nil, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		res, err := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, failing{Name(b, ""), new(int), &arena.Fault{Kind: arena.FaultDeadline, Decision: 5}}, folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { t.Error("asked again"); return nil, errors.New("asked again") },
			Changed: func(e int) string {
				if e != 2 {
					t.Errorf("entry %d", e)
				}
				return what
			}})
		var u *Undecided
		if gaveUp := errors.As(err, &u); gaveUp != (what != "") || gaveUp && (u.Why != what || u.Entry != 2) || !gaveUp && err != nil {
			t.Errorf("changed %q: %v", what, err)
		}
		if f := res.Entries[2].Fault; (f == nil) != (what != "") {
			t.Errorf("changed %q: fault %v", what, f)
		}
	}
}

// A table has three tries, and each bot one start again that is free.
func TestTries(t *testing.T) {
	type ask struct {
		e   int
		own bool
		ok  bool
	}
	for name, asks := range map[string][]ask{
		"stopped from outside":       {{0, false, true}, {0, false, true}, {0, false, false}, {1, false, false}},
		"one bot's own":              {{2, true, true}, {2, true, true}, {2, true, true}, {2, true, false}},
		"each bot's first is free":   {{0, true, true}, {1, true, true}, {2, true, true}, {3, true, true}, {4, true, true}, {5, true, true}, {0, true, true}, {1, true, true}, {2, true, false}},
		"free with no tries left":    {{0, false, true}, {1, false, true}, {2, false, false}, {2, true, true}, {2, true, false}},
		"from outside, then its own": {{0, false, true}, {0, true, true}, {0, true, true}, {0, true, false}},
	} {
		var tries Tries
		for i, a := range asks {
			if err := tries.restart(a.e, a.own); (err == nil) != a.ok || err != nil && !errors.Is(err, ErrNoTries) {
				t.Errorf("%s: start %d: %v", name, i+1, err)
			}
		}
	}
}

// scripted is a bot that stops as told: at each start's load, or at its
// decision, where 5 is the one its table first waits at. It counts the calls
// given a time limit that no earlier start had been given.
type scripted struct {
	Named
	f *arena.Fault // nil to play on
	d *int
}

func (b scripted) Act(s sdk.State) sdk.Action { *b.d++; return b.Named.Act(s) }

func (b scripted) Fault() *arena.Fault {
	if b.f == nil || *b.d < b.f.Decision {
		return nil
	}
	return b.f
}

// Which starts again are asked for, at load and in play together, and what
// is asked of each: the count is one, and a start that reached no new call
// isn't counted.
func TestWhatATableIsCounted(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	at := func(k arena.FaultKind, d int) *arena.Fault {
		return &arena.Fault{Kind: k, Decision: d, Cause: arena.Cause{Kind: k}}
	}
	trap, lost := at(arena.FaultTrap, 5), at(arena.FaultLost, 5)
	unasked, early := at(arena.FaultLost, 5), at(arena.FaultLost, 3)
	unasked.Unasked = true
	loadTrap, loadLost, loadUnasked := at(arena.FaultTrap, 0), at(arena.FaultLost, 0), at(arena.FaultLost, 0)
	loadUnasked.Unasked = true
	notReady := at(arena.FaultHost, 0)
	notReady.Unasked = true
	type stops = []*arena.Fault
	const own, other = "own ", "other "
	for _, c := range []struct {
		name   string
		stops  stops  // of each start; the last of any more
		asked  string // what Restart was asked
		starts int    // again, asked or not
		ended  bool   // the table is given up
	}{
		{"never stopped", stops{nil}, "", 0, false},
		{"lost at load, then in play", stops{loadLost, lost, nil}, other + other, 2, false},
		{"lost at load, then twice in play", stops{loadLost, lost, lost, nil}, other + other + other, 2, true},
		{"lost twice at load, then in play", stops{loadLost, loadLost, lost, nil}, other + other + other, 2, true},
		{"lost at each load", stops{loadLost}, other + other + other, 2, true},
		{"trapped at load, then in play", stops{loadTrap, trap, nil}, own + own, 2, false},
		{"trapped at load, then in play, with none left", stops{loadTrap, trap, lost, lost}, own + own + own + own, 3, true},
		{"lost before it was asked", stops{unasked, nil}, "", 1, false},
		{"lost before it was asked, then trapped", stops{unasked, trap, nil}, own, 2, false},
		{"lost before it was asked, again and again", stops{unasked}, "", maxStarts, true},
		{"lost before it loaded", stops{loadUnasked, nil}, "", 1, false},
		{"lost before it loaded, again and again", stops{loadUnasked}, "", maxStarts, true},
		{"failed before it loaded", stops{notReady, nil}, "", 1, false},
		{"lost each time", stops{lost}, other + other + other, 2, true},
		{"lost, then trapped", stops{lost, trap, trap}, other + own, 2, false},
		{"lost as it repeated", stops{lost, early, nil}, other, 2, false},
		{"lost as it repeated, then where it waited", stops{lost, early, lost, nil}, other + other, 3, false},
		{"lost before it was asked again", stops{lost, unasked, nil}, other, 2, false},
		{"lost each time it repeated", stops{lost, early}, other, maxStarts, true},
	} {
		n, asked := 0, ""
		var count Tries
		tries := &Tries{Count: func(e int, own bool) error {
			if e != 2 {
				t.Errorf("%s: asked for entry %d", c.name, e)
			}
			asked += map[bool]string{true: "own ", false: "other "}[own]
			return count.restart(e, own)
		}}
		start := func(bool) (scripted, error) {
			b, err := m.StartSeat(true, nil, nil, arena.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close() })
			f := c.stops[min(n, len(c.stops)-1)]
			n++
			return scripted{Name(b, ""), f, new(int)}, nil
		}
		p, err := Settle(t.Context(), tries, 2, start)
		if err == nil {
			_, err = Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, p, folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
				Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
				Again:   func(int) (Repeater, error) { return start(true) },
				Tries:   tries})
		}
		if ended := errors.As(err, new(*Undecided)); asked != c.asked || n-1 != c.starts || ended != c.ended || err != nil && !ended {
			t.Errorf("%s: asked %q, %d starts again, %v", c.name, asked, n-1, err)
		}
	}
}

// A table ends once it has started bots again uncounted too often, at however
// many stops, in play and as they load.
func TestUncountedStartsEnd(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	n := 0
	bot := func(f *arena.Fault) scripted {
		b, err := m.StartSeat(true, nil, nil, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		n++
		return scripted{Name(b, ""), f, new(int)}
	}
	for _, atLoads := range []int{0, 2, maxUncounted} { // starts again, two for each bot
		n = 0
		tries := &Tries{Count: func(int, bool) error { t.Error("asked"); return nil }}
		players := []sdk.Bot{folder{}, folder{}, folder{}, folder{}, folder{}, folder{}}
		for e := range atLoads / 2 {
			left := 2
			b, err := Settle(t.Context(), tries, e, func(bool) (scripted, error) {
				if left--; left < 0 {
					return bot(nil), nil
				}
				return bot(&arena.Fault{Kind: arena.FaultLost, Unasked: true}), nil
			})
			if err != nil || b.Fault() != nil {
				t.Fatalf("%d at loads: %v, %v", atLoads, b.Fault(), err)
			}
			players[e] = b
		}
		decision := 4
		stops := func() scripted { // each start gets one decision further
			decision++
			return bot(&arena.Fault{Kind: arena.FaultLost, Decision: decision, Unasked: true})
		}
		players[4] = stops()
		_, err := Play(Config{Seed: 7, Players: players, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return stops(), nil },
			Tries:   tries})
		first := 1 + atLoads/2 // of each bot that stopped
		if u := (*Undecided)(nil); !errors.As(err, &u) || u.Why != tooOften || n-first != maxUncounted {
			t.Errorf("%d at loads: %d starts again, %v", atLoads, n-first, err)
		}
	}
}

// Whatever Restart answers: an error of its own ends the table and is kept,
// and one that never refuses doesn't keep a table going.
func TestRestartsAnswer(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	disk := errors.New("the disk is full")
	for _, c := range []struct {
		answer func(n int) error
		starts int
		text   string
	}{
		{func(int) error { return disk }, 0, "it stopped, but the disk is full, so it isn't blamed"},
		{func(n int) error {
			if n < 2 {
				return nil
			}
			return disk
		}, 1, "it stopped, but " + wasLost + ", and the disk is full, so it isn't blamed"},
		{func(int) error { return nil }, maxStarts, "it stopped, but " + wasLost + ", so it isn't blamed"},
	} {
		n, asked := -1, 0
		start := func() scripted {
			b, err := m.StartSeat(true, nil, nil, arena.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close() })
			n++
			return scripted{Name(b, ""), &arena.Fault{Kind: arena.FaultLost, Decision: 5}, new(int)}
		}
		_, err := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, start(), folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return start(), nil },
			Tries:   &Tries{Count: func(int, bool) error { asked++; return c.answer(asked) }}})
		if err == nil || err.Error() != c.text || n != c.starts || errors.Is(err, disk) != (c.starts < maxStarts) {
			t.Errorf("%d starts again, %v; want %d, %s", n, err, c.starts, c.text)
		}
	}
}

// No try is used for a bot that isn't started: its files changed, or the run
// was stopped as it waited.
func TestNoTryWithoutAStart(t *testing.T) {
	m := counting(t, 1)
	for _, how := range []string{"changed", "stopped"} {
		b, err := m.StartSeat(true, nil, nil, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		old := pauses
		pauses = []time.Duration{0}
		if how == "stopped" {
			pauses = []time.Duration{time.Minute}
			time.AfterFunc(50*time.Millisecond, cancel)
		}
		cfg := Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, scripted{Name(b, ""), &arena.Fault{Kind: arena.FaultLost, Decision: 5}, new(int)}, folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: ctx,
			Again: func(int) (Repeater, error) { t.Errorf("%s: started again", how); return nil, errors.New("started") },
			Tries: &Tries{Count: func(int, bool) error { t.Errorf("%s: a try is used", how); return nil }}}
		if how == "changed" {
			cfg.Changed = func(int) string { return "its file is gone" }
		}
		res, err := Play(cfg)
		pauses = old
		if want := map[string]string{"changed": "error", "stopped": "stop"}[how]; res.Stopped != want || (err != nil) != (how == "changed") {
			t.Errorf("%s: %q, %v", how, res.Stopped, err)
		}
	}
}
