package tablelog

import (
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

func testTable() Table {
	return Table{Table: 3, Seed: 7, Hands: 4, PlayFormat: 1, Chairs: []Chair{
		{Fingerprint: "aa", Memory: 1 << 30}, {Fingerprint: "bb", Memory: 32 << 20}, {SitsOut: true}, {Fingerprint: "cc", Memory: 64 << 20}}}
}

// world is what truly happened to one table over all its runs, kept apart
// from the log.
type world struct {
	t     *testing.T
	table Table
	luck  *rand.Rand // what differs from run to run: how slow the computer is

	tries  int             // fresh starts with a time limit, less clean stops
	free   map[int]int     // free restarts, by chair
	hands  map[int]string  // each saved hand as it was last played
	faults map[string]bool // the faults a stand-in has acted on
	result string          // the finished table

	slow, crashes, kills, stops float64 // how often each comes, live
	change                      func(hand, chair, decision int, c *Cost, a *sdk.Action)
}

func newWorld(t *testing.T, seed uint64) *world {
	return &world{t: t, table: testTable(), luck: rand.New(rand.NewPCG(seed, 1)), free: map[int]int{}, hands: map[int]string{}, faults: map[string]bool{}}
}

func mix(parts ...any) uint64 {
	h := fnv.New64a()
	fmt.Fprintln(h, parts...)
	return h.Sum64()
}

// used checks one restart or start with a fresh limit against the log's
// count.
func (w *world) used(l *Log, before int) {
	if n := l.Tries() - before; n > 0 {
		w.tries += n
	}
	if w.tries > MaxTries {
		w.t.Fatalf("a try beyond the %d there are", MaxTries)
	}
}

// settle is a live call to a bot, with its restarts: whether it stopped by
// its own fault, or an error if the table can't go on.
func (w *world) settle(l *Log, chair int) (stopped bool, err error) {
	for l.Live() {
		x := w.luck.Float64()
		own := x < w.crashes
		if !own && x >= w.crashes+w.kills {
			return w.luck.Float64() < w.slow, nil
		}
		before := l.Tries()
		if err := l.Restart(chair, own); err != nil {
			return false, err
		}
		if l.Tries() == before {
			if w.free[chair]++; !own || w.free[chair] > 1 {
				w.t.Fatalf("chair %d: free restart %d, its own doing: %v", chair, w.free[chair], own)
			}
		}
		w.used(l, before)
	}
	return false, nil
}

var errStopped = errors.New("stopped")

// play plays the table as a run of botpoker would. The bots' moves and fuel
// depend only on what happened at the table; who is late, only on luck.
func (w *world) play(l *Log) error {
	n := len(w.table.Chairs)
	out := make([]bool, n)
	var all []string // the table so far, hand by hand
	for i, c := range w.table.Chairs {
		if c.SitsOut {
			out[i] = true
			continue
		}
		before := l.Tries()
		loaded, failed, err := l.Load(i)
		if err != nil {
			return err
		}
		w.used(l, before)
		if failed != nil {
			out[i] = true
			continue
		}
		stopped := false
		if !loaded {
			if stopped, err = w.settle(l, i); err != nil {
				return err
			}
		}
		if stopped {
			out[i] = true
			err = l.LoadFailed(i, "deadline", "slow to load")
		} else {
			err = l.Loaded(i, Cost{Fuel: 100 + uint64(i)})
		}
		if err != nil {
			return err
		}
	}
	loads := fmt.Sprint(out)
	for hand := 1; hand <= w.table.Hands; hand++ {
		if w.luck.Float64() < w.stops {
			live := l.Live()
			if live {
				w.tries-- // the log may save this and still not say so
			}
			if err := l.Stopped(); err != nil {
				return err
			}
			return errStopped
		}
		var h strings.Builder
		past := loads + strings.Join(all, "")
		var cards []engine.Card
		for i := range 13 {
			cards = append(cards, engine.Card(mix(w.table.Seed, hand, i)%52))
		}
		before := l.Tries()
		if err := l.Deal(hand, hand%n, cards, []int{hand, 2, 3, 4}); err != nil {
			return err
		}
		w.used(l, before)
		for d := range 2 * n {
			chair := d % n
			before := l.Tries()
			f, err := l.Ask(chair)
			if err != nil {
				return err
			}
			w.used(l, before)
			r := mix(past, h.String(), chair)
			a, c := sdk.Action{Kind: sdk.Raise, To: int(r % 1000)}, Cost{Fuel: r % 7777, Illegal: r%5 == 0, Error: r%7 == 0}
			decision := 2*(hand-1) + d/n + 1
			if w.change != nil {
				w.change(hand, chair, decision, &c, &a)
			}
			switch {
			case f != nil:
				if out[chair] {
					w.t.Fatal("a bot stopped twice")
				}
				out[chair] = true
				fmt.Fprint(&h, "|", f.Kind, f.Text)
			case !out[chair]:
				stopped, err := w.settle(l, chair)
				if err != nil {
					return err
				}
				if stopped {
					text := fmt.Sprintf("late\n\xff \"%d\"", w.luck.IntN(1000))
					if err := l.Fault(chair, "decision fuel", text); err != nil {
						return err
					}
					out[chair] = true
					w.faults[fmt.Sprint(hand, chair, decision, text)] = true
					fmt.Fprint(&h, "|", "decision fuel", text)
				}
			}
			if out[chair] {
				a = sdk.Action{Kind: sdk.Fold}
				c = Cost{Fuel: w.luck.Uint64()} // a call that stopped the bot: not to be compared
				if err := l.Answer(chair, a, c); err != nil {
					return err
				}
				c = Cost{}
			} else if err := l.Answer(chair, a, c); err != nil {
				return err
			}
			fmt.Fprint(&h, " ", chair, a, c)
		}
		saved := l.Hands() >= hand
		if !saved {
			w.hands[hand] = loads + h.String() // it may be saved even if End never returns
		}
		if err := l.End([]int{hand, hand}, []int{0, 1}); err != nil {
			return err
		}
		if w.hands[hand] != loads+h.String() {
			w.t.Fatalf("hand %d was accepted, but isn't what was played:\n%q\n%q", hand, w.hands[hand], loads+h.String())
		}
		all = append(all, h.String())
	}
	res := loads + strings.Join(all, "\n")
	if w.result != "" && w.result != res {
		w.t.Fatal("the table finished twice, differently")
	}
	w.result = res
	return nil
}

// run is one botpoker, from opening the log to its end, or to the crash that
// d has for it.
func (w *world) run(d *disk) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if r != any(errCrash) {
				panic(r)
			}
			err = errCrash
		}
	}()
	l, err := open(d, w.table)
	if err != nil {
		return err
	}
	saved := map[string]bool{}
	for _, f := range l.saved.faults {
		saved[fmt.Sprint(f.Hand, f.Chair, f.Decision, f.Text)] = true
	}
	for k := range w.faults {
		if !saved[k] {
			w.t.Fatalf("a stand-in acted on the fault %q, and it is gone", k)
		}
	}
	return w.play(l)
}

