package rules

import (
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Every rule in every book in the tree can take part in a decision, and
// every modifier can change one. Players making random moves reach the spots, some of which
// the book's own play never would.
func TestEveryBookRuleCanFire(t *testing.T) {
	books, _ := filepath.Glob("../../starterbots/*/book.yaml")
	if len(books) == 0 {
		t.Fatal("no books found")
	}
	for _, f := range books {
		b, err := Parse(f, []byte(readFile(t, f)))
		if err != nil {
			t.Fatal(err)
		}
		b.EquitySamples = 20 // the cards don't matter much here; the time does
		waiting := map[*Rule]bool{}
		for _, r := range b.Rules {
			waiting[r] = true
		}
		rng := rand.New(rand.NewPCG(1, 2))
		for hand := 0; hand < 200_000 && len(waiting) > 0; hand++ {
			randomHand(t, rng, hand, func(s sdk.State, st *Stats) {
				d := b.Decide(NewSpot(s, b, st))
				for _, c := range d.Parts {
					if c.Rule.Kind != Modifier || changes(c.Rule, d.Mix) {
						delete(waiting, c.Rule)
					}
				}
			})
		}
		for _, r := range b.Rules {
			if waiting[r] {
				t.Errorf("%s:%d: rule %q never took part", f, r.Line, r.Name)
			}
		}
	}
}

// changes reports whether modifier r's factors move a mix: they aren't
// the same for all of its actions.
func changes(r *Rule, mix []Leaf) bool {
	factor := func(l Leaf) float64 {
		if f, ok := r.Adjust[l.row.Action]; ok {
			return f
		}
		return 1
	}
	return slices.ContainsFunc(mix, func(l Leaf) bool { return factor(l) != factor(mix[0]) })
}

// randomHand deals a six-seat hand, plays it with random moves and shows
// each decision, with made-up counts for every chair.
func randomHand(t *testing.T, rng *rand.Rand, hand int, show func(sdk.State, *Stats)) {
	t.Helper()
	st := NewStats()
	for seat := range 6 {
		for _, stat := range sortedKeys(statNames) {
			st.chair(seat).stat[stat] = &Count{Yes: rng.IntN(1001), Of: 1000}
		}
	}
	deck := make([]engine.Card, 52)
	for i, c := range rng.Perm(52) {
		deck[i] = engine.Card(c)
	}
	h, err := engine.NewRingHand([]int{20000, 20000, 20000, 20000, 20000, 20000}, hand%6, 50, 100, deck[:engine.RingCards(6)])
	if err != nil {
		t.Fatal(err)
	}
	for !h.Over() {
		s := sdk.RingState(h, hand, h.ToAct(), 100, rng)
		show(s, st)
		a := s.CheckOrCall()
		switch x := rng.Float64(); {
		case x < 0.3 && !s.Legal.Check:
			a = sdk.Action{Kind: sdk.Fold}
		case x > 0.7 && s.Legal.CanRaise():
			a = s.RaiseTo(s.Legal.MinTo + rng.IntN(s.Pot+1))
		}
		if err := sdk.PlayRing(h, a); err != nil {
			t.Fatal(err)
		}
	}
}

// Bass's rules against a player who folds to c-bets, and against a
// station, work where they were written for: he raised, one player called,
// and it is his turn to bet.
func TestBassReadsTheCaller(t *testing.T) {
	b, err := Parse("book.yaml", []byte(readFile(t, "../../starterbots/bass/book.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	// UTG opens, the BB calls and checks a dry flop.
	decide := func(hole, board, stat string) *Decision {
		s := spotAfter(t, "r250 f f f f c k").State
		s.Hole, s.Board = holeCards(t, hole), parseCards(t, board)
		st := NewStats()
		if stat != "" {
			for range 40 {
				st.count(2, stat, true)
			}
		}
		return b.Decide(NewSpot(s, b, st))
	}
	for _, c := range []struct{ stat, rule string }{
		{"fold_to_cbet", "cbet folders"},
		{"vpip", "no bluffs vs stations"},
	} {
		took := func(d *Decision) bool {
			return slices.ContainsFunc(d.Parts, func(p Contribution) bool { return p.Rule.Name == c.rule })
		}
		if d := decide("Jh Th", "Kc 7d 2s", ""); took(d) {
			t.Errorf("%s took part against a player not seen before:\n%s", c.rule, d)
		}
		if d := decide("Jh Th", "Kc 7d 2s", c.stat); !took(d) {
			t.Errorf("%s did not take part:\n%s", c.rule, d)
		}
	}
}
