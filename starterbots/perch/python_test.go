package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// The Python Perch (sdk/python/perch/bot.py, run by the SDK's prebuilt
// pybot.wasm) plays the same moves as this Perch, sizes included, on the
// same States with the same random numbers:
//   - every rule's spot (ruleCases), and an open at an odd big blind;
//   - every pair of hole cards in each spot before the flop;
//   - every decision of hands whose seats play a mix of Perch, random
//     moves and calls at random depths, so every street and every kind
//     of move comes up; there each chair keeps its random source from
//     one decision to the next, as at a table.
//
// The push tier plays parityHands hands; OBPL_PERCH_PARITY_HANDS=N plays N
// instead, for a long sweep.
func TestPythonPerchPlaysAsPerch(t *testing.T) {
	testtier.Push(t)
	py := seatPython(t, "perch/bot.py")
	n, same := 0, 0
	agree := func(what string, s sdk.State) {
		t.Helper()
		want := Decide(withRand(s, n))
		got := py.Act(withRand(s, n))
		if r := py.Report(); r.Played != r.Decisions {
			t.Fatalf("%s: the Python Perch's move was not played: %d errors, %d illegal, first %q, fault %v", what, r.Errors, r.Illegal, r.FirstError, r.Fault)
		}
		n++
		if got == want {
			same++
		} else if n-same <= 10 {
			t.Errorf("%s (%v, seat %d, hole %v, board %v): Go %v, Python %v", what, s.Round, s.Seat, s.Hole, s.Board, want, got)
		}
	}

	for _, c := range ruleCases {
		agree("rule "+c.rule, spot(t, c.moves, c.hole, c.board))
	}
	s := spot(t, foldedToCO, "Ah 9c", "")
	s.BigBlind = 101 // 2.5 big blinds is 252.5: Go rounds it to 253
	agree("an open at a big blind of 101", s)
	rules := n

	for _, moves := range []string{foldedToCO, limpedToBTN, openToBTN, openToSB, openToBB, threeBetBack, limpedToBB, shortShove} {
		for a := sdk.Card(0); a < 52; a++ {
			for b := a + 1; b < 52; b++ {
				s := spot(t, moves, "", "")
				s.Hole = [2]sdk.Card{a, b}
				agree(fmt.Sprintf("%q with %v %v", moves, a, b), s)
			}
		}
	}
	holes := n - rules

	// In the hands, each chair keeps its own random source from decision
	// to decision, as at a table: the Python Perch in each chair is its
	// own bot, and draws where the last decision left off.
	hands := handsToPlay(t)
	seen := map[string]int{}
	var chairs [6]struct {
		py             *arena.Bot
		goRand, pyRand *rand.Rand
	}
	for c := range chairs {
		chairs[c].py = seatPython(t, "perch/bot.py")
		chairs[c].goRand, chairs[c].pyRand = rand.New(rand.NewPCG(uint64(c), 99)), rand.New(rand.NewPCG(uint64(c), 99))
	}
	for _, s := range parityStates(t, hands) {
		c := &chairs[s.Seat]
		s.Rand = c.goRand
		want := Decide(s)
		s.Rand = c.pyRand
		got := c.py.Act(s)
		if r := c.py.Report(); r.Played != r.Decisions {
			t.Fatalf("hand %d: the Python Perch's move was not played: %d errors, %d illegal, first %q, fault %v", s.Hand, r.Errors, r.Illegal, r.FirstError, r.Fault)
		}
		seen[fmt.Sprintf("%v %v", s.Round, want.Kind)]++
		n++
		if got == want {
			same++
		} else if n-same <= 10 {
			t.Errorf("hand %d (%v, seat %d, hole %v, board %v): Go %v, Python %v", s.Hand, s.Round, s.Seat, s.Hole, s.Board, want, got)
		}
	}
	r := py.Report()
	for _, c := range chairs {
		x := c.py.Report()
		r.Decisions, r.Fuel, r.MaxDecisionFuel = r.Decisions+x.Decisions, r.Fuel+x.Fuel, max(r.MaxDecisionFuel, x.MaxDecisionFuel)
	}
	t.Logf("%d decisions the same of %d (%.2f%%): %d rule spots, %d hole cards before the flop, %d decisions of %d hands",
		same, n, 100*float64(same)/float64(n), rules, holes, n-rules-holes, hands)
	t.Logf("the Python Perch's fuel: %d a decision on average, %d at most; loading %d", r.Fuel/uint64(r.Decisions), r.MaxDecisionFuel, r.StartFuel)
	var kinds []string
	for k, c := range seen {
		kinds = append(kinds, fmt.Sprintf("%s %d", k, c))
	}
	sort.Strings(kinds)
	t.Logf("Perch's moves in the hands: %s", strings.Join(kinds, ", "))
	for _, round := range []sdk.Round{sdk.Preflop, sdk.Flop, sdk.Turn, sdk.River} {
		for _, kind := range []sdk.Kind{sdk.Fold, sdk.Check, sdk.Call, sdk.Raise} {
			if seen[fmt.Sprintf("%v %v", round, kind)] == 0 {
				t.Errorf("no %v %v among Perch's moves in the hands: they don't cover its play", round, kind)
			}
		}
	}
}

