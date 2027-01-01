package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

const savedHands = 60

func savedTable() tablelog.Table {
	t := tablelog.Table{Table: 3, Seed: 7, Hands: savedHands, PlayFormat: 1}
	for i := range 6 {
		t.Chairs = append(t.Chairs, tablelog.Chair{Fingerprint: fmt.Sprintf("%064d", i+1), Memory: 1 << 30})
	}
	return t
}

// saved is a table with a log, played as a run plays it: its bots loaded,
// a stand-in for one that fails to, and then its hands.
type saved struct {
	mods []*Module       // by chair
	kept []tablelog.Line // what is saved
	lost error           // why nothing more is
	// Each may be nil.
	twist func(chair, start int, b Named) Repeater // what sits for start start (from 0) of chair's bot
	stop  func(played int) bool
	seed  uint64 // another than the log's
	ctx   context.Context
	bare  bool             // without a log
	then  func(played int) // after each hand

	starts int // bots started again
	hands  []HandRecord
	log    *tablelog.Log
	handed [6][]*handed // by chair, of each start
}

// handed is what a bot was handed at each of its decisions, byte for byte:
// the seeing bots write it out.
type handed [][]byte

func (h *handed) Write(b []byte) (int, error) {
	*h = append(*h, bytes.Clone(b))
	return len(b), nil
}

// sameHanded checks that every start of every chair's bot was handed what want, by
// chair, was, in the same order, and that the last one was handed all of it.
// One that stopped may be short of the decision it stopped at: a replay
// doesn't ask that again.
func (s *saved) sameHanded(t *testing.T, name string, want []handed) {
	t.Helper()
	for chair, starts := range s.handed {
		for i, h := range starts {
			for d, b := range *h {
				if d >= len(want[chair]) || !bytes.Equal(b, want[chair][d]) {
					t.Fatalf("%s: chair %d, start %d, is handed something else at decision %d", name, chair, i, d+1)
				}
			}
		}
		all := len(want[chair])
		if chair == 0 || chair == 5 {
			all--
		}
		if len(starts) > 0 && len(*starts[len(starts)-1]) < all {
			t.Fatalf("%s: chair %d is handed %d decisions of %d", name, chair, len(*starts[len(starts)-1]), all)
		}
	}
}

// what is all that a table comes to.
type what struct {
	stopped string
	hands   []HandRecord
	entries []string
}

func (s *saved) play(t *testing.T) (what, error) {
	t.Helper()
	table := savedTable()
	if !s.bare {
		log, err := tablelog.Open(table, s.kept, func(l tablelog.Line, _ bool) error {
			if s.lost == nil {
				s.kept = append(s.kept, l)
			}
			return s.lost
		})
		if err != nil {
			return what{}, err
		}
		s.log = log
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = t.Context()
	}
	tries := &Tries{Log: s.log}
	var all []*arena.Bot
	defer func() {
		for _, b := range all {
			b.Close()
		}
	}()
	nth := make([]int, 6)
	start := func(i int, again bool) (Repeater, error) {
		lim := arena.Limits{}
		if again {
			lim = repeatLimits
			s.starts++
		}
		h := new(handed)
		b, err := s.mods[i].StartSeat(true, h, nil, lim)
		if err != nil {
			return nil, err
		}
		all = append(all, b)
		s.handed[i] = append(s.handed[i], h)
		nth[i]++
		n := Name(b, table.Chairs[i].Fingerprint)
		var r Repeater = n
		if s.twist != nil {
			if w := s.twist(i, nth[i]-1, n); w != nil {
				r = w
			}
		}
		return r, nil
	}
	players := make([]sdk.Bot, 6)
	for i := range players {
		if s.log != nil {
			_, failed, err := s.log.Load(i)
			if err != nil {
				return what{}, err
			}
			if failed != nil {
				players[i] = &ghost{folder{}, &arena.Fault{Kind: arena.FaultKind(failed.Kind), Detail: failed.Text}}
				continue
			}
		}
		b, err := Settle(ctx, tries, i, func(again bool) (Repeater, error) { return start(i, again) })
		if err != nil {
			return what{}, err
		}
		players[i] = b
	}
	seed := table.Seed
	if s.seed != 0 {
		seed = s.seed
	}
	res, err := Play(Config{Seed: seed, Players: players, Challenger: 0, ChallengerStandsUp: true, HandCap: table.Hands, Context: ctx, Stop: s.stop,
		Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
		OnHand: func(h HandRecord) {
			s.hands = append(s.hands, h)
			if s.then != nil {
				s.then(h.Hand)
			}
		},
		Again: func(e int) (Repeater, error) { return start(e, true) },
		Tries: tries})
	w := what{stopped: res.Stopped, hands: s.hands}
	for _, e := range res.Entries {
		f := "plays"
		if e.Fault != nil {
			f = e.Fault.String()
		}
		w.entries = append(w.entries, fmt.Sprint(e.Chair, e.Challenger, e.From, e.To, e.Stack, e.Bought, e.Rebuys, e.Off, e.Net, f))
	}
	return w, err
}