// lost is whether the table is lost as its log now reads.
func (d *disk) lost(table Table) bool {
	l, err := open(d.again(false, 0), table)
	return err == nil && l.Lost()
}

// played is the log of a table with a bit of everything, and its world.
func played(t *testing.T) (*world, *disk) {
	t.Helper()
	for seed := uint64(1); ; seed++ {
		w := newWorld(t, seed)
		w.slow, w.crashes, w.stops, w.kills = 0.1, 0.1, 0.1, 0.02
		d := &disk{}
		err := w.run(d)
		if err == errStopped {
			err = w.run(d.again(true, 0).into(&d))
		}
		s := text(d.lines)
		if err == nil && strings.Contains(s, "stopped") && strings.Contains(s, "judged") && strings.Contains(s, "fault 0") && strings.Contains(s, "fault 2") {
			return w, d
		}
		if seed > 100000 {
			t.Fatal("no such table")
		}
	}
}

// text is a log to look at.
func text(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintln(&b, l.Seq, l.Sum, l.Text)
	}
	return b.String()
}

func (d *disk) into(p **disk) *disk { *p = d; return d }

func TestReplayMatches(t *testing.T) {
	w, d := played(t)
	before := text(d.lines)
	want := w.result
	w.stops = 0
	again := d.again(false, 0)
	if err := w.run(again); err != nil {
		t.Fatal(err)
	}
	if w.result != want || text(again.lines) != before {
		t.Error("replaying a finished table changed it or its log")
	}
}

