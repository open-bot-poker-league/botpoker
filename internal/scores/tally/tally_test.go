package tally

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// deal is one hand of the fixture: its button, whether it reached a
// showdown, each chair's net in chips and the moves; a chair that has a
// fold folded. Chair c is entry c, but for those in entry.
type deal struct {
	table, button int
	showdown      bool
	nets          [6]int
	moves         []session.Event
	entry         map[int]int // chair: its entry, when not the chair's own
}

// Moves, as (chair, street) pairs.
func fold(c, s int) session.Event  { return session.Event{Seat: c, Round: s, Kind: "fold"} }
func call(c, s int) session.Event  { return session.Event{Seat: c, Round: s, Kind: "call"} }
func check(c, s int) session.Event { return session.Event{Seat: c, Round: s, Kind: "check"} }
func bet(c, s int) session.Event   { return session.Event{Seat: c, Round: s, Kind: "bet"} }
func raise(c, s int) session.Event { return session.Event{Seat: c, Round: s, Kind: "raise"} }

// fixture is two tables, each seating the bots a to f in chairs 0 to 5;
// the challenger, a, is chair 0 (entry 0) at both.
//
// Table 1, seven hands; the challenger's net, where it sat and how:
//
//	1  0     BTN  a free fold before the flop          lost without a showdown
//	2  -50   SB   folds its small blind                lost without
//	3  +150  BB   everyone folds to it                 won without
//	4  +1000 UTG  raises, c-bets, wins at a showdown   won at
//	5  -600  HJ   calls a raise and a c-bet, loses     lost at
//	6  0     CO   calls, splits a pot even             lost at
//	7  -200  BTN  calls a raise, folds to the c-bet    lost without
//
// Its net there is +300; d's is +400, so it ranks 2nd.
//
// Table 2, two hands: +500 (BTN), b folding to its c-bet on the flop;
// then 0 (CO), a free fold, while f wins +500 at a showdown against b and
// entry 6, a stand-in who sat in d's chair for that hand and won +1,000. That
// is the chair's, so d's place is 1st, and a and f tie at +500 and share 2nd.
// The stand-in is no opponent.
var fixture = []deal{
	{table: 1, button: 0, nets: [6]int{0, -50, 50}, moves: []session.Event{fold(3, 0), fold(4, 0), fold(5, 0), fold(0, 0), fold(1, 0)}},
	{table: 1, button: 5, nets: [6]int{-50, 0, 50}, moves: []session.Event{fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0), fold(0, 0)}},
	{table: 1, button: 4, nets: [6]int{150, -50, -100}, moves: []session.Event{fold(1, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0)}},
	{table: 1, button: 3, showdown: true, nets: [6]int{1000, -1000}, moves: []session.Event{
		raise(0, 0), call(1, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0), check(1, 1), bet(0, 1), call(1, 1)}},
	{table: 1, button: 2, showdown: true, nets: [6]int{-600, 600}, moves: []session.Event{
		raise(1, 0), call(0, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0), bet(1, 1), call(0, 1)}},
	{table: 1, button: 1, showdown: true, nets: [6]int{0, 0}, moves: []session.Event{
		call(0, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0), check(1, 0), bet(0, 1), call(1, 1)}},
	{table: 1, button: 0, showdown: true, nets: [6]int{-200, 0, 0, 400, -200}, moves: []session.Event{
		raise(3, 0), call(4, 0), fold(5, 0), call(0, 0), fold(1, 0), fold(2, 0), bet(3, 1), fold(0, 1), call(4, 1)}},
	{table: 2, button: 0, nets: [6]int{500, -500}, moves: []session.Event{
		raise(0, 0), call(1, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0), check(1, 1), bet(0, 1), fold(1, 1)}},
	{table: 2, button: 1, showdown: true, nets: [6]int{0, -1500, 0, 1000, 0, 500}, entry: map[int]int{3: 6}, moves: []session.Event{
		fold(0, 0), fold(2, 0), fold(4, 0), call(1, 0), call(3, 0), call(5, 0)}},
}

// bots are each table's bots, a to f.
var bots = [][]string{{"a", "b", "c", "d", "e", "f"}, {"a", "b", "c", "d", "e", "f"}}