// savedBots are six bots that never come near a time limit. Three stop for good:
// one as it loads, one at its decision 25 and one at 40.
func savedBots(t *testing.T) []*Module {
	good := seeing(t, 0)
	return []*Module{seeing(t, 25), good, good, noLoad(t), good, seeing(t, 40)}
}

// seeing is a bot that writes out what it is handed, and chooses its moves
// by all of it, of what it was handed before and of what it draws; so does its
// fuel. It traps at its decision stop, never if that is 0.
func seeing(t *testing.T, stop int) *Module {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module
		(import "bot" "rand" (func $rand (param i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(memory (export "memory") 4) (global $n (mut i32) (i32.const 0)) (global $h (mut i32) (i32.const 0))
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_state_layout") (result i32) (i32.const ` + fmt.Sprint(abi.StateLayout) + `))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param $len i32) (result i64) (local $i i32)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(i32.store (i32.const 200000) (i32.const 0)) (i32.store (i32.const 200004) (local.get $len))
			(drop (call $write (i32.const 1) (i32.const 200000) (i32.const 1) (i32.const 200008)))
			(if (i32.eq (global.get $n) (i32.const ` + fmt.Sprint(stop) + `)) (then unreachable))
			(drop (call $rand (i32.const 200016) (i32.const 1)))
			(global.set $h (i32.xor (global.get $h) (i32.load (i32.const 200016))))
			(loop $l
				(global.set $h (i32.mul (i32.xor (global.get $h) (i32.load8_u (local.get $i))) (i32.const 16777619)))
				(br_if $l (i32.lt_u (local.tee $i (i32.add (local.get $i) (i32.const 1))) (local.get $len))))
			(local.set $i (i32.const 0))
			(loop $l
				(br_if $l (i32.lt_u (local.tee $i (i32.add (local.get $i) (i32.const 1))) (i32.shr_u (global.get $h) (i32.const 20)))))
			;; a call, or a fold one time in four
			(select (i64.const 0) (i64.const 0x200000000) (i32.eqz (i32.and (i32.shr_u (global.get $h) (i32.const 8)) (i32.const 3))))))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	return &Module{prog: p}
}

// noLoad is a bot that traps as it loads.
func noLoad(t *testing.T) *Module {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2)
		(func (export "_initialize") unreachable)
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	return &Module{prog: p}
}

// without is what a log's lines say, but those that say how often it was played.
func without(ls []tablelog.Line) []string {
	var out []string
	for _, l := range ls {
		if !strings.HasPrefix(l.Text, "try") && !strings.HasPrefix(l.Text, "stopped") && !strings.HasPrefix(l.Text, "judged") {
			out = append(out, l.Text)
		}
	}
	return out
}

func whole(t *testing.T, mods []*Module) (what, []tablelog.Line) {
	t.Helper()
	w, ls, _ := wholeHanded(t, mods)
	return w, ls
}

// wholeHanded also returns what each chair's bot was handed.
func wholeHanded(t *testing.T, mods []*Module) (what, []tablelog.Line, []handed) {
	t.Helper()
	s := &saved{mods: mods}
	w, err := s.play(t)
	if err != nil || w.stopped != "cap" || len(w.hands) != savedHands {
		t.Fatalf("uncut: %s after %d hands, %v", w.stopped, len(w.hands), err)
	}
	all := make([]handed, len(mods))
	for i, starts := range s.handed {
		all[i] = *starts[len(starts)-1]
	}
	return w, s.kept, all
}

