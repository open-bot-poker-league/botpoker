package tally

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/ranking"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
)

// tables are n tables of made-up hands, their bots in other seats at each and
// the challenger, bot 0, in other chairs. Some hold no hand, at some a stand-in
// takes a chair, the challenger's too.
func tables(t *testing.T, n int) []*Table {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	var ts []*Table
	for k := range n {
		x := &Table{N: k + 1, BigBlind: 100, Challenger: r.IntN(6), Bots: make([]string, 6)}
		for i, c := range r.Perm(5) {
			x.Bots[(x.Challenger+1+c)%6] = fmt.Sprint("bot ", i+1)
		}
		x.Bots[x.Challenger] = "bot 0"
		out, from := r.IntN(12), r.IntN(40)
		for h := range []int{0, 1, 40, 60}[r.IntN(4)] {
			hand := Hand{Number: h + 1, Button: h % 6, Showdown: r.IntN(2) == 0}
			net := make([]int64, 6)
			for range 3 {
				a, b, chips := r.IntN(6), r.IntN(6), r.Int64N(30000)
				net[a], net[b] = net[a]+chips, net[b]-chips
			}
			for c := range 6 {
				s := Seat{Chair: c, Entry: c, Net: net[c], Folded: r.IntN(3) == 0}
				if c == out && h >= from {
					s.Entry = 6
				}
				hand.Seats = append(hand.Seats, s)
				kind := []string{"call", "raise"}[r.IntN(2)]
				hand.Actions = append(hand.Actions, Action{Street: 0, Chair: c, Kind: kind})
			}
			for c := range 6 {
				kind := []string{"check", "bet"}[r.IntN(2)]
				if hand.Seats[c].Folded {
					kind = "fold"
				}
				hand.Actions = append(hand.Actions, Action{Street: 1, Chair: c, Kind: kind})
			}
			if err := x.Add(hand); err != nil {
				t.Fatal(err)
			}
		}
		ts = append(ts, x)
	}
	return ts
}

// An average rank has a ± from scores.MinTables tables on.
func TestTheRanksPlusMinus(t *testing.T) {
	var ts []*Table
	for n, better := range []int{0, 5, 1, 2, 2} { // so many did better than the challenger, entry 0
		x := &Table{N: n + 1, BigBlind: 100}
		for i := range x.Seats {
			x.Seats[i] = Sums{N: 10}
			if i > 0 && i <= better {
				x.Seats[i].Sum, x.Chairs[i] = 100, 100
			}
		}
		ts = append(ts, x)
	}
	for n, want := range map[int]scores.Rank{4: {Mean: 3, Of: 6, Tables: 4}, 5: {Mean: 3, SE2: 2 * math.Sqrt(14./4/5), Of: 6, Tables: 5}} {
		s, err := Scores(ts[:n])
		if err != nil || !near(s.Rank.SE2, want.SE2) || s.Rank.Mean != want.Mean || s.Rank.Tables != want.Tables || s.Rank.Of != want.Of {
			t.Errorf("%d tables: %+v, not %+v, %v", n, s.Rank, want, err)
		}
	}
}

// The rank is the place of the table's Finish Points. Where no bot stopped, it
// is also the place by bb/100, which has a bot's own hands only.
func TestTheRankIsTheFinish(t *testing.T) {
	whole, stopped, moved := 0, 0, 0
	for _, x := range tables(t, 400) {
		own := x.Seats[x.Challenger]
		if own.N == 0 {
			continue
		}
		s, err := Scores([]*Table{x})
		if err != nil {
			t.Fatal(err)
		}
		rank := s.Tables[0].Rank
		level, points := 0, int64(0) // those of the places the chair shares
		for _, chips := range x.Chairs {
			if chips == x.Chairs[x.Challenger] {
				level++
			}
		}
		for _, p := range []int64{10, 6, 4, 3, 2, 1}[rank-1:][:level] {
			points += p
		}
		if got := ranking.FinishUnits(x.Chairs)[x.Challenger]; got*int64(level) != points*ranking.FinishScale {
			t.Errorf("table %d: rank %d, shared by %d, and %d units", x.N, rank, level, got)
		}

		byRate, all := 1, true
		for _, o := range x.Seats {
			all = all && o.N == own.N
			if o.Sum*int64(own.N) > own.Sum*int64(o.N) {
				byRate++
			}
		}
		switch {
		case !all:
			stopped++
			if rank != byRate {
				moved++
			}
		case rank != byRate:
			t.Errorf("table %d, where no bot stopped: rank %d, by bb/100 %d", x.N, rank, byRate)
		default:
			whole++
		}
	}
	if whole < 50 || stopped < 50 || moved < 10 {
		t.Errorf("%d tables where no bot stopped, %d where one did, %d of them with another place by bb/100", whole, stopped, moved)
	}
}