// write writes hands to a new session.sqlite in dir, the challenger in chair 0.
func write(t *testing.T, dir string, hands []deal) string {
	t.Helper()
	path := filepath.Join(dir, "session.sqlite")
	d, err := sessiondb.Create(path, sessiondb.Session{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var six []sessiondb.Bot
	for i := range 6 {
		six = append(six, sessiondb.Bot{Name: fmt.Sprint("bot ", i)})
	}
	count := map[int]int{}
	for _, h := range hands {
		count[h.table]++
	}
	var tables []sessiondb.Table
	for n := range count {
		tables = append(tables, sessiondb.Table{Table: n, Hands: 1000, Chairs: []int{0, 1, 2, 3, 4, 5}})
	}
	if err := d.Prepare(1, six, tables); err != nil {
		t.Fatal(err)
	}
	clear(count)
	for _, h := range hands {
		count[h.table]++
		l := session.HandLine{Table: h.table, Hand: count[h.table], Button: h.button, Showdown: h.showdown, Events: h.moves}
		for c, net := range h.nets {
			e := c
			if x, ok := h.entry[c]; ok {
				e = x
			}
			folded := false
			for _, m := range h.moves {
				folded = folded || m.Seat == c && m.Kind == "fold"
			}
			put := 100 // what a seat put in, won back with its net
			l.Seats = append(l.Seats, session.HandSeat{Chair: c, Entry: e, Name: fmt.Sprint("bot ", e), Put: put, Won: put + net, Folded: folded})
		}
		if err := d.SaveHand(tablelog.Line{Seq: l.Hand}, l); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// share is a part's bb/100 and SE2 worked the long way: the challenger's
// net in each of n hands, 0 in the hands not in the part.
func share(n int, nets ...int) (bb100, se float64) {
	xs := make([]float64, n)
	for i, x := range nets {
		xs[i] = float64(x)
	}
	var m float64
	for _, x := range xs {
		m += x
	}
	m /= float64(n)
	var v float64
	for _, x := range xs {
		v += (x - m) * (x - m)
	}
	return m, 2 * math.Sqrt(v/float64(n-1)/float64(n)) // at a 100-chip big blind, a hand's chips are its bb/100
}

// count is n of of.
func count(n, of int) scores.Count { return scores.Count{N: n, Of: of} }

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*max(1, math.Abs(b)) }

func TestTheFixture(t *testing.T) {
	s, err := Read(write(t, t.TempDir(), fixture), bots)
	if err != nil {
		t.Fatal(err)
	}
	if s.Hands != 9 {
		t.Fatalf("%d hands", s.Hands)
	}
	for i, want := range []struct {
		hands int
		nets  []int
	}{
		{2, []int{150, 500}},        // won without a showdown
		{4, []int{0, -50, -200, 0}}, // lost without
		{1, []int{1000}},            // won at a showdown
		{2, []int{-600, 0}},         // lost at
	} {
		got := s.Split.Parts()[i]
		var chips int64
		for _, x := range want.nets {
			chips += int64(x)
		}
		bb, se := share(9, want.nets...)
		if len(want.nets) < 2 {
			se = 0 // one hand doesn't say how far the next would be
		}
		if got.Hands != want.hands || got.Chips != chips || !near(got.BB100, bb) || !near(got.SE2, se) {
			t.Errorf("part %d: %+v, want %d hands, %d chips, %v ± %v", i, got, want.hands, chips, bb, se)
		}
	}
	bb1, se1 := share(7, 0, -50, 150, 1000, -600, 0, -200)
	bb2, se2 := share(2, 500, 0)
	for i, want := range []scores.Table{
		{Table: 1, Hands: 7, Chips: 300, BB100: bb1, SE2: se1, Rank: 2},
		{Table: 2, Hands: 2, Chips: 500, BB100: bb2, SE2: se2, Rank: 2},
	} {
		got := s.Tables[i]
		if got.Table != want.Table || got.Hands != want.Hands || got.Chips != want.Chips || got.Rank != want.Rank ||
			!near(got.BB100, want.BB100) || !near(got.SE2, want.SE2) {
			t.Errorf("table %d: %+v, want %+v", i+1, got, want)
		}
	}
	if want := (scores.Rank{Mean: 2, Of: 6, Tables: 2}); !near(s.Rank.Mean, want.Mean) || !near(s.Rank.SE2, want.SE2) ||
		s.Rank.Of != want.Of || s.Rank.Tables != want.Tables {
		t.Errorf("rank %+v, want %+v", s.Rank, want)
	}
	for i, want := range []struct {
		hands int
		nets  []int
	}{
		{3, []int{0, -50, 0}},     // folded before the flop
		{1, []int{-200}},          // on the flop
		{0, nil},                  // on the turn
		{0, nil},                  // on the river
		{2, []int{150, 500}},      // everyone else folded
		{3, []int{1000, -600, 0}}, // a showdown
	} {
		got := s.Endings.Parts()[i]
		var chips int64
		for _, x := range want.nets {
			chips += int64(x)
		}
		bb, se := share(9, want.nets...)
		if len(want.nets) < 2 {
			se = 0 // one hand doesn't say how far the next would be
		}
		if got.Hands != want.hands || got.Chips != chips || !near(got.BB100, bb) || !near(got.SE2, se) {
			t.Errorf("ending %d: %+v, want %d hands, %d chips, %v ± %v", i, got, want.hands, chips, bb, se)
		}
	}
	for i, nets := range [][]int{{0, -200, 500}, {-50}, {150}, {1000}, {-600}, {0, 0}} { // BTN to CO
		got := s.Positions.Nets()[i]
		var chips int64
		for _, x := range nets {
			chips += int64(x)
		}
		bb, se := share(len(nets), nets...)
		if len(nets) == 1 {
			se = 0
		}
		if got.Hands != len(nets) || got.Chips != chips || !near(got.BB100, bb) || !near(got.SE2, se) {
			t.Errorf("position %d: %+v, want %v", i, got, nets)
		}
	}
	if want := (scores.Style{VPIP: count(5, 9), PFR: count(2, 9), CBet: count(2, 2), FoldToCBet: count(1, 2)}); s.Style != want {
		t.Errorf("style %+v, want %+v", s.Style, want)
	}
	// a's chips from b, hand by hand: b's 50 of the 150 a won in hand 3,
	// 1,000 in hand 4, -600 in hand 5, and 500 at table 2.
	bbB, seB := share(9, 0, 0, 50, 1000, -600, 0, 0, 500, 0)
	wantOpponents := []struct {
		fp    string
		own   []int
		style scores.Style
		you   float64 // chips
	}{
		{"b", []int{-50, 0, -50, -1000, 600, 0, 0, -500, -1500}, scores.Style{VPIP: count(4, 9), PFR: count(1, 9), CBet: count(1, 1), FoldToCBet: count(1, 2)}, 950},
		{"c", []int{50, 50, -100, 0, 0, 0, 0, 0, 0}, scores.Style{VPIP: count(0, 9), PFR: count(0, 9)}, 50},
		{"d", []int{0, 0, 0, 0, 0, 0, 400, 0}, scores.Style{VPIP: count(1, 8), PFR: count(1, 8), CBet: count(1, 1)}, -200},
		{"e", []int{0, 0, 0, 0, 0, 0, -200, 0, 0}, scores.Style{VPIP: count(1, 9), PFR: count(0, 9), FoldToCBet: count(0, 1)}, 0},
		{"f", []int{0, 0, 0, 0, 0, 0, 0, 0, 500}, scores.Style{VPIP: count(1, 9), PFR: count(0, 9)}, 0},
	}
	if len(s.Opponents) != len(wantOpponents) {
		t.Fatalf("%d opponents: %+v", len(s.Opponents), s.Opponents)
	}
	var flows float64
	for i, w := range wantOpponents {
		got := s.Opponents[i]
		var chips int64
		for _, x := range w.own {
			chips += int64(x)
		}
		bb, se := share(len(w.own), w.own...)
		if got.Fingerprint != w.fp || got.Own.Hands != len(w.own) || got.Own.Chips != chips || !near(got.Own.BB100, bb) || !near(got.Own.SE2, se) ||
			got.Style != w.style || !near(got.You.Chips, w.you) {
			t.Errorf("opponent %d: %+v, want %+v", i, got, w)
		}
		flows += got.You.Chips
	}
	if b := s.Opponents[0].You; !near(b.BB100, bbB) || !near(b.SE2, seB) {
		t.Errorf("a from b: %+v, want %v ± %v", b, bbB, seB)
	}
	if !near(flows, 800) {
		t.Errorf("the opponents' chips add up to %v, not a's net, 800", flows)
	}
}

// The c-bet rules, one case each.
func TestStyleRules(t *testing.T) {
	ev := func(c, s int, kind string) Action { return Action{Street: s, Chair: c, Kind: kind} }
	for name, c := range map[string]struct {
		acts          []Action
		chance, cbet  int
		faced, folded []int
	}{
		"no raise before the flop": {[]Action{ev(1, 0, "call"), ev(2, 0, "check"), ev(1, 1, "bet")}, -1, -1, nil, nil},
		"bet into the raiser":      {[]Action{ev(1, 0, "raise"), ev(2, 0, "call"), ev(2, 1, "bet"), ev(1, 1, "call")}, -1, -1, nil, nil},
		"the raiser checks":        {[]Action{ev(1, 0, "raise"), ev(2, 0, "call"), ev(2, 1, "check"), ev(1, 1, "check")}, 1, -1, nil, nil},
		"the raiser never acts":    {[]Action{ev(1, 0, "raise"), ev(2, 0, "call"), ev(1, 0, "fold")}, -1, -1, nil, nil},
		"a c-bet, a raise after": {[]Action{ev(1, 0, "raise"), ev(2, 0, "call"), ev(3, 0, "call"), ev(4, 0, "call"),
			ev(1, 1, "bet"), ev(2, 1, "fold"), ev(3, 1, "raise"), ev(4, 1, "fold")}, 1, 1, []int{2, 3}, []int{2}},
		"the last raise is the raiser's": {[]Action{ev(1, 0, "raise"), ev(2, 0, "raise"), ev(1, 0, "call"), ev(1, 1, "check"),
			ev(2, 1, "bet"), ev(1, 1, "fold")}, 2, 2, []int{1}, []int{1}},
	} {
		h := styleOf(c.acts)
		var faced, folded []int
		for chair := range 6 {
			if h.fcbChances[chair] {
				faced = append(faced, chair)
			}
			if h.fcb[chair] {
				folded = append(folded, chair)
			}
		}
		if h.cbetChance != c.chance || h.cbet != c.cbet || fmt.Sprint(faced) != fmt.Sprint(c.faced) || fmt.Sprint(folded) != fmt.Sprint(c.folded) {
			t.Errorf("%s: chance %d, c-bet %d, faced %v, folded %v; want %d, %d, %v, %v", name, h.cbetChance, h.cbet, faced, folded,
				c.chance, c.cbet, c.faced, c.folded)
		}
	}
}

// A loser's chips are shared among the winners by what each won: a won
// 300 and b 100 of c's 400, so 300 of a's came from c and none from b; then
// b and c won 100 and 300 of a's 400, so a's loss was 100 to b and 300 to c.
func TestYouVsItSharesALoss(t *testing.T) {
	s, err := Read(write(t, t.TempDir(), []deal{
		{table: 1, showdown: true, nets: [6]int{300, 100, -400}},
		{table: 1, showdown: true, nets: [6]int{-400, 100, 300}},
	}), bots[:1])
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{-100, 0} { // b, c
		if got := s.Opponents[i].You.Chips; !near(got, want) {
			t.Errorf("a from %s: %v chips, want %v", s.Opponents[i].Fingerprint, got, want)
		}
	}
}

// A run stopped before its first deal leaves a database with no hands:
// its scores are of no hands, at each of its tables.
func TestNoHands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.sqlite")
	d, err := sessiondb.Create(path, sessiondb.Session{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Read(path, [][]string{{"a", "b", "c", "d", "e", "f"}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Hands != 0 || len(s.Tables) != 1 || s.Tables[0] != (scores.Table{Table: 1}) || s.Rank != (scores.Rank{Of: 6}) {
		t.Fatalf("%+v", s)
	}
}

// A database with hands at a table the run doesn't have is refused, and
// one that isn't there is not made.
func TestRefuses(t *testing.T) {
	path := write(t, t.TempDir(), fixture)
	if _, err := Read(path, bots[:1]); err == nil {
		t.Error("hands at table 2 of 1: read")
	}
	gone := filepath.Join(t.TempDir(), "gone.sqlite")
	if _, err := Read(gone, bots); err == nil {
		t.Error("no database: read")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("reading made %s: %v", gone, err)
	}
}

// A database that isn't botpoker's own work is refused, and stops nothing.
func TestRefusesASeatOfNoEntry(t *testing.T) {
	path := write(t, t.TempDir(), fixture)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE seats SET entry = -1 WHERE table_no = 1 AND hand = 1 AND chair = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path, bots); err == nil || !strings.Contains(err.Error(), "table 1, hand 1: entry -1, not one of the run's bots") {
		t.Errorf("%v", err)
	}
}

// The challenger has to be one of the table's first entries, not a stand-in.
func TestRefusesAChallengerPastTheBots(t *testing.T) {
	t.Parallel()
	path := write(t, t.TempDir(), fixture[:1])
	if _, err := Tables(path, bots[:1]); err != nil {
		t.Fatalf("intact table: %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE chairs SET chair=6 WHERE table_no=1 AND bot=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := Tables(path, bots[:1]); err == nil || !strings.Contains(err.Error(), "table 1: the challenger is entry 6 of 6 bots") {
		t.Fatalf("challenger past the bots: %v", err)
	}
}

// ReferenceEnv names a folder holding a real run's session.sqlite and its
// scores.json, worked out apart from this package (from the challenger's
// fold actions and aar.py's ranks): the push tier checks Read against it.
const ReferenceEnv = "OBPL_SCORES_REFERENCE"

func TestTheReferenceRun(t *testing.T) {
	testtier.Push(t)
	dir := os.Getenv(ReferenceEnv)
	if dir == "" {
		t.Fatalf("%s is not set: it names the folder of the reference run (session.sqlite, results.json, scores.json)", ReferenceEnv)
	}
	var want scores.Scores
	var run struct {
		Tables []struct{ Bots []string }
	}
	for name, v := range map[string]any{"scores.json": &want, "results.json": &run} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	tables := make([][]string, len(run.Tables))
	for i, tb := range run.Tables {
		tables[i] = tb.Bots
	}
	got, err := Read(filepath.Join(dir, "session.sqlite"), tables)
	if err != nil {
		t.Fatal(err)
	}
	if got.Hands != want.Hands || len(got.Tables) != len(want.Tables) || len(got.Opponents) != len(want.Opponents) {
		t.Fatalf("%d hands at %d tables, %d opponents; want %d, %d, %d", got.Hands, len(got.Tables), len(got.Opponents),
			want.Hands, len(want.Tables), len(want.Opponents))
	}
	same := func(what string, g, w scores.Part) {
		if g.Hands != w.Hands || g.Chips != w.Chips || !near(g.BB100, w.BB100) || !near(g.SE2, w.SE2) {
			t.Errorf("%s: %+v, want %+v", what, g, w)
		}
	}
	for i, w := range want.Split.Parts() {
		same(fmt.Sprint("part ", i), got.Split.Parts()[i], w)
	}
	for i, w := range want.Endings.Parts() {
		same(fmt.Sprint("ending ", i), got.Endings.Parts()[i], w)
	}
	for i, w := range want.Positions.Nets() {
		same(fmt.Sprint("position ", i), scores.Part(got.Positions.Nets()[i]), scores.Part(w))
	}
	for i, w := range want.Tables {
		g := got.Tables[i]
		if g.Table != w.Table || g.Rank != w.Rank {
			t.Errorf("table %d: %+v, want %+v", i+1, g, w)
		}
		same(fmt.Sprint("table ", i+1), scores.Part{Hands: g.Hands, Chips: g.Chips, BB100: g.BB100, SE2: g.SE2}, scores.Part{Hands: w.Hands, Chips: w.Chips, BB100: w.BB100, SE2: w.SE2})
	}
	if !near(got.Rank.Mean, want.Rank.Mean) || !near(got.Rank.SE2, want.Rank.SE2) || got.Rank.Of != want.Rank.Of || got.Rank.Tables != want.Rank.Tables {
		t.Errorf("rank %+v, want %+v", got.Rank, want.Rank)
	}
	if got.Style != want.Style {
		t.Errorf("style %+v, want %+v", got.Style, want.Style)
	}
	for i, w := range want.Opponents {
		g := got.Opponents[i]
		same(w.Fingerprint, scores.Part(g.Own), scores.Part(w.Own))
		if g.Fingerprint != w.Fingerprint || g.Style != w.Style || !near(g.You.Chips, w.You.Chips) || !near(g.You.BB100, w.You.BB100) || !near(g.You.SE2, w.You.SE2) {
			t.Errorf("opponent %d: %+v, want %+v", i, g, w)
		}
	}
}

// A challenger that stood up (it faulted, and a stand-in, entry 7, plays
// its chair) is scored on its own hands: the stand-in's are left out, but for
// the chair's place at the table.
func TestAChallengerThatStoodUp(t *testing.T) {
	hands := []deal{
		{table: 1, button: 0, nets: [6]int{300, -300}, moves: []session.Event{raise(0, 0), fold(1, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0)}},
		{table: 1, button: 1, nets: [6]int{-100, 100}, moves: []session.Event{fold(0, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0)}},
		{table: 1, button: 2, nets: [6]int{-50, 50}, entry: map[int]int{0: 7}, moves: []session.Event{fold(0, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0)}},
		{table: 1, button: 3, nets: [6]int{-400, 400}, entry: map[int]int{0: 7}, moves: []session.Event{fold(0, 0), fold(2, 0), fold(3, 0), fold(4, 0), fold(5, 0)}},
	}
	s, err := Read(write(t, t.TempDir(), hands), [][]string{bots[0]})
	if err != nil {
		t.Fatal(err)
	}
	if s.Hands != 2 || s.Tables[0].Hands != 2 || s.Tables[0].Chips != 200 {
		t.Fatalf("%d hands, table %+v", s.Hands, s.Tables[0])
	}
	if s.Tables[0].Rank != 6 { // its own chips would be the most, its chair's are the fewest
		t.Errorf("rank %d", s.Tables[0].Rank)
	}
}