// A table cut off after any line of its log
// comes out as one that wasn't: every hand, result and fault, and what is
// saved. It also plays as a table without a log does.
func TestATableCutAnywhere(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	noPauses(t)
	mods := savedBots(t)
	want, ls, all := wholeHanded(t, mods)
	var faults, hands int
	for _, l := range ls {
		if strings.HasPrefix(l.Text, "fault ") {
			faults++
		} else if strings.HasPrefix(l.Text, "hand ") {
			hands++
		}
	}
	if faults != 3 || hands != savedHands || len(want.entries) != 9 {
		t.Fatalf("the table proves little: %d faults, %d hands, %v", faults, hands, want.entries)
	}
	bare := &saved{mods: mods, bare: true}
	if got, err := bare.play(t); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("without a log the table differs: %v, %v", got.entries, err)
	}
	bare.sameHanded(t, "without a log", all)
	for n := 0; n <= len(ls); n++ {
		s := &saved{mods: mods, kept: slices.Clone(ls[:n])}
		got, err := s.play(t)
		if err != nil {
			t.Fatalf("cut after line %d: %v", n, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("cut after line %d: the table differs: %v, want %v", n, got.entries, want.entries)
		}
		if !slices.Equal(without(s.kept), without(ls)) {
			t.Fatalf("cut after line %d: another log is saved", n)
		}
		s.sameHanded(t, fmt.Sprintf("cut after line %d", n), all)
		// The one start that is free isn't free again.
		judged := n > 0 && strings.HasPrefix(ls[n-1].Text, "judged ")
		if tries := s.log.Tries(); tries != 1+btoi(n > 0 && n < len(ls))+btoi(judged) {
			t.Errorf("cut after line %d of %d: %d tries used", n, len(ls), tries)
		}
	}
}