// sdk.py reads every State as the Go SDK does, and its helpers give the Go
// helpers' answers, to the bit: a probe bot prints, for each State, every
// field it read and every helper's answer, and the Go side works out the
// same list.
func TestPythonSDKAgrees(t *testing.T) {
	testtier.Push(t)
	states := parityStates(t, handsToPlay(t))
	for _, c := range ruleCases {
		states = append(states, spot(t, c.moves, c.hole, c.board))
	}
	// A probe bot's output is kept up to 64 KiB, so each probe gets a
	// share of the States.
	const each = 60
	differ := 0
	for from := 0; from < len(states); from += each {
		py := seatPython(t, "probe.py")
		if l := py.StateLayout(); l != abi.BaseLayout {
			t.Fatalf("pybot.wasm is sent State layout %d; sdk.py reads %d", l, abi.BaseLayout)
		}
		batch := states[from:min(from+each, len(states))]
		for i, s := range batch {
			py.Act(withRand(s, from+i))
		}
		r := py.Report()
		if r.Played != r.Decisions {
			t.Fatalf("the probe's moves were not played: %d errors, %d illegal, first %q, fault %v", r.Errors, r.Illegal, r.FirstError, r.Fault)
		}
		lines := strings.Split(strings.TrimSuffix(string(r.Output), "\n"), "\n")
		if len(lines) != len(batch) {
			t.Fatalf("the probe printed %d lines for %d States (%d bytes)", len(lines), len(batch), r.OutputBytes)
		}
		for i, s := range batch {
			if want := helperWords(withRand(s, from+i)); lines[i] != want {
				if differ++; differ <= 5 {
					t.Errorf("State %d (hand %d, %v, seat %d):\nGo     %s\nPython %s", from+i, s.Hand, s.Round, s.Seat, want, lines[i])
				}
			}
		}
	}
	t.Logf("%d States, %d read differently", len(states), differ)
}

// probe is the probe bot: everything sdk.py reads of a State and every
// helper's answer, as numbers on one line, the same as helperWords.
const probe = `import struct

import sdk


def bits(x):
    return struct.unpack("<Q", struct.pack("<d", x))[0]


def events(w, es):
    w.append(len(es))
    for e in es:
        w += [e.seat, e.round, e.kind, e.to, e.cost]


def act(buf):
    s = sdk.State(buf)
    w = [s.hand, s.seat, s.round, *s.hole, len(s.board), *s.board, s.pot,
         int(s.legal.fold), int(s.legal.check), s.legal.call, s.legal.min_to, s.legal.max_to,
         s.big_blind, s.button, s.stack, s.in_round, len(s.seats)]
    for x in s.seats:
        w += [x.stack, x.in_round, int(x.folded)]
    events(w, s.history)
    w.append(len(s.ended))
    for h in s.ended:
        w += [h.hand, h.button, *h.hole, len(h.board), *h.board]
        events(w, h.history)
        w.append(len(h.seats))
        for x in h.seats:
            w += [int(x.shown), *x.cards, x.won]
    w += [s.full_raises(), s.limpers(), int(s.in_position()), int(s.is_big_blind()), int(s.facing())]
    w += [s.last_raiser(r) for r in range(4)]
    w.append(bits(s.price()))
    for a in (s.check_or_call(), s.check_or_fold(), s.raise_to(s.legal.min_to + 1),
              s.raise_pot(0.5), s.raise_pot(2 / 3), s.all_in()):
        w += list(a)
    w.append(sdk.go_round(s.pot // 50 % 9 - 4 + 0.5))
    w.append(sdk.strength(list(s.hole) + s.board) if s.board else -1)
    w.append(bits(s.equity(300)))
    print(" ".join(map(str, w)), flush=True)
    return s.check_or_call()
`