// Tables add up to the same scores, to the last bit, in any order and after
// they were JSON.
func TestTablesInAnyOrder(t *testing.T) {
	ts := tables(t, 20)
	want, err := Scores(ts)
	if err != nil {
		t.Fatal(err)
	}
	if want.Hands < 150 || len(want.Opponents) != 5 || len(want.Tables) != 20 || want.Rank.Tables == 20 {
		t.Fatalf("%d hands against %d, ranked at %d of %d tables: not the case meant", want.Hands, len(want.Opponents), want.Rank.Tables, len(want.Tables))
	}
	r := rand.New(rand.NewPCG(3, 4))
	for range 200 {
		var again []*Table
		for _, i := range r.Perm(len(ts)) {
			b, err := json.Marshal(ts[i])
			if err != nil {
				t.Fatal(err)
			}
			x := new(Table)
			if err := json.Unmarshal(b, x); err != nil {
				t.Fatal(err)
			}
			again = append(again, x)
		}
		got, err := Scores(again)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%v\n%+v\nwant\n%+v", err, got, want)
		}
	}
}

// A table is counted once, and tables of other blinds don't add up.
func TestTablesThatDoNotAddUp(t *testing.T) {
	ts := tables(t, 3)
	if _, err := Scores(append(ts, ts[1])); err == nil {
		t.Error("table 2 twice: added up")
	}
	ts[2].BigBlind = 50
	if _, err := Scores(ts); err == nil {
		t.Error("two big blinds: added up")
	}
	if s, err := Scores(nil); err != nil || s.Hands != 0 || s.Tables != nil {
		t.Errorf("no tables: %+v, %v", s, err)
	}
}

// A hand that the challenger folds without a fold is refused.
func TestAFoldThatIsNotThere(t *testing.T) {
	x := &Table{N: 1, BigBlind: 100, Bots: bots[0]}
	if err := x.Add(Hand{Number: 1, Seats: []Seat{{Folded: true}, {Chair: 1, Entry: 1}}, Actions: []Action{{Chair: 1, Kind: "fold"}, {Kind: "call"}}}); err == nil {
		t.Error("taken")
	}
}

// So is one with a bot in a chair that a table doesn't have.
func TestAChairThatIsNotThere(t *testing.T) {
	for _, chair := range []int{-1, 6} {
		x := &Table{N: 1, BigBlind: 100, Bots: bots[0]}
		if err := x.Add(Hand{Number: 1, Seats: []Seat{{Net: 50}, {Chair: chair, Entry: 1, Net: -50}}}); err == nil {
			t.Errorf("chair %d: taken", chair)
		}
	}
}