// The same for a table whose bot stops in its last hand, cut anywhere from
// the hand before.
func TestATableCutInItsLastHand(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	_, _, all := wholeHanded(t, mods)
	chair, at := 0, 0 // whose first decision in the last hand, and which
	for _, i := range []int{1, 2, 4} {
		for d, b := range all[i] {
			if s, _, err := abi.DecodeState(b); err != nil {
				t.Fatal(err)
			} else if s.Hand == savedHands && at == 0 {
				chair, at = i, d+1
			}
		}
	}
	mods[chair] = seeing(t, at)
	want, ls := whole(t, mods)
	if l := ls[len(ls)-2].Text; at == 0 || !strings.HasPrefix(l, fmt.Sprintf("fault %d %d ", savedHands, chair)) {
		t.Fatalf("the last line but one is %q", l)
	}
	for n := len(ls) - 4; n <= len(ls); n++ {
		s := &saved{mods: mods, kept: slices.Clone(ls[:n])}
		got, err := s.play(t)
		if err != nil || !reflect.DeepEqual(got, want) || !slices.Equal(without(s.kept), without(ls)) {
			t.Errorf("cut after line %d of %d (%v): %v, %v", n, len(ls), ls[n-1], got.entries, err)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A bot started again hands after others have stopped for good is handed what
// it was before, in a replay and after it.
func TestABotStartedAgainIsHandedTheSame(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	want, ls, all := wholeHanded(t, mods)
	const at = 100 // chair 2's bot stops there
	first, _, err := abi.DecodeState(all[2][at-1])
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range want.entries[6:] { // the stand-ins, each from the hand after a fault
		var chair, from int
		var challenger bool
		if fmt.Sscan(e, &chair, &challenger, &from); from+2 > first.Hand {
			t.Fatalf("hand %d is too soon after the fault before %q", first.Hand, e)
		}
	}
	for name, n := range map[string]int{"in a replay": len(ls), "in new hands": 0} {
		s := &saved{mods: mods, kept: slices.Clone(ls[:n]), twist: func(chair, start int, b Named) Repeater {
			if chair != 2 || start > 0 {
				return nil
			}
			return fails{b, fault(arena.FaultLost, at), new(int), nil, new(time.Duration)}
		}}
		got, err := s.play(t)
		if err != nil || !reflect.DeepEqual(got, want) || len(s.handed[2]) != 2 {
			t.Errorf("%s: %v, %d starts", name, err, len(s.handed[2]))
		}
		s.sameHanded(t, name, all)
	}
}

// A hand that can't be saved isn't reported, and the table ends; nor is a
// table over whose last hands can't be.
// A stop that couldn't be saved is not the bot's, and is told with why.
func TestAStopThatCannotBeSaved(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	for _, d := range []int{0, 30} { // as it loads, and at a decision
		f := fault(arena.FaultDeadline, d)
		s := &saved{mods: mods}
		s.twist = func(chair, _ int, b Named) Repeater {
			if chair != 2 {
				return nil
			}
			if d == 0 {
				s.lost = os.ErrClosed
			}
			return fails{b, f, new(int), func(n int, _ time.Duration) {
				if n == d {
					s.lost = os.ErrClosed
				}
			}, new(time.Duration)}
		}
		w, err := s.play(t)
		var u *Undecided
		if !errors.As(err, &u) || u.Entry != 2 || u.Fault != f || !errors.Is(err, os.ErrClosed) {
			t.Errorf("at decision %d: %v", d, err)
		}
		for _, e := range w.entries {
			if strings.HasPrefix(e, "2 ") && !strings.HasSuffix(e, "plays") {
				t.Errorf("at decision %d: %s", d, e)
			}
		}
	}
}

func TestATableThatCannotBeSaved(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	for _, k := range []int{30, savedHands - 1} {
		s := &saved{mods: mods}
		s.then = func(played int) {
			if played == k {
				s.lost = os.ErrClosed
			}
		}
		if w, err := s.play(t); !errors.Is(err, os.ErrClosed) || w.stopped != "error" || len(w.hands) != k {
			t.Errorf("closed after hand %d: %s after %d hands, %v", k, w.stopped, len(w.hands), err)
		}
	}
}

// Stopped between hands, a table keeps its try, however often.
func TestATableStoppedOften(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	want, ls := whole(t, mods)
	var kept []tablelog.Line
	for k := 5; ; k += 5 {
		s := &saved{mods: mods, kept: kept, stop: func(played int) bool { return played == k }}
		got, err := s.play(t)
		kept = s.kept
		if err != nil {
			t.Fatal(k, err)
		}
		if k == savedHands {
			if !reflect.DeepEqual(got, want) || !slices.Equal(without(kept), without(ls)) || s.log.Tries() != 1 {
				t.Errorf("the table differs, or %d tries are used", s.log.Tries())
			}
			return
		}
		if got.stopped != "stop" || len(got.hands) != k || s.log.Tries() != 0 {
			t.Fatalf("stopped at %d: %s after %d hands, %d tries", k, got.stopped, len(got.hands), s.log.Tries())
		}
	}
}

// other is a bot that at decision d does something else than it did.
type other struct {
	Named
	d, n   *int
	action func(sdk.State, sdk.Action) sdk.Action
	answer func(*arena.Answer)
}

func (o other) Act(s sdk.State) sdk.Action {
	*o.n++
	a := o.Named.Act(s)
	if *o.n == *o.d && o.action != nil {
		a = o.action(s, a)
	}
	return a
}

func (o other) Answered() arena.Answer {
	a := o.Named.Answered()
	if *o.n == *o.d && o.answer != nil {
		o.answer(&a)
	}
	return a
}

// rewrite changes a log's line n and makes every checksum match.
func rewrite(ls []tablelog.Line, n int, f func(string) string) []tablelog.Line {
	head, _ := json.Marshal(savedTable())
	sum := func(prev, text string) string {
		b := sha256.Sum256([]byte(prev + " " + text))
		return hex.EncodeToString(b[:8])
	}
	out, prev := slices.Clone(ls), sum("", string(head))
	for i := range out {
		if i == n {
			out[i].Text = f(out[i].Text)
		}
		prev = sum(prev, out[i].Text)
		out[i].Sum = prev
	}
	return out
}

// A table that does one thing otherwise than its log says is refused, and
// never plays on: not one new hand is saved.
func TestATableThatDiffersIsRefused(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	_, ls := whole(t, mods)
	faults, last := []int{}, 0 // the lines of the faults in play, and of hand 45
	for i, l := range ls {
		if strings.HasPrefix(l.Text, "fault ") && !strings.HasPrefix(l.Text, "fault 0 ") {
			faults = append(faults, i)
		}
		if strings.HasPrefix(l.Text, "hand 45 ") {
			last = i
		}
	}
	if !reflect.DeepEqual(rewrite(ls, -1, nil), ls) {
		t.Fatal("the test's checksums are not the log's")
	}
	twist := func(d int, action func(sdk.State, sdk.Action) sdk.Action, answer func(*arena.Answer)) func(int, int, Named) Repeater {
		return func(chair, _ int, b Named) Repeater {
			if chair != 2 {
				return nil
			}
			return other{b, &d, new(int), action, answer}
		}
	}
	later := func(field, by int) func(string) string {
		return func(body string) string {
			p := strings.Fields(body)
			var n int
			fmt.Sscan(p[field], &n)
			p[field] = fmt.Sprint(n + by)
			return strings.Join(p[:5], " ") + body[len(strings.Join(strings.Fields(body)[:5], " ")):]
		}
	}
	trap := seeing(t, 30)
	swap := func(i int, m *Module) []*Module {
		ms := slices.Clone(mods)
		ms[i] = m
		return ms
	}
	for name, c := range map[string]*saved{
		"one unit of fuel":           {twist: twist(30, nil, func(a *arena.Answer) { a.Fuel++ })},
		"one unit of fuel at a load": {twist: twist(0, nil, func(a *arena.Answer) { a.Fuel++ })},
		"an illegal move":            {twist: twist(30, nil, func(a *arena.Answer) { a.Illegal = !a.Illegal })},
		"an error":                   {twist: twist(30, nil, func(a *arena.Answer) { a.Error = !a.Error })},
		"a move": {twist: twist(30, func(s sdk.State, a sdk.Action) sdk.Action {
			if a.Kind == sdk.Fold {
				return s.CheckOrCall()
			}
			return sdk.Action{Kind: sdk.Fold}
		}, nil)},
		"the cards":                      {seed: 8},
		"a bot that didn't stop, stops":  {mods: swap(2, trap)},
		"a bot that loaded, doesn't":     {mods: swap(2, noLoad(t))},
		"a fault one decision later":     {kept: (rewrite(ls[:last+1], faults[0], later(3, 1)))},
		"a fault one decision sooner":    {kept: (rewrite(ls[:last+1], faults[0], later(3, -1)))},
		"a fault in another chair":       {kept: (rewrite(ls[:last+1], faults[0], later(2, 1)))},
		"the last fault, a decision off": {kept: (rewrite(ls[:faults[1]+1], faults[1], later(3, 1)))},
		"a kind of fault": {kept: (rewrite(ls[:last+1], faults[0], func(b string) string {
			return strings.Replace(b, `"trap"`, `"exit"`, 1)
		}))},
	} {
		if c.mods == nil {
			c.mods = mods
		}
		if c.kept == nil {
			c.kept = slices.Clone(ls[:last+1])
		}
		before := len(c.kept)
		_, err := c.play(t)
		if !errors.Is(err, ErrDiffers) || c.log.FailedReplays() != 1 || c.log.Live() {
			t.Errorf("%s: %v, %d failed replays", name, err, c.log.FailedReplays())
		}
		after := c.kept
		if len(after) != before+1 || !strings.HasPrefix(after[len(after)-1].Text, "differed ") {
			t.Errorf("%s: it saved %v", name, after[before:])
		}
	}
	// What decides how the table plays is refused before anything is loaded.
	table := savedTable()
	table.Chairs[4].Memory--
	if _, err := tablelog.Open(table, ls[:last+1], nil); !errors.Is(err, tablelog.ErrDamaged) {
		t.Errorf("another memory limit: %v", err)
	}
}

// fails is a bot that stops with f at f.Decision, 0 being its load.
type fails struct {
	Named
	f    *arena.Fault
	n    *int
	seen func(int, time.Duration) // the deadline of each decision
	lim  *time.Duration
}

func (b fails) Act(s sdk.State) sdk.Action {
	*b.n++
	if b.seen != nil {
		b.seen(*b.n, *b.lim)
	}
	if b.Fault() != nil {
		return s.CheckOrFold()
	}
	return b.Named.Act(s)
}

func (b fails) Fault() *arena.Fault {
	if b.f != nil && *b.n >= b.f.Decision {
		return b.f
	}
	return nil
}

func (b fails) SetDecisionTimeout(d time.Duration) { *b.lim = d; b.Named.SetDecisionTimeout(d) }

func fault(kind arena.FaultKind, d int) *arena.Fault {
	return &arena.Fault{Kind: kind, Decision: d, Hand: 1, Cause: arena.Cause{Kind: kind}}
}

// Trouble of this computer's in a replay blames no bot, uses no try and
// isn't a table that differed: the table goes on, or it can be played again.
func TestTroubleInAReplay(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	want, ls := whole(t, mods)
	last := slices.IndexFunc(ls, func(l tablelog.Line) bool { return strings.HasPrefix(l.Text, "hand 45 ") })
	unread := fault(arena.FaultHost, 30)
	unread.Unread = true
	stalled := fault(arena.FaultDeadline, 30)
	stalled.Stalled = true
	for name, c := range map[string]struct {
		f     *arena.Fault
		times int // how many starts of the bot stop
		why   string
		then  *arena.Fault // of all but the first, if not f
	}{
		"lost once":               {fault(arena.FaultLost, 30), 1, "", nil},
		"lost three times":        {fault(arena.FaultLost, 30), 3, "", nil},
		"lost each time":          {fault(arena.FaultLost, 30), 99, wasLost, nil},
		"trapped once":            {fault(arena.FaultTrap, 30), 1, "", nil},
		"unread each time":        {unread, 99, dataUnread, nil},
		"stood still once":        {stalled, 1, "", nil},
		"slow":                    {fault(arena.FaultDeadline, 30), 1, slowReplay, nil},
		"lost at load once":       {fault(arena.FaultLost, 0), 1, "", nil},
		"lost at load":            {fault(arena.FaultLost, 0), 99, wasLost, nil},
		"slow at load":            {fault(arena.FaultDeadline, 0), 1, slowReplay, nil},
		"host failure at load":    {fault(arena.FaultHost, 0), 99, hostFailed, nil},
		"lost, then slow":         {fault(arena.FaultLost, 30), 99, slowReplay, fault(arena.FaultDeadline, 30)},
		"lost, then slow at load": {fault(arena.FaultLost, 0), 99, slowReplay, fault(arena.FaultDeadline, 0)},
	} {
		s := &saved{mods: mods, kept: slices.Clone(ls[:last+1]), twist: func(chair, start int, b Named) Repeater {
			if chair != 2 || start >= c.times {
				return nil
			}
			f := c.f
			if start > 0 && c.then != nil {
				f = c.then
			}
			return fails{b, f, new(int), nil, new(time.Duration)}
		}}
		got, err := s.play(t)
		if c.why == "" {
			if err != nil || !reflect.DeepEqual(got, want) || s.log.Tries() != 2 || s.starts < c.times {
				t.Errorf("%s: %v, %d tries, %d starts again; %v", name, err, s.log.Tries(), s.starts, got.entries)
			}
			continue
		}
		var u *Undecided
		if !errors.As(err, &u) || u.Why != c.why || s.log.Tries() != 1 || s.log.FailedReplays() != 0 || !slices.Equal(s.kept, ls[:last+1]) {
			t.Errorf("%s: %v, %d tries, %d failed replays", name, err, s.log.Tries(), s.log.FailedReplays())
		}
		s = &saved{mods: mods, kept: s.kept}
		if got, err := s.play(t); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s, then played again: %v", name, err)
		}
	}
}

// A replay starts only so many bots again, over the whole table.
func TestAReplayEnds(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	_, ls := whole(t, mods)
	for name, at := range map[string]func(start int) int{
		"at other decisions":        func(start int) int { return 5 + 5*start },
		"three times at a decision": func(start int) int { return 5 + 5*(start/3) },
	} {
		s := &saved{mods: mods, kept: slices.Clone(ls), twist: func(chair, start int, b Named) Repeater {
			if chair != 2 {
				return nil
			}
			return fails{b, fault(arena.FaultLost, at(start)), new(int), nil, new(time.Duration)}
		}}
		_, err := s.play(t)
		if u := (*Undecided)(nil); !errors.As(err, &u) || s.starts != maxUncounted || s.log.FailedReplays() != 0 {
			t.Errorf("%s: %d starts again, %v", name, s.starts, err)
		}
	}
	old := ReplayTimeout
	defer func() { ReplayTimeout = old }()
	ReplayTimeout = 0
	s := &saved{mods: mods, kept: slices.Clone(ls)}
	if _, err := s.play(t); !errors.Is(err, ErrLongReplay) || s.log.FailedReplays() != 0 {
		t.Errorf("too long: %v", err)
	}
}

// A bot has a minute for each decision of a replay, and its 5 seconds from
// the first new one on, wherever the log ends and if it is started again.
func TestTheTimeoutsOfAReplay(t *testing.T) {
	noPauses(t)
	mods := savedBots(t)
	_, ls := whole(t, mods)
	var decisions int // of chair 2, by the end of hand 45
	count := &saved{mods: mods, stop: func(k int) bool { return k == 45 },
		twist: func(chair, _ int, b Named) Repeater {
			if chair != 2 {
				return nil
			}
			return fails{b, nil, new(int), func(n int, d time.Duration) { decisions = n }, new(time.Duration)}
		}}
	if _, err := count.play(t); err != nil || decisions < 40 {
		t.Fatal(decisions, err)
	}
	last := slices.IndexFunc(ls, func(l tablelog.Line) bool { return strings.HasPrefix(l.Text, "hand 45 ") })
	for name, stopsAt := range map[string]int{"not started again": 0, "in the replay": 20, "at the last of it": decisions, "at the first new decision": decisions + 1} {
		n := 0
		s := &saved{mods: mods, kept: slices.Clone(ls[:last+1]), twist: func(chair, start int, b Named) Repeater {
			if chair != 2 {
				return nil
			}
			lim := RepeatTimeout // as a bot started again has at first
			if start == 0 {
				lim = 0
			}
			var f *arena.Fault
			if start == 0 && stopsAt > 0 {
				f = fault(arena.FaultLost, stopsAt)
			}
			return fails{b, f, new(int), func(k int, d time.Duration) {
				n++
				asked := start == 1 && k < stopsAt // what it was asked before, to catch up
				if want := limitOf(k > decisions && !asked); d != want {
					t.Errorf("%s, start %d: decision %d of %d has %v", name, start, k, decisions, d)
				}
			}, &lim}
		}}
		if _, err := s.play(t); err != nil || n <= decisions {
			t.Errorf("%s: %d decisions, %v", name, n, err)
		}
	}
}

func limitOf(live bool) time.Duration {
	if live {
		return arena.DefaultLimits().DecisionTimeout
	}
	return RepeatTimeout
}

// Ctrl-C as a stop is judged leaves the table in the middle of a hand: its
// log doesn't say that it stopped, and the try is used.
func TestStoppedWhileJudged(t *testing.T) {
	old := pauses
	pauses = []time.Duration{time.Minute}
	defer func() { pauses = old }()
	mods := make([]*Module, 6)
	for i := range mods {
		mods[i] = seeing(t, 0)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &saved{mods: mods, ctx: ctx, twist: func(chair, start int, b Named) Repeater {
		if chair != 2 {
			return nil
		}
		return fails{b, fault(arena.FaultLost, 10), new(int), func(n int, _ time.Duration) {
			if n == 10 {
				cancel()
			}
		}, new(time.Duration)}
	}}
	w, err := s.play(t)
	if ls := s.kept; err != nil || w.stopped != "stop" || s.log.Tries() != 1 || slices.ContainsFunc(ls, func(l tablelog.Line) bool { return l.Text == "stopped" }) {
		t.Errorf("%s, %v, %d tries, the log ends in %v", w.stopped, err, s.log.Tries(), ls[len(ls)-1])
	}
}

// A log needs a table that plays on whatever its bots do.
func TestALogNeedsItsTable(t *testing.T) {
	log, err := tablelog.Open(savedTable(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	again := func(int) (Repeater, error) { return nil, nil }
	for i, c := range []Config{{}, {Again: again, ReplaceBusted: true, Replace: func(int) (sdk.Bot, error) { return folder{}, nil }}, {Again: again, EndOnOutgrowth: true}} {
		c.Challenger = NoChallenger
		c.Players, c.HandCap, c.Tries = make([]sdk.Bot, 6), 60, &Tries{Log: log}
		if _, err := Play(c); err == nil || !strings.Contains(err.Error(), "a table with a log") {
			t.Errorf("%d: %v", i, err)
		}
	}
}
