package spots

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
)

// Sixteen hands of a real run, at two tables, which between them have every
// value that a Hand's fields can have but for None and a second bet faced on
// the river. hands.json is what they are, by another program than this one.
var (
	//go:embed testdata/hands.sql
	sampleSQL string
	//go:embed testdata/hands.json
	sampleJSON []byte
	//go:embed testdata/decisions.json
	sampleDecisions []byte // by hand: [street, had, did, bb from there on], ...
)

// database makes a session.sqlite with sql, and then more.
func database(t *testing.T, more ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.sqlite")
	uri, err := sqlitefile.URI(path, "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range append([]string{"BEGIN;" + sampleSQL + "COMMIT;"}, more...) {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func sampleRun() *Run {
	r := &Run{Kind: "beginner", Bot: Bot{Label: "yours", Fingerprint: "0"}}
	for i, name := range []string{"one", "two", "three", "four", "five"} {
		r.Opponents = append(r.Opponents, Bot{Label: name, Fingerprint: string(rune('1' + i))})
	}
	return r
}

// sampleSources are the sample's tables. The second seats the others in the
// opposite order.
func sampleSources(path string) []Source {
	return []Source{
		{Bots: []string{"0", "1", "2", "3", "4", "5"}, Path: path, Score: scores.Table{Table: 1, Hands: 9, Chips: -2239, Rank: 1}},
		{Bots: []string{"0", "5", "4", "3", "2", "1"}, Path: path, Score: scores.Table{Table: 2, Hands: 7, Chips: 4676, Rank: 2}},
	}
}

func read(t *testing.T, r *Run, sources []Source, keep bool) *Sums {
	t.Helper()
	sums, err := Read(context.Background(), r, 100, sources, keep)
	if err != nil {
		t.Fatal(err)
	}
	return sums
}

// asJSON is v as a reader of its JSON has it.
func asJSON(t *testing.T, v any) (out any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// near is whether two JSON values are the same but for the recorded one's
// rounding, to a hundredth.
func near(a, b any) bool {
	switch a := a.(type) {
	case float64:
		b, ok := b.(float64)
		return ok && math.Abs(a-b) < .00501
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, near)
	}
	return reflect.DeepEqual(a, b)
}

func TestSampleHands(t *testing.T) {
	r := sampleRun()
	read(t, r, sampleSources(database(t)), true)
	for _, x := range r.Tables {
		if x.Missing != "" {
			t.Fatalf("table %d: %s", x.Table, x.Missing)
		}
	}
	for i := range r.Hands { // by opponent, as recorded
		slices.SortFunc(r.Hands[i].Against, func(a, b Against) int { return a.Opponent - b.Opponent })
	}
	var want []any
	if err := json.Unmarshal(sampleJSON, &want); err != nil {
		t.Fatal(err)
	}
	got := asJSON(t, r.Hands).([]any)
	if len(got) != len(want) {
		t.Fatalf("%d hands, not %d", len(got), len(want))
	}
	for i := range want {
		if !near(got[i], want[i]) {
			t.Errorf("hand %d:\n got %v\nwant %v", i, got[i], want[i])
		}
	}
	if r.Hands[len(r.Hands)-1].Number != 7 {
		t.Errorf("the last hand is number %d of its table", r.Hands[len(r.Hands)-1].Number)
	}
}

func TestSampleDecisions(t *testing.T) {
	var want []any
	if err := json.Unmarshal(sampleDecisions, &want); err != nil {
		t.Fatal(err)
	}
	dbs := map[string]*sql.DB{}
	n := 0
	for _, src := range sampleSources(database(t)) {
		got, err := readTable(context.Background(), dbs, src, nil, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, ds := range got.decisions {
			have := []any{}
			for _, d := range ds {
				have = append(have, []any{float64(d.street), float64(d.had), float64(d.did), float64(d.chips) / 100})
			}
			if !near(have, want[n]) {
				t.Errorf("hand %d: got %v, not %v", n, have, want[n])
			}
			n++
		}
	}
	if n != len(want) {
		t.Errorf("%d hands, not %d", n, len(want))
	}
	for _, db := range dbs {
		db.Close()
	}
}

// A call and a fold on the river, with the better, the same and the worse hand.
func TestRiver(t *testing.T) {
	cards := func(s string) []engine.Card {
		c, err := parseCards(s)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, c := range []struct {
		mine, move string
		want       []River
	}{
		{"Ac Kc", call, []River{{0, 6}}}, // 2 of its own, 4 of the other's
		{"Jd Td", call, []River{{1, -2}}},
		{"Ad Qh", call, nil}, // a tie
		{"Ac Kc", fold, []River{{2, -6}}},
		{"Jd Td", fold, []River{{3, 2}}},
		{"Ad Qh", fold, nil},
		{"Ac Kc", raise, nil},
	} {
		bot := func(chair int, hole string) Seat {
			return Seat{Chair: chair, Cards: cards(hole), Start: 10000, Put: 200}
		}
		me, other := bot(0, c.mine), bot(1, "As Qc")
		r := &Record{Board: cards("Ah 9d 7c 4s 2h"), Seats: []Seat{me, other}}
		r.Moves = []Move{{tally.Action{Street: 3, Chair: 1, Kind: bet}, 200}, {tally.Action{Street: 3, Chair: 0, Kind: c.move}, 0}}
		other.Put = 400
		if c.move != fold {
			r.Moves[1].Cost, me.Put = 200, 400
		}
		if got := r.river(me, map[int]*Seat{0: &me, 1: &other}, (&table{bigBlind: 100}).share); !slices.Equal(got, c.want) {
			t.Errorf("%s with %s: %v, not %v", c.move, c.mine, got, c.want)
		}
	}
}

// A call or a fold on the river with more than one pot, the chips worked out by
// hand. The pots are of 100s; the big blind is 100.
func TestRiverPotByPot(t *testing.T) {
	const (
		best, second, worst = "Ac Kc", "As Qc", "Jd Td" // on Ah 9d 7c 4s 2h
		alsoSecond          = "Ad Qh"
	)
	type player struct {
		hole       string
		start, put int64 // put is before the river
		folded     bool
	}
	deep := func(hole string) player { return player{hole, 10000, 200, false} }
	short := func(hole string) player { return player{hole, 200, 200, false} } // all-in before the river
	for _, c := range []struct {
		name   string
		bet    int64
		mine   player
		bettor player
		others []player
		call   []River
		fold   []River
	}{
		// Main pot 600 to the short stack. Side pot 200 + 200 to the caller: 400
		// for 200.
		{"loses the main pot, wins the side pot", 200, deep(second), deep(worst), []player{short(best)}, []River{{0, 2}}, []River{{2, -2}}},
		// Who beats it for the side pot beats it for the main pot too.
		{"loses the side pot", 200, deep(second), deep(best), []player{short(worst)}, []River{{1, -2}}, []River{{3, 2}}},
		{"loses both", 200, deep(worst), deep(second), []player{short(best)}, []River{{1, -2}}, []River{{3, 2}}},
		{"wins both", 200, deep(best), deep(second), []player{short(worst)}, []River{{0, 8}}, []River{{2, -8}}},
		// Half of the 600 and all of the 400, for 200.
		{"splits the main pot, wins the side pot", 200, deep(second), deep(worst), []player{short(alsoSecond)}, []River{{0, 5}}, []River{{2, -5}}},
		// Nothing of the 600 and half of the 400, for 200: nothing won or lost.
		{"loses the main pot, splits the side pot", 200, deep(second), deep(alsoSecond), []player{short(best)}, nil, nil},
		// The same with chips of a bot that folded: 800 to the short stack, and half of
		// 200 + 200 + 200 + 400, for 200.
		{"loses the main pot, splits a side pot with more in it", 200, player{second, 10000, 400, false}, player{alsoSecond, 10000, 400, false},
			[]player{short(best), {worst, 10000, 400, true}}, []River{{0, 3}}, []River{{2, -3}}},
		{"splits both", 200, deep(second), deep(alsoSecond), []player{short("Ac Qs")}, nil, nil},
		// The 200 of a bot that folded are in the main pot: 800 of it to the short stack.
		{"with a fold", 200, deep(second), deep(worst), []player{short(best), {best, 10000, 200, true}}, []River{{0, 2}}, []River{{2, -2}}},
		// Its last 100 against a bet of 500: 200 + 200 + 200 to the short stack, and
		// 100 + 100 to it. The other 400 of the bet are no part of it. Then with the
		// best hand, against two deeper ones: 300 of each of the three, for 100.
		{"all-in itself, and wins the main pot only", 500, player{best, 300, 200, false}, deep(second), []player{{worst, 10000, 700, false}}, []River{{0, 8}}, []River{{2, -8}}},
		{"all-in itself, and the side pot isn't its to win", 500, player{second, 300, 200, false}, deep(worst), []player{short(best)}, []River{{0, 1}}, []River{{2, -1}}},
		// Three pots, up to 100, 200 and 400 each: 400 lost, 300 won and 400 won, for 200.
		{"three pots", 200, deep(second), deep(worst), []player{{best, 100, 100, false}, short(worst)}, []River{{0, 5}}, []River{{2, -5}}},
		// One yet to act can still put in the rest, so it counts for all of it.
		{"with one behind it", 200, deep(second), deep(worst), []player{deep(best)}, []River{{1, -2}}, []River{{3, 2}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, kind := range []string{call, fold} {
				r := &Record{}
				r.Board, _ = parseCards("Ah 9d 7c 4s 2h")
				at := map[int]*Seat{}
				for i, p := range append([]player{c.mine, c.bettor}, c.others...) {
					hole, err := parseCards(p.hole)
					if err != nil {
						t.Fatal(err)
					}
					at[i] = &Seat{Chair: i, Cards: hole, Start: p.start, Put: p.put, Folded: p.folded}
					if p.folded {
						r.Moves = append(r.Moves, Move{tally.Action{Street: 2, Chair: i, Kind: fold}, 0})
					}
				}
				r.Moves = append(r.Moves, Move{tally.Action{Street: 3, Chair: 1, Kind: bet}, c.bet}, Move{tally.Action{Street: 3, Kind: kind}, 0})
				at[1].Put += c.bet
				want := c.fold
				if kind == call {
					cost := min(c.bet, c.mine.start-c.mine.put)
					r.Moves[len(r.Moves)-1].Cost = cost
					at[0].Put += cost
					want = c.call
				}
				if got := r.river(*at[0], at, (&table{bigBlind: 100}).share); !slices.Equal(got, want) {
					t.Errorf("%s: %v, not %v", kind, got, want)
				}
			}
		})
	}
}

// What a call won is known once the hand is over, by what the bots behind it did.
// The bot calls 200 into 200 each of three; the big blind is 100.
func TestRiverCallWithMovesBehind(t *testing.T) {
	const best, second, worst = "Ac Kc", "As Qc", "Jd Td" // on Ah 9d 7c 4s 2h
	type act struct {
		chair int
		kind  string
		cost  int64
	}
	for _, c := range []struct {
		name  string
		holes [3]string // the bot's, the bettor's, and that of the one behind
		then  []act
		want  []River
	}{
		// 200 each of three, and 200 each of two, for 200.
		{"a better hand folds", [3]string{second, worst, best}, []act{{2, fold, 0}}, []River{{0, 8}}},
		// One 200 more.
		{"a worse hand calls", [3]string{second, worst, worst}, []act{{2, call, 200}}, []River{{0, 10}}},
		{"a better hand calls", [3]string{second, worst, best}, []act{{2, call, 200}}, []River{{1, -2}}},
		// The call lost its 200. The fold gave up the 400, 400 and 800 then in the pot.
		{"it folds to a raise", [3]string{best, second, worst}, []act{{2, raise, 600}, {1, fold, 0}, {0, fold, 0}}, []River{{1, -2}, {2, -16}}},
		// The first call: 400 each of three, for 200. The second: 800 each of two
		// and the 400 of the bettor, for 400.
		{"it calls a raise", [3]string{best, second, worst}, []act{{2, raise, 600}, {1, fold, 0}, {0, call, 400}}, []River{{0, 10}, {0, 16}}},
		{"it calls a raise and is beaten", [3]string{second, worst, best}, []act{{2, raise, 600}, {1, fold, 0}, {0, call, 400}}, []River{{1, -2}, {1, -4}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &Record{}
			r.Board, _ = parseCards("Ah 9d 7c 4s 2h")
			at := map[int]*Seat{}
			for i, hole := range c.holes {
				cards, err := parseCards(hole)
				if err != nil {
					t.Fatal(err)
				}
				at[i] = &Seat{Chair: i, Cards: cards, Start: 10000, Put: 200}
			}
			for _, a := range append([]act{{1, bet, 200}, {0, call, 200}}, c.then...) {
				r.Moves = append(r.Moves, Move{tally.Action{Street: 3, Chair: a.chair, Kind: a.kind}, a.cost})
				at[a.chair].Put += a.cost
				at[a.chair].Folded = at[a.chair].Folded || a.kind == fold
			}
			if got := r.river(*at[0], at, (&table{bigBlind: 100}).share); !slices.Equal(got, c.want) {
				t.Errorf("%v, not %v", got, c.want)
			}
		})
	}
}

// What the sums have is what the hands add up to, kept or not.
func TestSums(t *testing.T) {
	path := database(t)
	r, bare := sampleRun(), sampleRun()
	sums := read(t, r, sampleSources(path), true)
	if other := read(t, bare, sampleSources(path), false); !reflect.DeepEqual(sums, other) || len(bare.Hands) != 0 {
		t.Fatalf("not keeping the hands changes the sums, or keeps %d", len(bare.Hands))
	}
	var net float64
	n, pairs, folds := 0, 0, 0
	for _, h := range r.Hands {
		net += h.Net
		if h.Streets[1].Had == topPair {
			n++
		}
		for _, a := range h.Against {
			if a.Opponent == 1 {
				pairs++
				if a.Bluffs&ItFolded != 0 {
					folds++
				}
			}
		}
	}
	var ends float64
	for _, s := range sums.Endings {
		ends += s.Net
	}
	if sums.Hands != len(r.Hands) || math.Abs(ends-net) > 1e-9 || sums.Had[1][topPair].N != n || n == 0 ||
		sums.Opponents[1].Hands != pairs || sums.Opponents[1].ItFolded != folds || folds == 0 {
		t.Errorf("got %+v", sums)
	}
}

// A table is shown by its own hands, all of them, or not at all.
func TestATableWithoutItsHands(t *testing.T) {
	good := database(t)
	for _, c := range []struct {
		name, why string
		source    func(*Source)
	}{
		{"gone", "cut off before its hands were saved, or its folder is gone", func(s *Source) { s.Path = "" }},
		{"no such file", "can't be read", func(s *Source) { s.Path += "x" }},
		{"not a database", "can't be read", func(s *Source) {
			s.Path = filepath.Join(t.TempDir(), "x")
			os.WriteFile(s.Path, []byte("not a database, whatever its name says"), 0o600)
		}},
		{"a hand short", "hands and", func(s *Source) {
			s.Path = database(t, "DELETE FROM hands WHERE table_no=2 AND hand=7; DELETE FROM seats WHERE table_no=2 AND hand=7; DELETE FROM actions WHERE table_no=2 AND hand=7")
		}},
		{"other hands", "chips", func(s *Source) { s.Score.Chips++ }},
		{"another table's", "your bot's seat", func(s *Source) { s.Score.Table = 3 }},
		{"another big blind", "big blind of 200", func(s *Source) { s.Path = database(t, "UPDATE session SET big_blind = 200") }},
		{"in chair 6", "your bot is entry 6 of 6", func(s *Source) { s.Path = database(t, "UPDATE chairs SET chair=6 WHERE table_no=2 AND bot=0") }},
		{"in chair -1", "your bot is entry -1 of 6", func(s *Source) { s.Path = database(t, "UPDATE chairs SET chair=-1 WHERE table_no=2 AND bot=0") }},
		{"a seat in chair 6", "in chair 6", func(s *Source) {
			s.Path = database(t, "UPDATE seats SET chair=6 WHERE table_no=2 AND hand=3 AND chair=5")
		}},
		{"a seat in chair -1", "in chair -1", func(s *Source) {
			s.Path = database(t, "UPDATE seats SET chair=-1 WHERE table_no=2 AND hand=3 AND chair=5")
		}},
		{"a seat of entry -1", "hand 3: entry -1 in chair 5", func(s *Source) {
			s.Path = database(t, "UPDATE seats SET entry=-1 WHERE table_no=2 AND hand=3 AND chair=5")
		}},
		{"a seat after the last hand", "seats or moves of no hand", func(s *Source) {
			s.Path = database(t, `INSERT INTO seats SELECT table_no, 8, chair, entry, name, cards, start, stack,
				off, put, won, net, folded, all_in FROM seats WHERE table_no=2 AND hand=7 AND chair=0`)
		}},
		{"a move after the last hand", "seats or moves of no hand", func(s *Source) {
			s.Path = database(t, `INSERT INTO actions SELECT table_no, 8, n, street, chair, kind, "to",
				cost, all_in FROM actions WHERE table_no=2 AND hand=7 AND n=0`)
		}},
		{"a hand of moves", "isn't there", func(s *Source) { s.Path = database(t, "DELETE FROM hands WHERE table_no=2 AND hand=3") }},
		{"no board", "a board of", func(s *Source) { s.Path = database(t, "UPDATE hands SET board='' WHERE table_no=2") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			sources := sampleSources(good)
			c.source(&sources[1])
			r := sampleRun()
			sums := read(t, r, sources, true)
			if r.Tables[0].Missing != "" || !strings.Contains(r.Tables[1].Missing, c.why) {
				t.Errorf("got %q", r.Tables[1].Missing)
			}
			if n := sources[0].Score.Hands; sums.Hands != n || len(r.Hands) != n || r.Hands[n-1].Table != 1 {
				t.Errorf("%d and %d hands, not table 1's %d", sums.Hands, len(r.Hands), n)
			}
			if r.Result.Points != nil || r.Tables[0].Points == nil || r.Tables[1].Points != nil {
				t.Errorf("Finish Points of %v, %v and %v", r.Result.Points, r.Tables[0].Points, r.Tables[1].Points)
			}
		})
	}
}

func TestReadStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, sampleRun(), 100, sampleSources(database(t)), true); err != context.Canceled {
		t.Errorf("got %v", err)
	}
}

func TestReadOfNothing(t *testing.T) {
	r := &Run{}
	sums := read(t, r, nil, true)
	b, _ := json.Marshal(r)
	if sums.Hands != 0 || r.Result.Points != nil || strings.Contains(string(b), "null,\"names") || !strings.Contains(string(b), `"hands":[]`) || len(r.Names.Panels) == 0 {
		t.Errorf("got %s", b)
	}
}

// A stand-in for a bot that stopped is no opponent. Once the coach's own has
// stopped, the hands are no longer its, but the chair's Finish Points count
// them.
func TestStandIns(t *testing.T) {
	path := database(t,
		"UPDATE seats SET entry=6 WHERE table_no=1 AND hand>=3 AND entry=2",
		"UPDATE seats SET entry=7 WHERE table_no=1 AND hand>=6 AND entry=0",
		"UPDATE seats SET net=100000 WHERE table_no=1 AND hand=6 AND entry=7") // the stand-in wins the table
	sources := sampleSources(path)[:1]
	sources[0].Score.Hands, sources[0].Score.Chips = 5, -2006
	r := sampleRun()
	sums := read(t, r, sources, true)
	if p := r.Tables[0].Points; p == nil || *p != 10 { // with its stand-in
		t.Errorf("Finish Points of %v: %s", p, r.Tables[0].Missing)
	}
	if len(r.Hands) != 5 || sums.Opponents[1].Hands != 2 || sums.Opponents[0].Hands != 5 {
		t.Errorf("%d hands, %+v", len(r.Hands), sums.Opponents)
	}
}

func TestClear(t *testing.T) {
	for _, c := range []struct {
		n    int
		a, b float64
		want bool
	}{{200, 1, 2, true}, {198, 1, 2, false}, {200, 10, -9.9, false}, {200, -1, -2, true}, {200, 0, 0, false}, {200, -.5, -.5, true}, {0, 0, 0, false}, {1, 5, 5, false}} {
		var b figures.Bot
		for i := range c.n {
			b.Endings[0].Hand(int64([]float64{c.a, c.b}[i%2]*100), 0)
		}
		s := SumsOf(&b, 100).All
		if s.Clear() != c.want {
			t.Errorf("%d hands of %v and %v: %v ± %v is clear: %v", c.n, c.a, c.b, s.Mean(), s.SE2(), s.Clear())
		}
	}
}

// A share of a pot is rounded once, so that a page, which adds up a Hand's JSON,
// and the figures have the same.
func TestAShareIsRoundedOnce(t *testing.T) {
	tb := &table{bigBlind: 100}
	for _, chips := range []float64{1.045, 1.005, 2.675, -1.045, 100. / 3, 1e4 / 7, 0.005, 39999.995} {
		h := Hand{Position: None, First: None, Against: []Against{{From: tb.share(chips)}}, River: []River{{0, tb.share(chips)}}}
		for i := range h.Streets {
			h.Streets[i] = Street{None, None}
		}
		b := figures.Bot{Against: make([]figures.Opponent, 1)}
		count(&b, &h, 100)
		raw, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		var a []any
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatal(err)
		}
		river, from := a[7].([]any)[0].([]any)[1].(float64), a[9].([]any)[0].([]any)[1].(float64)
		want := int64(math.Round(chips * 100))
		if got := []int64{b.River[0].Net, b.Against[0].From.Net, int64(math.Round(river * 1e4)), int64(math.Round(from * 1e4))}; !slices.Equal(got, []int64{want, want, want, want}) {
			t.Errorf("%v chips: %v hundredths, not %d", chips, got, want)
		}
	}
}

func TestReadTableRefusesNonregularDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.sqlite")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	dbs := map[string]*sql.DB{}
	_, err := readTable(t.Context(), dbs, Source{Path: path}, nil, 2)
	for _, db := range dbs {
		db.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "is not a regular file") || len(dbs) != 0 {
		t.Fatalf("nonregular database: %v; %d connections registered", err, len(dbs))
	}
}

func TestReadTableChecksDatabaseSideFiles(t *testing.T) {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		t.Run(suffix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.sqlite")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path+suffix, 0o700); err != nil {
				t.Fatal(err)
			}
			dbs := map[string]*sql.DB{}
			_, err := readTable(t.Context(), dbs, Source{Path: path}, nil, 2)
			for _, db := range dbs {
				db.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "session.sqlite"+suffix) || !strings.Contains(err.Error(), "is not a regular file") || len(dbs) != 0 {
				t.Fatalf("nonregular side file: %v; %d connections registered", err, len(dbs))
			}
		})
	}
}

func TestReadFollowsDatabaseLinkAndChecksItsSideFiles(t *testing.T) {
	target := database(t)
	link := filepath.Join(t.TempDir(), "linked.sqlite")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create a symlink: %v", err)
		}
		t.Fatal(err)
	}
	sources := sampleSources(link)
	if sums := read(t, sampleRun(), sources, false); sums.Hands != 16 {
		t.Fatalf("linked database: read %d hands, want 16", sums.Hands)
	}
	if err := os.Mkdir(target+"-journal", 0o700); err != nil {
		t.Fatal(err)
	}
	run := sampleRun()
	if sums := read(t, run, sources, false); sums.Hands != 0 {
		t.Fatalf("read %d hands despite a nonregular journal", sums.Hands)
	}
	for _, table := range run.Tables {
		if !strings.Contains(table.Missing, "its hands can't be read from "+link+":") ||
			!strings.Contains(table.Missing, "linked.sqlite-journal") || strings.Contains(table.Missing, target) {
			t.Errorf("unexpected diagnostic: %q", table.Missing)
		}
	}
}