// helperWords is the probe's line for s, worked out by the Go SDK.
func helperWords(s sdk.State) string {
	var w []string
	add := func(xs ...any) {
		for _, x := range xs {
			switch v := x.(type) {
			case bool:
				if v {
					x = 1
				} else {
					x = 0
				}
			case sdk.Card:
				x = int(v)
			case sdk.Round:
				x = int(v)
			case sdk.Kind:
				x = int(v)
			}
			w = append(w, fmt.Sprint(x))
		}
	}
	events := func(es []sdk.Event) {
		add(len(es))
		for _, e := range es {
			add(e.Seat, e.Round, e.Kind, e.To, e.Cost)
		}
	}
	add(s.Hand, s.Seat, s.Round, s.Hole[0], s.Hole[1], len(s.Board))
	for _, c := range s.Board {
		add(c)
	}
	add(s.Pot, s.Legal.Fold, s.Legal.Check, s.Legal.Call, s.Legal.MinTo, s.Legal.MaxTo,
		s.BigBlind, s.Button, s.Stack, s.InRound, len(s.Seats))
	for _, x := range s.Seats {
		add(x.Stack, x.InRound, x.Folded)
	}
	events(s.History)
	add(len(s.Ended))
	for _, h := range s.Ended {
		add(h.Hand, h.Button, h.Hole[0], h.Hole[1], len(h.Board))
		for _, c := range h.Board {
			add(c)
		}
		events(h.History)
		add(len(h.Seats))
		for _, x := range h.Seats {
			add(x.Shown, x.Cards[0], x.Cards[1], x.Won)
		}
	}
	add(s.FullRaises(), s.Limpers(), s.InPosition(), s.IsBigBlind(), s.Facing())
	for r := sdk.Preflop; r <= sdk.River; r++ {
		add(s.LastRaiser(r))
	}
	add(math.Float64bits(s.Price()))
	for _, a := range []sdk.Action{s.CheckOrCall(), s.CheckOrFold(), s.RaiseTo(s.Legal.MinTo + 1),
		s.RaisePot(0.5), s.RaisePot(2.0 / 3), s.AllIn()} {
		add(a.Kind, a.To)
	}
	add(int(math.Round(float64(s.Pot/50%9-4) + 0.5)))
	if len(s.Board) > 0 {
		add(sdk.Strength(s.Hole[:], s.Board))
	} else {
		add(-1)
	}
	add(math.Float64bits(s.Equity(300)))
	return strings.Join(w, " ")
}