// Check passes what Add makes, also after it was JSON, and nothing that
// doesn't add up.
func TestCheck(t *testing.T) {
	spoils := map[string]func(x *Table){
		"no number":              func(x *Table) { x.N = 0 },
		"no big blind":           func(x *Table) { x.BigBlind = 0 },
		"five bots":              func(x *Table) { x.Bots = x.Bots[:5] },
		"no challenger":          func(x *Table) { x.Challenger = -1 },
		"a challenger past them": func(x *Table) { x.Challenger = 6 },
		"hands below zero":       func(x *Table) { x.Seats[(x.Challenger+1)%6].N = -1 },
		"chips in no hand":       func(x *Table) { x.Seats[(x.Challenger+1)%6] = Sums{Sum: 5} },
		"a square below zero":    func(x *Table) { x.Seats[(x.Challenger+1)%6].Sq = -1 },
		"a part's hand more":     func(x *Table) { x.Split[1].N++ },
		"an ending's chip more":  func(x *Table) { x.Endings[5].Sum++ },
		"a position's square":    func(x *Table) { x.Positions[2].Sq++ },
		"a part below zero":      func(x *Table) { x.Split[0].N, x.Split[1].N = -1, x.Split[1].N+x.Split[0].N+1 },
		"more done than asked":   func(x *Table) { x.Style.CBet.N = x.Style.CBet.Of + 1 },
		"asked too often":        func(x *Table) { x.Style.FoldToCBet.Of = x.Seats[x.Challenger].N + 1 },
		"asked too seldom":       func(x *Table) { x.Style.VPIP.Of--; x.Style.VPIP.N = 0 },
		"itself an opponent":     func(x *Table) { x.Opponents[0].Entry = x.Challenger },
		"an entry past them":     func(x *Table) { x.Opponents[0].Entry = 6 },
		"an entry below zero":    func(x *Table) { x.Opponents[0].Entry = -1 },
		"an opponent twice":      func(x *Table) { x.Opponents[1] = x.Opponents[0] },
		"an opponent's hands":    func(x *Table) { x.Opponents[0].Own.N++ },
		"no hand with it":        func(x *Table) { x.Opponents[0].Own, x.Opponents[0].You = Sums{}, Shares{} },
		"no number of chips":     func(x *Table) { x.Opponents[0].You.Sum = math.NaN() },
		"chips without end":      func(x *Table) { x.Opponents[0].You.Sum = math.Inf(1) },
		"no such square":         func(x *Table) { x.Opponents[0].You.Sq = math.NaN() },
		"its style":              func(x *Table) { x.Opponents[0].Style.PFR.N = -1 },
	}
	checked := 0
	for _, x := range tables(t, 30) {
		raw, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		back := func() *Table {
			y := new(Table)
			if err := json.Unmarshal(raw, y); err != nil {
				t.Fatal(err)
			}
			return y
		}
		if err := back().Check(); err != nil {
			t.Fatalf("table %d: %v", x.N, err)
		}
		if x.Seats[x.Challenger].N < 40 {
			continue
		}
		for name, spoil := range spoils {
			y := back()
			spoil(y)
			if err := y.Check(); err == nil {
				t.Errorf("table %d: %s passes", x.N, name)
			}
			checked++
		}
	}
	if checked < 5*len(spoils) {
		t.Errorf("%d checked", checked)
	}
}

// A table of which only its chairs' chips are known counts in the result and
// the ranks, and the rest is the other tables'.
func TestScoresOfATableWithNoDetails(t *testing.T) {
	ts := tables(t, 12)
	want, err := Scores(ts)
	if err != nil {
		t.Fatal(err)
	}
	n := slices.IndexFunc(ts, func(x *Table) bool { return x.Seats[x.Challenger].N > 0 })
	x := ts[n]
	others, err := Scores(slices.Concat(ts[:n], ts[n+1:]))
	if err != nil {
		t.Fatal(err)
	}
	ts[n] = &Table{N: x.N, BigBlind: x.BigBlind, Bots: x.Bots, Challenger: x.Challenger, Seats: x.Seats, Chairs: x.Chairs}
	got, err := Scores(ts)
	if err != nil || got.Hands != want.Hands || got.Rank != want.Rank || !reflect.DeepEqual(got.Tables, want.Tables) {
		t.Errorf("%v: %d hands, %+v; not %d, %+v", err, got.Hands, got.Rank, want.Hands, want.Rank)
	}
	if got.Split != others.Split || got.Endings != others.Endings || got.Positions != others.Positions || got.Style != others.Style || !reflect.DeepEqual(got.Opponents, others.Opponents) {
		t.Errorf("not what the other tables come to: %+v", got.Split)
	}
}
