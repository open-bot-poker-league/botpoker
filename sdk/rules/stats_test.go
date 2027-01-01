package rules

import (
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

func ev(seat int, r sdk.Round, k sdk.Kind) sdk.Event { return sdk.Event{Seat: seat, Round: r, Kind: k} }

func TestStatsCountChances(t *testing.T) {
	const hero = 0
	st := NewStats()
	pre, flop := sdk.Preflop, sdk.Flop
	// Seat 3 opens, 4 3-bets, 5 folds, 1 folds, 2 calls the 3-bet cold,
	// 3 folds to the 3-bet. Flop: 4 bets (a cbet), 2 folds.
	st.countHand([]sdk.Event{
		ev(3, pre, sdk.Raise), ev(4, pre, sdk.Raise), ev(5, pre, sdk.Fold), ev(hero, pre, sdk.Fold), ev(1, pre, sdk.Fold),
		ev(2, pre, sdk.Call), ev(3, pre, sdk.Fold),
		ev(2, flop, sdk.Check), ev(4, flop, sdk.Raise), ev(2, flop, sdk.Fold),
	}, hero)
	for _, c := range []struct {
		seat     int
		stat     string
		yes, off int
	}{
		{3, "vpip", 1, 1}, {3, "pfr", 1, 1}, {3, "limp", 0, 1}, {3, "fold_to_3bet", 1, 1}, {3, "4bet", 0, 1},
		{4, "vpip", 1, 1}, {4, "3bet", 1, 1}, {4, "cbet", 1, 1},
		{5, "vpip", 0, 1}, {5, "3bet", 0, 0}, {5, "4bet", 0, 1},
		{2, "vpip", 1, 1}, {2, "pfr", 0, 1}, {2, "4bet", 0, 1}, {2, "fold_to_cbet", 1, 1}, {2, "check_raise", 0, 1},
		{hero, "vpip", 0, 0},
	} {
		got, _ := st.Get(c.seat, c.stat)
		if got != (Count{Yes: c.yes, Of: c.off}) {
			t.Errorf("seat %d %s: %+v, want %d/%d", c.seat, c.stat, got, c.yes, c.off)
		}
	}
}

func TestStatsInferFoldsToAnUncalledBet(t *testing.T) {
	st := NewStats()
	// Hand 1: the hero (seat 0) opens to 300 with seats 1-2 still to act;
	// seat 2 has only 200 left. The next state is hand 2: nobody called.
	s := sdk.State{Hand: 1, Seat: 0, Round: sdk.Preflop, Stack: 10000, Seats: []sdk.SeatState{{Stack: 10000}, {Stack: 9950, InRound: 50}, {Stack: 100, InRound: 100}}}
	st.See(s)
	st.Acted(sdk.Action{Kind: sdk.Raise, To: 300})
	st.See(sdk.State{Hand: 2, Seats: s.Seats})
	if c, _ := st.Get(1, "vpip"); c != (Count{Yes: 0, Of: 1}) {
		t.Errorf("seat 1 vpip %+v, want 0/1 (it folded to the open)", c)
	}
	if c, _ := st.Get(2, "vpip"); c.Of != 0 {
		t.Errorf("seat 2 vpip %+v, want no chance counted: it could only have called all-in", c)
	}
	if _, hands := st.Get(1, "vpip"); hands != 1 {
		t.Errorf("seat 1 seen in %d hands, want 1", hands)
	}
}

func TestStatsInferOnlyFromABetThatCouldBeCalled(t *testing.T) {
	// The hero (seat 0) opened, seat 1 called; on the flop seat 1 checks and
	// the hero bets. If the next state is a new hand, seat 1 folded to the
	// cbet, unless the bet was all-in (a call ends the hand too) or on the
	// river.
	hist := []sdk.Event{ev(0, sdk.Preflop, sdk.Raise), ev(1, sdk.Preflop, sdk.Call), ev(1, sdk.Flop, sdk.Check)}
	seats := []sdk.SeatState{{Stack: 9750}, {Stack: 19750}} // seat 1 covers the hero
	for _, c := range []struct {
		name  string
		round sdk.Round
		to    int
		want  Count
	}{
		{"a cbet", sdk.Flop, 300, Count{Yes: 1, Of: 1}},
		{"an all-in cbet", sdk.Flop, 9750, Count{}},
	} {
		st := NewStats()
		st.See(sdk.State{Hand: 1, Round: c.round, Stack: 9750, Seats: seats, History: hist})
		st.Acted(sdk.Action{Kind: sdk.Raise, To: c.to})
		st.See(sdk.State{Hand: 2, Seats: seats})
		if got, _ := st.Get(1, "fold_to_cbet"); got != c.want {
			t.Errorf("%s: seat 1 fold_to_cbet %+v, want %+v", c.name, got, c.want)
		}
	}
}

// end is a hand that ended with these moves at a table of seats chairs.
func end(hand, seats int, events ...sdk.Event) sdk.HandEnd {
	return sdk.HandEnd{Hand: hand, History: events, Seats: make([]sdk.SeatEnd, seats)}
}

func TestStatsCountWhatHappenedAfterTheBotsLastMove(t *testing.T) {
	// Hand 1: seat 3 opens, seat 4 calls, the hero (seat 0) folds; on the
	// flop seat 3 bets and seat 4 folds. The bot saw only up to its fold;
	// hand 2's State shows the rest.
	pre, flop := sdk.Preflop, sdk.Flop
	seen := []sdk.Event{ev(3, pre, sdk.Raise), ev(4, pre, sdk.Call)}
	all := append(slices.Clone(seen), ev(0, pre, sdk.Fold), ev(3, flop, sdk.Raise), ev(4, flop, sdk.Fold))
	st := NewStats()
	st.See(sdk.State{Hand: 1, Seats: make([]sdk.SeatState, 6), History: seen})
	st.Acted(sdk.Action{Kind: sdk.Fold})
	st.See(sdk.State{Hand: 2, Seats: make([]sdk.SeatState, 6), Ended: []sdk.HandEnd{end(1, 6, all...)}})
	for _, c := range []struct {
		seat int
		stat string
		want Count
	}{
		{3, "cbet", Count{Yes: 1, Of: 1}}, {4, "fold_to_cbet", Count{Yes: 1, Of: 1}}, {4, "3bet", Count{Of: 1}},
	} {
		if got, _ := st.Get(c.seat, c.stat); got != c.want {
			t.Errorf("seat %d %s: %+v, want %+v", c.seat, c.stat, got, c.want)
		}
	}
}

func TestStatsCountEachEndedHandOnce(t *testing.T) {
	// The hero (seat 0) raises in hand 1 and the others fold, so that what
	// it saw would infer their folds too; it has no decision in hand 2
	// (folded to its big blind); in hand 3 it is shown hands 1 and 2 at each
	// of three decisions, then hand 3 in hand 4.
	pre := sdk.Preflop
	seats := []sdk.SeatState{{Stack: 20000}, {Stack: 20000}, {Stack: 20000}}
	h1 := end(1, 3, ev(0, pre, sdk.Raise), ev(1, pre, sdk.Fold), ev(2, pre, sdk.Fold))
	h2 := end(2, 3, ev(2, pre, sdk.Fold))
	h3 := end(3, 3, ev(1, pre, sdk.Call), ev(2, pre, sdk.Call), ev(0, pre, sdk.Check))
	st := NewStats()
	st.See(sdk.State{Hand: 1, Stack: 20000, Seats: seats})
	st.Acted(sdk.Action{Kind: sdk.Raise, To: 300})
	for range 3 {
		st.See(sdk.State{Hand: 3, Stack: 20000, Seats: seats, Ended: []sdk.HandEnd{h1, h2}})
		st.Acted(sdk.Action{Kind: sdk.Check})
	}
	st.See(sdk.State{Hand: 4, Seats: seats, Ended: []sdk.HandEnd{h3}})
	for seat, want := range []Count{1: {Yes: 1, Of: 2}, 2: {Yes: 1, Of: 3}} {
		if seat == 0 {
			continue
		}
		if got, n := st.Get(seat, "vpip"); got != want || n != 3 {
			t.Errorf("seat %d vpip %+v in %d hands, want %+v in 3", seat, got, n, want)
		}
	}
}

func TestStatConditionNeedsItsMinimum(t *testing.T) {
	b := book(t, `
labels:
  loose: {vpip: "> 50% min 3"}
rules:
  - name: vs loose
    when: {villain: loose}
    play: call
`)
	sp := spotAfter(t, "r250 f f f f") // the BB faces seat 3's open
	sp.Stats = NewStats()
	for i := range 2 {
		sp.Stats.countHand([]sdk.Event{ev(3, sdk.Preflop, sdk.Call)}, 0)
		if b.Rules[0].matches(sp) {
			t.Fatalf("matched after %d of 3 hands", i+1)
		}
	}
	sp.Stats.countHand([]sdk.Event{ev(3, sdk.Preflop, sdk.Call)}, 0)
	if !b.Rules[0].matches(sp) {
		t.Fatal("no match after 3 hands at 100%")
	}
}