// TestDamage changes a log everywhere: each is refused, never read as a
// shorter or another one.
func TestDamage(t *testing.T) {
	w, d := played(t)
	refused := func(what string, change func([]Line) []Line) {
		t.Helper()
		if _, err := Open(w.table, change(slices.Clone(d.lines)), nil); !errors.Is(err, ErrDamaged) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	flip := func(s string, n int) string { return s[:n/8] + string(s[n/8]^1<<(n%8)) + s[n/8+1:] }
	for i, l := range d.lines {
		for bit := range 8 * len(l.Text) {
			refused(fmt.Sprintf("line %d, bit %d of the text", i+1, bit), func(ls []Line) []Line { ls[i].Text = flip(l.Text, bit); return ls })
		}
		for bit := range 8 * len(l.Sum) {
			refused(fmt.Sprintf("line %d, bit %d of the sum", i+1, bit), func(ls []Line) []Line { ls[i].Sum = flip(l.Sum, bit); return ls })
		}
		refused(fmt.Sprintf("line %d numbered otherwise", i+1), func(ls []Line) []Line { ls[i].Seq++; return ls })
		refused(fmt.Sprintf("line %d twice", i+1), func(ls []Line) []Line { return numbered(slices.Insert(ls, i, l)) })
		if i < len(d.lines)-1 {
			refused(fmt.Sprintf("line %d gone", i+1), func(ls []Line) []Line { return numbered(slices.Delete(ls, i, i+1)) })
			refused(fmt.Sprintf("line %d moved", i+1), func(ls []Line) []Line { ls[i], ls[i+1] = ls[i+1], ls[i]; return numbered(ls) })
		}
	}
}

// numbered gives ls the numbers of their places.
func numbered(ls []Line) []Line {
	for i := range ls {
		ls[i].Seq = i + 1
	}
	return ls
}

// chain is table's log with these texts, their checksums right.
func chain(table Table, texts ...string) []Line {
	l, _ := Open(table, nil, nil)
	sum := l.sum
	var ls []Line
	for i, s := range texts {
		sum = checksum(sum, s)
		ls = append(ls, Line{i + 1, s, sum})
	}
	return ls
}

// TestImpossible reads logs whose checksums are right and that no table
// could have written.
func TestImpossible(t *testing.T) {
	table := testTable()
	up := []string{"try", "loaded 0", "loaded 1", "loaded 3"}
	const dg = "00112233445566778899aabbccddeeff"
	for _, c := range []struct {
		name  string
		lines []string
		ok    bool
	}{
		{"loaded", nil, true},
		{"hands", []string{"hand 1 " + dg, "hand 2 " + dg}, true},
		{"stopped", []string{"hand 1 " + dg, "stopped", "try"}, true},
		{"cut off twice", []string{"try", "try"}, true},
		{"two replays failed", []string{"differed 1", "differed 0"}, true},
		{"four tries", []string{"try", "try", "try"}, false},
		{"three replays failed", []string{"differed 1", "differed 1", "differed 1"}, false},
		{"a try after two failed replays", []string{"differed 1", "differed 1", "try"}, false},
		{"a hand skipped", []string{"hand 2 " + dg}, false},
		{"a hand too many", []string{"hand 1 " + dg, "hand 2 " + dg, "hand 3 " + dg, "hand 4 " + dg, "hand 5 " + dg}, false},
		{"a try with nothing to play", []string{"hand 1 " + dg, "hand 2 " + dg, "hand 3 " + dg, "hand 4 " + dg, "try"}, false},
		{"play after a stop", []string{"stopped", "hand 1 " + dg}, false},
		{"play after a failed replay", []string{"differed 1", "hand 1 " + dg}, false},
		{"a hand ended by a saved fault, after a failed replay", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "differed 1", "hand 1 " + dg}, true},
		{"the same after two failed replays", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "differed 1", "differed 1", "hand 1 " + dg}, false},
		{"the same hand twice", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "differed 1", "hand 1 " + dg, "hand 1 " + dg}, false},
		{"and the hand after it", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "differed 1", "hand 1 " + dg, "hand 2 " + dg}, false},
		{"a new fault after a failed replay", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "differed 1", "fault 1 1 1 " + dg + ` "trap" ""`}, false},
		{"stopped twice", []string{"stopped", "stopped"}, false},
		{"stopped in a hand", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "stopped"}, false},
		{"stopped while judging", []string{"judged 0", "stopped"}, false},
		{"judged twice", []string{"judged 0", "judged 0"}, false},
		{"judged nobody", []string{"judged 4"}, false},
		{"loaded twice", []string{"loaded 0"}, false},
		{"a stand-in loaded", []string{"loaded 2"}, false},
		{"stopped for good twice", []string{"fault 1 0 1 " + dg + ` "trap" ""`, "fault 1 0 2 " + dg + ` "trap" ""`}, false},
		{"a stand-in stopped", []string{"fault 1 2 1 " + dg + ` "trap" ""`}, false},
		{"stopped in a hand not begun", []string{"fault 2 0 1 " + dg + ` "trap" ""`}, false},
		{"another line", []string{"note"}, false},
		{"a number written otherwise", []string{"judged 00"}, false},
		{"more on the line", []string{"try 1"}, false},
	} {
		l, err := Open(table, chain(table, append(slices.Clone(up), c.lines...)...), nil)
		if c.ok != (err == nil) || !c.ok && !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.name == "two replays failed" && (!l.Lost() || l.FailedReplays() != 2) {
			t.Errorf("%s: not lost", c.name)
		}
	}
	if _, err := Open(table, chain(table, "hand 1 "+dg), nil); !errors.Is(err, ErrDamaged) {
		t.Errorf("a hand with nobody loaded: %v", err)
	}
}

