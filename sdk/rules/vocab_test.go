package rules

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// holds reports whether when (a YAML mapping) holds in sp.
func holds(t *testing.T, when string, sp *Spot) bool {
	t.Helper()
	b := book(t, "labels:\n  loose: {vpip: \"> 50% min 2\"}\nrules:\n  - name: r\n    when: "+when+"\n    play: call\n")
	for _, c := range b.Rules[0].When {
		if !c.Match(sp) {
			return false
		}
	}
	return true
}

// The hand's earlier streets: the hero's line on each, each street's first
// bet against the pot it began with, and how the pot was raised before the
// flop.
func TestSpotLineAndPotType(t *testing.T) {
	// UTG opens to 250, BB calls (pot 550 at the flop); the BB checks,
	// UTG bets 150, the BB calls; turn: the BB to act.
	sp := spotAfter(t, "r250 f f f f c k r150 c")
	if got := strings.Join(trueKeys(sp.Line), " "); got != "hero_called_flop hero_checked_flop" {
		t.Errorf("line %q", got)
	}
	if sp.PotType != "single_raised" || math.Abs(sp.StreetBet[sdk.Flop]-150.0/550) > 1e-9 || !math.IsNaN(sp.StreetBet[sdk.Turn]) {
		t.Errorf("pot %s, street bets %v", sp.PotType, sp.StreetBet)
	}
	for when, want := range map[string]bool{
		"{line: hero_called_flop}":                           true,
		"{line: hero_bet_flop}":                              false,
		"{line: \"hero_checked_flop and hero_called_flop\"}": true,
		"{flop_bet: small}":                                  true,
		"{flop_bet: \"> 30%\"}":                              false,
		"{turn_bet: small}":                                  false, // the turn has not been bet
		"{pot_type: single_raised}":                          true,
	} {
		if got := holds(t, when, sp); got != want {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	// Both check the turn: the river.
	sp = spotAfter(t, "r250 f f f f c k r150 c k k")
	if got := strings.Join(trueKeys(sp.Line), " "); got != "checked_through_turn hero_called_flop hero_checked_flop hero_checked_turn" {
		t.Errorf("river line %q", got)
	}
	for moves, want := range map[string]string{"r250 r750 f f f f c": "3bet", "c f f f f k": "limped", "r250 r750 f f f f r2000": "4bet", "": "limped"} {
		if got := spotAfter(t, moves).PotType; got != want {
			t.Errorf("after %q: pot_type %s, want %s", moves, got, want)
		}
	}
}

// A number condition may be a list: any of its comparisons holds.
func TestNumberLists(t *testing.T) {
	for moves, want := range map[string]bool{"c": true, "c c": true, "c c c": false, "": false} {
		if got := holds(t, "{limpers: [1, 2]}", spotAfter(t, moves)); got != want {
			t.Errorf("limpers [1, 2] after %q: %v", moves, got)
		}
	}
	if !holds(t, "{callers: [\">= 2\", 0]}", spotAfter(t, "r250")) {
		t.Error("callers [>= 2, 0] with no caller")
	}
}

// Stat and label conditions read the villain, every player behind, or the
// player in a position.
func TestScopes(t *testing.T) {
	sp := spotAfter(t, "r250") // the HJ (4) faces UTG's open: CO, BTN, SB, BB behind
	sp.Stats = NewStats()
	for range 2 {
		for _, seat := range []int{5, 0, 1, 2} {
			sp.Stats.count(seat, "vpip", seat != 2)
		}
		sp.Stats.count(2, "3bet", true)
		sp.Stats.count(3, "vpip", true)
	}
	for when, want := range map[string]bool{
		"{bb.3bet: \"> 50% min 2\"}":      true,
		"{bb.3bet: \"> 50% min 3\"}":      false, // two chances
		"{sb.3bet: \"> 50% min 2\"}":      false, // no chances
		"{behind.vpip: \"> 50% min 2\"}":  false, // the BB is tight
		"{behind: loose}":                 false,
		"{btn: loose}":                    true,
		"{villain: loose}":                true, // UTG
		"{villain.vpip: \"> 50% min 2\"}": true,
		"{utg.vpip: \"> 50% min 2\"}":     true,
		"{hj: any}":                       false, // the hero's own seat
		"{behind: any}":                   true,
	} {
		if got := holds(t, when, sp); got != want {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	// UTG opens, the HJ, CO and BTN fold: the SB has only the BB behind.
	sp = spotAfter(t, "r250 f f f")
	sp.Stats = NewStats()
	sp.Stats.count(2, "vpip", true)
	sp.Stats.count(2, "vpip", true)
	if !holds(t, "{behind: loose}", sp) || !holds(t, "{behind.vpip: \"> 50% min 2\"}", sp) {
		t.Error("the SB: the BB alone behind, loose")
	}
	// After the flop the order changes: UTG opens, the BTN and BB call;
	// the BB speaks first on the flop, with UTG and the BTN behind.
	sp = spotAfter(t, "r250 f f c f c")
	sp.Stats = NewStats()
	for range 2 {
		sp.Stats.count(3, "vpip", true)
		sp.Stats.count(0, "vpip", true)
	}
	if sp.Street != "flop" || sp.Position != "BB" || !holds(t, "{behind: loose}", sp) {
		t.Error("the BB on the flop: UTG and the BTN behind, both loose")
	}
	// Last to act: nobody behind, and a scope with no one never holds.
	sp = spotAfter(t, "r250 f f f f")
	if holds(t, "{behind: any}", sp) || !holds(t, "{behind: none}", sp) || holds(t, "{behind.vpip: \"> 0% min 1\"}", sp) {
		t.Error("the BB has nobody behind")
	}
}

func TestNewStats(t *testing.T) {
	const hero = 0
	st := NewStats()
	pre, flop, turn, river := sdk.Preflop, sdk.Flop, sdk.Turn, sdk.River
	// Seat 3 opens, 4 3-bets, 3 4-bets, 4 calls. Flop: 3 bets, 4 calls.
	// Turn: 3 bets again, 4 calls. River: 3 bets, 4 folds.
	st.countHand([]sdk.Event{
		ev(3, pre, sdk.Raise), ev(4, pre, sdk.Raise), ev(5, pre, sdk.Fold), ev(hero, pre, sdk.Fold), ev(1, pre, sdk.Fold), ev(2, pre, sdk.Fold),
		ev(3, pre, sdk.Raise), ev(4, pre, sdk.Call),
		ev(3, flop, sdk.Raise), ev(4, flop, sdk.Call),
		ev(3, turn, sdk.Raise), ev(4, turn, sdk.Call),
		ev(3, river, sdk.Raise), ev(4, river, sdk.Fold),
	}, hero)
	// Another: 1 opens, 2 3-bets, 1 calls (no 4-bet: no fold_to_4bet
	// chance). 2 bets the flop, then checks the turn; 1 bets the river.
	st.countHand([]sdk.Event{
		ev(1, pre, sdk.Raise), ev(2, pre, sdk.Raise), ev(1, pre, sdk.Call),
		ev(1, flop, sdk.Check), ev(2, flop, sdk.Raise), ev(1, flop, sdk.Call),
		ev(1, turn, sdk.Check), ev(2, turn, sdk.Check),
		ev(1, river, sdk.Raise), ev(2, river, sdk.Call),
	}, hero)
	// A third: 3 bets the flop, 4 and 5 call; 4 leads the turn, 5 folds
	// (not to a barrel: no fold_to_barrel chance for 5).
	st.countHand([]sdk.Event{
		ev(3, pre, sdk.Raise), ev(4, pre, sdk.Call), ev(5, pre, sdk.Call),
		ev(3, flop, sdk.Raise), ev(4, flop, sdk.Call), ev(5, flop, sdk.Call),
		ev(4, turn, sdk.Raise), ev(5, turn, sdk.Fold), ev(3, turn, sdk.Fold),
	}, hero)
	for _, c := range []struct {
		seat     int
		stat     string
		yes, off int
	}{
		{4, "fold_to_4bet", 0, 1}, {3, "fold_to_4bet", 0, 0},
		{3, "barrel", 1, 1}, {4, "fold_to_barrel", 0, 1}, {5, "fold_to_barrel", 0, 0}, {4, "fold_to_river_bet", 1, 1},
		{2, "barrel", 0, 1}, {1, "fold_to_barrel", 0, 0}, {2, "fold_to_river_bet", 0, 1}, {2, "fold_to_4bet", 0, 0},
	} {
		got, _ := st.Get(c.seat, c.stat)
		if got != (Count{Yes: c.yes, Of: c.off}) {
			t.Errorf("seat %d %s: %+v, want %d/%d", c.seat, c.stat, got, c.yes, c.off)
		}
	}
}

func TestNewHandWords(t *testing.T) {
	for _, c := range []struct {
		hole, board string
		word        string
		want        bool
	}{
		{"6s 6d", "Kh 9c 8d", "underpair", true},
		{"Ts Td", "Kh 9c 8d", "underpair", false}, // between the board's cards
		{"Ah 3h", "Kh 9h 4h", "nut_flush", true},
		{"Qh 3h", "Kh 9h 4h", "nut_flush", false},
		{"Qh 3h", "Ah Kh 4h", "nut_flush", true},
		{"Qh 3c", "Ah Kh 4h 9h", "nut_flush", true}, // the best heart left
		{"As 5d", "Kh 9c 8d", "ace_high", true},
		{"As 9d", "Kh 9c 8d", "ace_high", false}, // a pair
		{"Ks Qd", "Jh 9c 8d", "ace_high", false},
	} {
		h := Classify(holeCards(t, c.hole), parseCards(t, c.board))
		if got := postflopWords[c.word](h); got != c.want {
			t.Errorf("%s on %s: %s %v, want %v", c.hole, c.board, c.word, got, c.want)
		}
	}
	for _, c := range []struct {
		hole, word string
		want       bool
	}{
		{"Ks 7d", "king_x", true}, {"Ks Kd", "king_x", false}, {"As Kd", "king_x", false},
		{"9s 6s", "two_gapper", true}, {"9s 7d", "one_gapper", true}, {"9s 7d", "two_gapper", false},
	} {
		if got := startingGroups[c.word](StartingOf(holeCards(t, c.hole))); got != c.want {
			t.Errorf("%s: %s %v, want %v", c.hole, c.word, got, c.want)
		}
	}
}

// Before the flop a postflop hand word doesn't match, with "not" or
// without; the other items of a list still can.
func TestPostflopWordsBeforeTheFlop(t *testing.T) {
	pre := spotAfter(t, "r250 f f f f")
	flop := func(hole, board string) *Spot {
		s := spotAfter(t, "r250 f f f f c").State
		s.Hole, s.Board = holeCards(t, hole), parseCards(t, board)
		return NewSpot(s, pre.Book, pre.Stats)
	}
	aces := withHole(t, pre, "As Ah")
	for w := range postflopWords {
		for _, hand := range []string{w, "not " + w} {
			if holds(t, "{hand: "+hand+"}", aces) {
				t.Errorf("AA before the flop: %q matches", hand)
			}
		}
	}
	for _, c := range []struct {
		name, hand string
		sp         *Spot
		want       bool
	}{
		{"AA before the flop", `"not made and not draw"`, aces, false},
		{"AA before the flop", `[top 10%, not made]`, aces, true},
		{"AA before the flop", `[not made, top 10%]`, aces, true},
		{"AA before the flop", `"top 10% and not made"`, aces, false},
		{"AA before the flop", `"top 10% and not suited"`, aces, true},
		{"72o before the flop", `[top 10%, not made]`, withHole(t, pre, "7c 2d"), false},
		{"nothing on the flop", `"not made and not draw"`, flop("7c 2d", "Ks Qh 9s"), true},
		{"a pair on the flop", `"not made and not draw"`, flop("Kc 2d", "Ks Qh 9s"), false},
		{"a pair on the flop", `not draw`, flop("Kc 2d", "Ks Qh 9s"), true},
	} {
		if got := holds(t, "{hand: "+c.hand+"}", c.sp); got != c.want {
			t.Errorf("%s: hand: %s: %v, want %v", c.name, c.hand, got, c.want)
		}
	}
	// "not" of a label is as before the flop as after it, whatever its name.
	b := book(t, "labels:\n  made: {vpip: \"> 50% min 2\"}\nrules:\n  - name: r\n    when: {villain: not made}\n    play: call\n")
	if !b.Rules[0].When[0].Match(pre) {
		t.Error("villain: not made, a label no one has yet: no match before the flop")
	}
}

// Before the flop a condition on the board, the outs, the betting after the flop
// or the street before doesn't match, with "not" or without. What means something
// there still does.
func TestConditionsFromTheFlopBeforeIt(t *testing.T) {
	pre := []*Spot{spotAfter(t, ""), spotAfter(t, "c"), spotAfter(t, "r250"), spotAfter(t, "r250 r750 f f f f")}
	// The BB called an open, then checked and called a bet of 150 into 550 on
	// the flop; the turn; and the same with a bet to call there.
	turn, bet := spotAfter(t, "r250 f f f f c k r150 c"), spotAfter(t, "r250 f f f f c k r150 c k r300")
	if turn.Street != "turn" || turn.Position != "BB" || bet.Street != "turn" || !bet.Action["cbet"] {
		t.Fatal("not the spots meant")
	}
	never := func(when string) {
		t.Helper()
		for i, sp := range pre {
			if holds(t, when, sp) {
				t.Errorf("before the flop, spot %d: %s holds", i, when)
			}
		}
	}
	// Each word, and "not" of it, is one of the two after the flop.
	for key, words := range map[string][]string{"board": condWords["board"], "line": condWords["line"], "prev": condWords["prev"], "aggressor": condWords["aggressor"],
		"action": {"bet", "raise", "reraise", "cbet", "donk", "check_raise", "checked_to"}} {
		for _, w := range words {
			yes, no := "{"+key+": "+w+"}", "{"+key+": not "+w+"}"
			never(yes)
			never(no)
			for _, sp := range []*Spot{turn, bet} {
				if holds(t, yes, sp) == holds(t, no, sp) {
					t.Errorf("on the turn %s and %s are the same", yes, no)
				}
			}
		}
	}
	for when, want := range map[string]bool{
		`{outs: "< 60"}`: true, `{outs: "not < 60"}`: false, `{outs: ">= 0"}`: true, `{outs: "not > 60"}`: true, `{outs: ["> 60", "< 60"]}`: true,
		`{flop_bet: small}`: true, `{flop_bet: not small}`: false, `{flop_bet: not large}`: true, `{flop_bet: "not > 90%"}`: true,
		`{turn_bet: not small}`: true, // no turn bet yet
		`{players: "< outs"}`:   turn.Hand.Outs > 2, `{players: "not < outs"}`: turn.Hand.Outs <= 2, `{pot: "> flop_bet"}`: true, `{pot: "not < flop_bet"}`: true,
	} {
		never(when)
		if got := holds(t, when, turn); got != want {
			t.Errorf("on the turn: %s: %v, want %v", when, got, want)
		}
	}
	// A number compared with one of them, whatever white space is in between:
	// on the river, with both bets made.
	river := spotAfter(t, "r250 f f f f c k r150 c k r300 c")
	if river.Street != "river" {
		t.Fatal("not the river")
	}
	for _, with := range []string{"outs", "flop_bet", "turn_bet"} {
		for _, space := range []string{"", " ", "\t", "\u00a0", " \t\u00a0 "} {
			more, less := "{pot: "+strconv.Quote(">"+space+with)+"}", "{pot: "+strconv.Quote("<"+space+with)+"}"
			notMore, notLess := "{pot: "+strconv.Quote("not >"+space+with)+"}", "{pot: "+strconv.Quote("not <"+space+with)+"}"
			for _, when := range []string{more, less, notMore, notLess} {
				never(when)
			}
			if !holds(t, more, river) || holds(t, less, river) || holds(t, notMore, river) || !holds(t, notLess, river) {
				t.Errorf("on the river, a pot of %v against %s after %q", condNumbers["pot"](river), with, space)
			}
		}
	}
	// A list holds by the item that means something before the flop, "and" by
	// all of its words.
	never(`{action: "not unopened and not cbet"}`)
	for when, want := range map[string][4]bool{ // unopened, limped, an open, a 3-bet
		`{action: not unopened}`:              {false, true, true, true},
		`{action: "not open and not limped"}`: {true, false, false, true},
		`{action: [not unopened, not cbet]}`:  {false, true, true, true},
		`{action: [unopened, cbet]}`:          {true, false, false, false},
		`{position: not UTG}`:                 {false, true, true, false},
		`{hero_was: not opener}`:              {true, true, true, false},
		`{pot_type: not limped}`:              {false, false, true, true},
		`{pot: "not > 5"}`:                    {true, true, true, false},
		`{bet: not small}`:                    {true, true, true, true},
		`{villain: not loose}`:                {true, true, true, true},
	} {
		for i, sp := range pre {
			if got := holds(t, when, sp); got != want[i] {
				t.Errorf("before the flop, spot %d: %s: %v, want %v", i, when, got, want[i])
			}
		}
	}
}

// A flat addition moves a size by big blinds, once.
func TestFlatAddition(t *testing.T) {
	sp := spotAfter(t, "r250 f f f f") // the BB faces 250
	pot := book(t, "rules:\n  - name: r\n    play: raise pot\n").Decide(sp).Action.To
	for row, want := range map[string]int{"raise pot +1bb": pot + 100, "raise pot -1bb": pot - 100, "raise 3x +1bb/caller +0.5bb": 750 + 50} {
		if got := book(t, "rules:\n  - name: r\n    play: "+row+"\n").Decide(sp).Action.To; got != want {
			t.Errorf("%s: to %d, want %d", row, got, want)
		}
	}
	if _, err := Parse("f.yaml", []byte("rules:\n  - name: r\n    play: raise pot +1x\n")); err == nil || !strings.Contains(err.Error(), "a flat addition is in big blinds") {
		t.Errorf("+1x: %v", err)
	}
}