// The pybot.wasm and stdlib.zip shipped are the files build.py's text
// names, and so is the Python Perch's fingerprint.
func TestThePythonFilesAreTheREADMEs(t *testing.T) {
	dir := filepath.Join("..", "..", "sdk", "python")
	readme, err := os.ReadFile(filepath.Join(dir, "build.py"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pybot.wasm", "stdlib.zip"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		row := fmt.Sprintf("| `%s` | %s | `%s` |", name, thousands(len(b)), hex.EncodeToString(sum[:]))
		if !bytes.Contains(readme, []byte(row)) {
			t.Errorf("sdk/python/build.py has no row %s", row)
		}
	}
	data := t.TempDir()
	for _, f := range []string{"perch/bot.py", "sdk.py", "stdlib.zip"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err == nil {
			err = os.WriteFile(filepath.Join(data, filepath.Base(f)), b, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	fp, err := fingerprint.Dir(filepath.Join(dir, "pybot.wasm"), data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(readme, []byte("    "+fp.Hex+"\n")) {
		t.Errorf("sdk/python/build.py doesn't give the Python Perch's fingerprint, %s", fp.Hex)
	}
}

// The commands in docs/python.md that make a Python bot's folder put Python's
// notices and our license in it.
func TestThePythonRecipeCarriesTheLicenses(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh to run the recipe with")
	}
	root := filepath.Join("..", "..")
	doc, err := os.ReadFile(filepath.Join(root, "docs", "python.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, recipe, _ := strings.Cut(string(doc), "```sh\n")
	recipe, _, _ = strings.Cut(recipe, "botpoker starter ")
	const folder = "../mybot-data"
	if !strings.HasPrefix(recipe, "mkdir "+folder+"\n") {
		t.Fatalf("docs/python.md's recipe:\n%s", recipe)
	}
	data := filepath.Join(t.TempDir(), "mybot-data")
	cmd := exec.Command(sh, "-ec", strings.ReplaceAll(recipe, folder, `"$DATA"`))
	cmd.Dir, cmd.Env = root, append(os.Environ(), "DATA="+data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := map[string]string{"OBPL-LICENSE.txt": filepath.Join(root, "LICENSE")}
	theirs := filepath.Join(root, "sdk", "python", "licenses")
	entries, err := os.ReadDir(theirs)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		want[e.Name()] = filepath.Join(theirs, e.Name())
	}
	for name, src := range want {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(data, "licenses", name)); err != nil || !bytes.Equal(got, b) {
			t.Errorf("licenses/%s isn't %s: %v", name, src, err)
		}
	}
}

// thousands is n with commas: 7,186,678.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// parityHands is how many hands the push tier plays.
const parityHands = 150

// handsToPlay is parityHands, or OBPL_PERCH_PARITY_HANDS.
func handsToPlay(t *testing.T) int {
	t.Helper()
	v := os.Getenv("OBPL_PERCH_PARITY_HANDS")
	if v == "" {
		return parityHands
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("OBPL_PERCH_PARITY_HANDS=%q: give a number of hands", v)
	}
	return n
}

// withRand is s with the i-th State's random numbers, the same each time.
func withRand(s sdk.State, i int) sdk.State {
	s.Rand = rand.New(rand.NewPCG(uint64(i), 7))
	return s
}

// seatPython seats a Python bot as a coach's is: the SDK's pybot.wasm,
// with bot (a file under sdk/python, or the probe) as bot.py, and sdk.py
// and stdlib.zip beside it.
func seatPython(t *testing.T, bot string) *arena.Bot {
	t.Helper()
	dir := filepath.Join("..", "..", "sdk", "python")
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	p, err := session.Compile(context.Background(), read("pybot.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	src := []byte(probe)
	if bot != "probe.py" {
		src = read(bot)
	}
	data := fstest.MapFS{
		"bot.py":     {Data: src},
		"sdk.py":     {Data: read("sdk.py")},
		"stdlib.zip": {Data: read("stdlib.zip")},
	}
	b, err := session.Seat(p, data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// parityStates plays hands at a six-seat table, blinds 50/100, at random
// depths from 20 to 400 big blinds, and returns the State of every
// decision in them, each with the hand before as it ended. Each seat
// plays Perch's move half the time, a random move a quarter of the time,
// and checks or calls otherwise.
func parityStates(t *testing.T, hands int) []sdk.State {
	t.Helper()
	r := rand.New(rand.NewPCG(682, 1))
	var states []sdk.State
	var before *engine.RingHand
	for hand := 1; hand <= hands; hand++ {
		stacks := make([]int, 6)
		for i := range stacks {
			stacks[i] = 100 * (20 + r.IntN(381))
		}
		deck := make([]engine.Card, 52)
		for i := range deck {
			deck[i] = engine.Card(i)
		}
		r.Shuffle(len(deck), func(i, j int) { deck[i], deck[j] = deck[j], deck[i] })
		h, err := engine.NewRingHand(stacks, r.IntN(6), 50, 100, deck[:engine.RingCards(6)])
		if err != nil {
			t.Fatal(err)
		}
		for !h.Over() {
			seat := h.ToAct()
			s := sdk.RingState(h, hand, seat, 100, r)
			if before != nil {
				s.Ended = []sdk.HandEnd{sdk.RingEnd(before, hand-1, seat)}
			}
			states = append(states, s)
			var a sdk.Action
			switch x := r.Float64(); {
			case x < 0.5:
				a = Decide(s)
			case x < 0.75:
				a = sdk.Random{}.Act(s)
			default:
				a = s.CheckOrCall()
			}
			if err := sdk.PlayRing(h, a); err != nil {
				t.Fatalf("hand %d: %v: %v", hand, a, err)
			}
		}
		before = h
	}
	return states
}