// TestOtherTable opens a log for a table that differs in one thing.
func TestOtherTable(t *testing.T) {
	_, d := played(t)
	for name, change := range map[string]func(*Table){
		"number":   func(t *Table) { t.Table++ },
		"seed":     func(t *Table) { t.Seed++ },
		"length":   func(t *Table) { t.Hands++ },
		"format":   func(t *Table) { t.PlayFormat++ },
		"bot":      func(t *Table) { t.Chairs[1].Fingerprint = "bc" },
		"chairs":   func(t *Table) { t.Chairs[0], t.Chairs[1] = t.Chairs[1], t.Chairs[0] },
		"memory":   func(t *Table) { t.Chairs[1].Memory-- },
		"sits out": func(t *Table) { t.Chairs[1].SitsOut = true },
	} {
		other := testTable()
		change(&other)
		if _, err := open(d.again(false, 0), other); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := open(d, testTable()); err != nil {
		t.Error(err)
	}
}

// TestReplayDiffers changes one thing in a replay at a time. Each is found
// before the table can go on, and two of them lose it.
func TestReplayDiffers(t *testing.T) {
	var w *world
	var d *disk
	w, d = played(t)
	total := 0
	for hand := 1; hand <= w.table.Hands; hand++ {
		for chair := range w.table.Chairs {
			for decision := 2*hand - 1; decision <= 2*hand; decision++ {
				for what, change := range map[string]func(*Cost, *sdk.Action){
					"fuel":    func(c *Cost, _ *sdk.Action) { c.Fuel++ },
					"illegal": func(c *Cost, _ *sdk.Action) { c.Illegal = !c.Illegal },
					"error":   func(c *Cost, _ *sdk.Action) { c.Error = !c.Error },
					"size":    func(_ *Cost, a *sdk.Action) { a.To++ },
					"move":    func(_ *Cost, a *sdk.Action) { a.Kind = sdk.Call },
				} {
					hit := false
					w.change = func(h, ch, de int, c *Cost, a *sdk.Action) {
						if h == hand && ch == chair && de == decision {
							change(c, a)
							hit = true
						}
					}
					w.stops = 0
					f := d.again(false, 0)
					err := w.run(f)
					// A stand-in's own answers replace what was changed.
					if err == nil && hit && w.playing(d, hand, chair, decision) {
						t.Fatalf("hand %d, chair %d, decision %d: another %s was accepted", hand, chair, decision, what)
					}
					if err == nil {
						continue
					}
					total++
					l, _ := open(f.again(true, 0), w.table)
					if !errors.Is(err, ErrDiffers) || l.FailedReplays() != 1 || l.Lost() {
						t.Fatalf("%s: %v", what, err)
					}
					f = f.again(true, 0)
					w.run(f)
					l, _ = open(f.again(true, 0), w.table)
					if _, _, err := l.Load(0); !errors.Is(err, ErrDiffers) || l.FailedReplays() != 2 || !l.Lost() {
						t.Fatalf("a second time: %v", err)
					}
				}
			}
		}
	}
	if total == 0 {
		t.Fatal("nothing was changed")
	}
}

// playing is whether the bot in chair itself answered that decision.
func (w *world) playing(d *disk, hand, chair, decision int) bool {
	l, err := open(d.again(false, 0), w.table)
	if err != nil {
		w.t.Fatal(err)
	}
	if l.saved.loads[chair] != hasLoaded {
		return false
	}
	for _, f := range l.saved.faults {
		if f.Chair == chair && (f.Hand < hand || f.Hand == hand && f.Decision <= decision) {
			return false
		}
	}
	return true
}

// TestSavedFault replays up to where a bot stopped. It stops there and
// nowhere else, on the same table so far.
func TestSavedFault(t *testing.T) {
	table := testTable()
	upTo := func(l *Log, cards int, stacks int, fuel uint64) {
		t.Helper()
		for _, i := range []int{0, 1, 3} {
			if _, _, err := l.Load(i); err != nil {
				t.Fatal(err)
			}
			if err := l.Loaded(i, Cost{Fuel: fuel}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Deal(1, 0, []engine.Card{engine.Card(cards)}, []int{stacks}); err != nil {
			t.Fatal(err)
		}
	}
	saved := &disk{}
	l, err := open(saved, table)
	if err != nil {
		t.Fatal(err)
	}
	upTo(l, 1, 2, 3)
	l.Ask(0)
	l.Answer(0, sdk.Action{}, Cost{})
	l.Ask(1)
	if err := l.Fault(1, "trap", "x"); err != nil {
		t.Fatal(err)
	}

	for name, at := range map[string][3]int{"cards": {9, 2, 3}, "chips": {1, 9, 3}, "load fuel": {1, 2, 9}} {
		l, _ := open(saved.again(true, 0), table)
		upTo(l, at[0], at[1], uint64(at[2]))
		l.Ask(0)
		l.Answer(0, sdk.Action{}, Cost{})
		if f, err := l.Ask(1); f != nil || !errors.Is(err, ErrDiffers) {
			t.Errorf("%s: %v, %v", name, f, err)
		}
		if err := l.Answer(1, sdk.Action{}, Cost{}); !errors.Is(err, ErrDiffers) {
			t.Errorf("%s: the table went on: %v", name, err)
		}
	}

	d := saved.again(true, 0)
	l, _ = open(d, table)
	upTo(l, 1, 2, 3)
	l.Ask(0)
	l.Answer(0, sdk.Action{}, Cost{})
	f, err := l.Ask(1)
	if err != nil || f == nil || *f != (Fault{1, 1, 1, "trap", "x"}) {
		t.Fatalf("%v, %v", f, err)
	}
	if l.Live() || l.Tries() != 1 {
		t.Error("the saved fault itself used a try")
	}
	l.Answer(1, sdk.Action{}, Cost{Fuel: 5})
	if f, err := l.Ask(3); f != nil || err != nil || !l.Live() || l.Tries() != 2 {
		t.Errorf("after the saved fault: %v, %v, live %v, %d tries", f, err, l.Live(), l.Tries())
	}

	// The decision never comes.
	l, _ = open(saved.again(true, 0), table)
	upTo(l, 1, 2, 3)
	if err := l.End(nil, nil); !errors.Is(err, ErrDiffers) {
		t.Errorf("past the fault: %v", err)
	}
	// Another bot stops first, by its own doing.
	l, _ = open(saved.again(true, 0), table)
	upTo(l, 1, 2, 3)
	l.Ask(0)
	if err := l.Fault(0, "trap", ""); !errors.Is(err, ErrDiffers) {
		t.Errorf("a new fault in a replay: %v", err)
	}
	// A bot that loaded before doesn't.
	l, _ = open(saved.again(true, 0), table)
	l.Load(0)
	if err := l.LoadFailed(0, "trap", ""); !errors.Is(err, ErrDiffers) {
		t.Errorf("a new load fault in a replay: %v", err)
	}
}

// TestCrashAnywhere stops a table at every line, in every way,
// and plays it on until it is over or out of tries.
func TestCrashAnywhere(t *testing.T) {
	finished, lost := 0, 0
	for seed := range uint64(4) {
		for at := 1; ; at++ {
			reached := false
			for _, how := range []struct {
				power, done bool
				keep        int
			}{{false, false, 0}, {false, true, 0}, {true, false, 0}, {true, true, 0}, {true, true, 1}} {
				w := newWorld(t, seed)
				w.slow, w.crashes, w.kills = 0.03, 0.03, 0.01
				d := &disk{}
				d.crashAt, d.done = at, how.done
				err := w.run(d)
				if err != errCrash && !errors.Is(err, ErrNoTries) && err != nil {
					t.Fatal(err)
				}
				reached = reached || err == errCrash
				for err == errCrash {
					d = d.again(how.power, how.keep)
					err = w.run(d)
				}
				switch {
				case err == nil:
					finished++
				case errors.Is(err, ErrNoTries):
					lost++
				default:
					t.Fatalf("seed %d, op %d, %+v: %v", seed, at, how, err)
				}
			}
			if !reached {
				break
			}
		}
	}
	if finished == 0 || lost == 0 {
		t.Errorf("%d finished, %d out of tries", finished, lost)
	}
}

// TestManyCrashes stops tables at random, over and over: crashes, power
// cuts, failed writes, clean stops, and replays that come out
// differently.
func TestManyCrashes(t *testing.T) {
	count := map[string]int{}
	for seed := range uint64(6000) {
		w := newWorld(t, seed)
		w.slow, w.crashes, w.kills, w.stops = 0.05, 0.03, 0.01, 0.12
		r := rand.New(rand.NewPCG(seed, 2))
		d := &disk{}
		for runs := 1; ; runs++ {
			switch r.IntN(4) {
			case 0:
				d.failAt = 1 + r.IntN(30)
			case 1, 2:
				d.crashAt = 1 + r.IntN(30)
			}
			d.done = r.IntN(2) == 0
			w.change = nil
			if l, err := open(d.again(false, 0), w.table); err != nil {
				t.Fatal(err)
			} else if n := l.Hands(); n > 0 && r.IntN(6) == 0 {
				hand, chair := 1+r.IntN(n), r.IntN(4)
				w.change = func(h, c, _ int, cost *Cost, _ *sdk.Action) {
					if h == hand && c == chair {
						cost.Fuel++
					}
				}
			}
			err := w.run(d)
			if err == nil {
				count["finished"]++
				break
			}
			switch {
			case errors.Is(err, ErrNoTries):
				count["lost"]++
			case errors.Is(err, ErrDiffers) && (w.change != nil || d.lost(w.table)):
				count["differed"]++
			case err == errStopped, err == errCrash, err == errDisk:
				count[err.Error()]++
			default:
				t.Fatalf("seed %d, run %d: %v", seed, runs, err)
			}
			if errors.Is(err, ErrNoTries) || d.lost(w.table) {
				break
			}
			d = d.again(r.IntN(2) == 0, r.IntN(3))
		}
	}
	for _, k := range []string{"finished", "lost", "differed", errStopped.Error(), errCrash.Error(), errDisk.Error()} {
		if count[k] < 100 {
			t.Errorf("%s: only %d", k, count[k])
		}
	}
}

// TestFailedDisk fails each line of a table in turn: the call
// says so, and so does every later one.
func TestFailedDisk(t *testing.T) {
	for at := 1; ; at++ {
		w := newWorld(t, 5)
		w.slow = 0.05
		d := &disk{}
		d.failAt = at
		l, err := open(d, w.table)
		if err == nil {
			err = w.play(l)
		}
		if err == nil {
			if at < 9 {
				t.Fatalf("a table of %d writes", at)
			}
			return
		}
		if err != errDisk {
			t.Fatalf("op %d: %v", at, err)
		}
		if l != nil && (l.Deal(1, 0, nil, nil) != errDisk || l.Stopped() != errDisk) {
			t.Fatalf("op %d: the table can go on", at)
		}
	}
}

// TestStoppedGivesOneBack: a clean stop gives back one try, also when the
// run used two, and none when it only replayed.
func TestStoppedGivesOneBack(t *testing.T) {
	w := newWorld(t, 1)
	d := &disk{}
	l, _ := open(d, w.table)
	for _, i := range []int{0, 1, 3} {
		l.Load(i)
		l.Loaded(i, Cost{})
	}
	l.Deal(1, 0, nil, nil)
	l.Ask(0)
	l.Restart(0, false)
	l.Answer(0, sdk.Action{}, Cost{})
	if l.Tries() != 2 {
		t.Fatalf("%d tries, not 2", l.Tries())
	}
	l.End(nil, nil)
	if err := l.Stopped(); err != nil || l.Tries() != 1 {
		t.Fatalf("%v, %d tries", err, l.Tries())
	}
	if l.Deal(2, 0, nil, nil) == nil {
		t.Error("the table went on after it stopped")
	}
	d = d.again(true, 0)
	l, _ = open(d, w.table)
	before := len(d.lines)
	if err := l.Stopped(); err != nil || l.Tries() != 1 || len(d.lines) != before {
		t.Errorf("a replay stopped: %v, %d tries", err, l.Tries())
	}
	// In a hand, or while a bot loads, it is not a clean stop.
	l, _ = open(d.again(true, 0), w.table)
	l.Load(0)
	if err := l.Stopped(); err == nil {
		t.Error("stopped while a bot loaded")
	}
}

// TestFaultEndsHand cuts a table off after a fault that is the last thing in
// its hand. A replay saves the hand and uses no try, also after one that came
// out differently, and also with no try left if that hand is the last.
func TestFaultEndsHand(t *testing.T) {
	table := testTable()
	upTo := func(l *Log, last, card int) *Fault {
		t.Helper()
		for _, i := range []int{0, 1, 3} {
			l.Load(i)
			l.Loaded(i, Cost{})
		}
		for hand := 1; hand < last; hand++ {
			l.Deal(hand, 0, nil, nil)
			if err := l.End(nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		l.Deal(last, 0, []engine.Card{engine.Card(card)}, nil)
		f, _ := l.Ask(0)
		return f
	}
	for _, last := range []int{1, table.Hands} {
		for _, differs := range []bool{false, true} {
			for _, more := range []bool{false, true} { // another bot is still to be asked
				d := &disk{}
				tries := 1
				if last == table.Hands {
					tries = MaxTries
					for range MaxTries - 1 {
						l, _ := open(d, table)
						l.Load(0)
						d = d.again(false, 0)
					}
				}
				l, _ := open(d, table)
				upTo(l, last, 1)
				if err := l.Fault(0, "trap", "x"); err != nil {
					t.Fatal(err)
				}
				d = d.again(true, 0)
				if differs {
					l, _ = open(d, table)
					if f := upTo(l, last, 2); f != nil || l.FailedReplays() != 1 {
						t.Fatalf("another card: %v, %d failed replays", f, l.FailedReplays())
					}
					d = d.again(true, 0)
				}
				name := fmt.Sprintf("hand %d, differed before: %v, more to ask: %v", last, differs, more)
				l, err := open(d, table)
				if err != nil || l.Lost() {
					t.Fatalf("%s: %v, lost %v", name, err, l.Lost())
				}
				if f := upTo(l, last, 1); f == nil {
					t.Fatalf("%s: the fault wasn't applied", name)
				}
				if err := l.Answer(0, sdk.Action{}, Cost{}); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if more {
					tries++
					_, err := l.Ask(1)
					if tries > MaxTries {
						if !errors.Is(err, ErrNoTries) || !l.Lost() {
							t.Errorf("%s: %v, lost %v", name, err, l.Lost())
						}
						// Nothing goes on from here, and the next run ends the same.
						for call, err := range map[string]error{"answer": l.Answer(1, sdk.Action{}, Cost{}), "end": l.End(nil, nil),
							"restart": l.Restart(1, true), "stopped": l.Stopped()} {
							if !errors.Is(err, ErrNoTries) {
								t.Errorf("%s: then %s: %v", name, call, err)
							}
						}
						if strings.Count(text(d.lines), " try\n") != MaxTries {
							t.Errorf("%s: the log is now\n%s", name, text(d.lines))
						}
						l, _ = open(d.again(true, 0), table)
						upTo(l, last, 1)
						l.Answer(0, sdk.Action{}, Cost{})
						if _, err := l.Ask(1); !errors.Is(err, ErrNoTries) || l.Live() {
							t.Errorf("%s: the next run: %v, live %v", name, err, l.Live())
						}
						continue
					}
					if err != nil || !l.Live() {
						t.Errorf("%s: %v, live %v", name, err, l.Live())
					}
					l.Answer(1, sdk.Action{}, Cost{})
				}
				if err := l.End(nil, nil); err != nil || l.Hands() != last || l.Tries() != tries {
					t.Errorf("%s: %v, %d hands, %d tries", name, err, l.Hands(), l.Tries())
				}
				if l, err := open(d.again(false, 0), table); err != nil || l.Hands() != last {
					t.Errorf("%s: read back: %v", name, err)
				}
			}
		}
	}
}

// TestHandsAfterFault: with no try left, a saved fault is no way on if hands
// are missing after its own.
func TestHandsAfterFault(t *testing.T) {
	table := testTable()
	const dg = "00112233445566778899aabbccddeeff"
	lines := []string{"try", "loaded 0", "loaded 1", "loaded 3", "try", "try"}
	for hand := 1; hand <= table.Hands; hand++ {
		l, err := Open(table, chain(table, append(slices.Clone(lines), fmt.Sprintf(`fault %d 0 1 %s "trap" ""`, hand, dg))...), nil)
		if err != nil || l.Lost() != (hand < table.Hands) {
			t.Errorf("a fault in hand %d of %d: %v, lost %v", hand, table.Hands, err, l.Lost())
		}
		lines = append(lines, fmt.Sprintf("hand %d %s", hand, dg))
	}
}

// TestNoTriesLeft: a table that used its three tries is lost if it has a hand
// to play, and is finished by a replay if it has none.
func TestNoTriesLeft(t *testing.T) {
	w := newWorld(t, 1)
	d := &disk{}
	if err := w.run(d); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, l := range d.lines {
		bodies = append(bodies, l.Text)
	}
	last := len(bodies) - 1
	bodies = slices.Insert(bodies, last, "try", "try") // cut off twice in the last hand
	d = &disk{lines: chain(w.table, bodies...)}
	if l, err := open(d.again(false, 0), w.table); err != nil || l.Lost() || l.Tries() != MaxTries {
		t.Errorf("every hand saved: %v", err)
	}
	if err := w.run(d); err != nil {
		t.Errorf("every hand saved: %v", err)
	}
	l, err := Open(w.table, chain(w.table, bodies[:len(bodies)-1]...), nil)
	if err != nil || !l.Lost() {
		t.Fatalf("a hand to play: %v", err)
	}
	if _, _, err := l.Load(0); !errors.Is(err, ErrNoTries) {
		t.Errorf("a hand to play: %v", err)
	}
}

// TestOutOfOrder makes each call where it can't come.
func TestOutOfOrder(t *testing.T) {
	table := testTable()
	for name, call := range map[string]func(*Log) error{
		"loaded":          func(l *Log) error { return l.Loaded(0, Cost{}) },
		"load failed":     func(l *Log) error { return l.LoadFailed(0, "", "") },
		"load a stand-in": func(l *Log) error { _, _, err := l.Load(2); return err },
		"load nobody":     func(l *Log) error { _, _, err := l.Load(4); return err },
		"deal":            func(l *Log) error { return l.Deal(1, 0, nil, nil) },
		"ask":             func(l *Log) error { _, err := l.Ask(0); return err },
		"fault":           func(l *Log) error { return l.Fault(0, "", "") },
		"answer":          func(l *Log) error { return l.Answer(0, sdk.Action{}, Cost{}) },
		"end":             func(l *Log) error { return l.End(nil, nil) },
		"restart":         func(l *Log) error { return l.Restart(0, true) },
	} {
		d := &disk{}
		l, err := open(d, table)
		if err != nil {
			t.Fatal(err)
		}
		if call(l) == nil || l.Deal(1, 0, nil, nil) == nil || len(d.lines) != 0 {
			t.Errorf("%s was let through", name)
		}
	}
}

const format1 = `1 74b1af9659e8abe3 try
2 2f70544d345ca774 judged 0
3 5f3a3f59aa547a95 loaded 0
4 fafaacab2c986b8d fault 0 1 0 e1a01bc40c2df829fd3e12a6145572a7 "exit" "code \"2\"\n"
5 5c2285561c6dcc22 loaded 3
6 7a0cd9d8f7ba5b95 fault 1 0 1 0048f34831189cbc8f79c639c2082385 "decision fuel" "used it up"
7 930cd975a661bd99 hand 1 be82289dab935168592de1d08d02b41b
`

// TestFormat pins the lines and the digest of a small table. If it fails,
// a log of the last release can't be read as it was meant: raise play.PlayFormat.
func TestFormat(t *testing.T) {
	d := &disk{}
	table := testTable()
	table.Hands = 1
	l, err := open(d, table)
	if err != nil {
		t.Fatal(err)
	}
	l.Load(0)
	l.Restart(0, true)
	l.Loaded(0, Cost{Fuel: 5})
	l.Load(1)
	l.LoadFailed(1, "exit", "code \"2\"\n")
	l.Load(3)
	l.Loaded(3, Cost{Fuel: 6})
	l.Deal(1, 2, []engine.Card{1, 51}, []int{20000, 19900})
	l.Ask(3)
	l.Answer(3, sdk.Action{Kind: sdk.Raise, To: 300}, Cost{Fuel: 9, Illegal: true, Error: true})
	l.Ask(0)
	l.Fault(0, "decision fuel", "used it up")
	l.Answer(0, sdk.Action{Kind: sdk.Fold}, Cost{})
	l.End([]int{1, 2}, []int{0, 3})
	if text(d.lines) != format1 {
		t.Errorf("the log is now\n%s", text(d.lines))
	}
}
