package rules

import (
	"fmt"
	"slices"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Stats counts what each chair at a table does, for rules such as
// "villain.vpip: > 40% min 30". A count is a number of chances (Of) and
// how many of them went the stat's way (Yes). A Stats is for one table:
// a chair holds another player at the next one.
//
// At its first decision in a hand a bot is shown how the hands at its
// table ended since its last decision, every move in each (sdk.State.Ended).
// The list comes again at every decision of that hand, less any hands
// dropped to fit (below); Stats reads it only at the first. The counts are
// complete for the hands the bot is shown, those it folded early in or had
// no decision in included. The hand of the bot's last decision at the
// table, and any after it, are never shown and never count.
//
// A host can leave hands out of Ended: one older than State.Ended sends
// none, and the oldest are dropped when they do not fit a WebAssembly
// bot's buffer. The hand of the bot's previous decision, left out, counts
// as far as the bot saw it, up to its own last move in it, with one move
// inferred: if that move was a bet or raise (before the river, not
// all-in), every seat that could have called it without going all-in is
// taken to have folded. Any other hand left out, such as one the bot had
// no decision in, does not count.
//
// Seats are chairs: a new player in a chair inherits its counts.
type Stats struct {
	chairs map[int]*chair

	hand    int       // the hand being watched
	last    sdk.State // its latest state
	acted   sdk.Action
	watched bool
}

type chair struct {
	hands int
	stat  map[string]*Count
}

// Count is one stat's chances and hits.
type Count struct{ Yes, Of int }

// Share is Yes/Of; 0 with no chances.
func (c Count) Share() float64 {
	if c.Of == 0 {
		return 0
	}
	return float64(c.Yes) / float64(c.Of)
}

// statNames are the stats a rule can read, with what they count.
var statNames = map[string]string{
	"vpip":              "put chips in before the flop by choice (a call or raise), of hands seen",
	"pfr":               "raised before the flop, of hands seen",
	"limp":              "called the big blind before anyone raised, of chances to open",
	"3bet":              "re-raised an open, of chances",
	"4bet":              "re-raised a 3-bet, of chances",
	"fold_to_3bet":      "folded an open to a 3-bet, of chances",
	"cbet":              "bet the flop as the preflop raiser when first to bet, of chances",
	"fold_to_cbet":      "folded to a flop bet from the preflop raiser, of chances",
	"check_raise":       "raised a flop bet after checking, of chances",
	"fold_to_4bet":      "folded a 3-bet to a 4-bet, of chances",
	"barrel":            "bet the turn after making the flop's last bet or raise, when first to bet, of chances",
	"fold_to_barrel":    "folded to a turn bet from the flop's last bettor, of chances",
	"fold_to_river_bet": "folded to the river's first bet, of chances",
	"aggression":        "bets and raises among bets, raises and calls after the flop",
}

// NewStats is empty counts, for one table.
func NewStats() *Stats { return &Stats{chairs: map[int]*chair{}} }

// See records a state the bot is shown; call it before the bot acts. At
// the bot's first decision in a hand it counts the hands that ended
// before it.
func (st *Stats) See(s sdk.State) {
	if !st.watched || s.Hand != st.hand {
		st.catchUp(s)
	}
	st.hand, st.last, st.watched = s.Hand, s, true
}

// catchUp counts, at the first decision of hand s.Hand, the hands that
// ended since the bot's last decision: each in s.Ended from all of its
// moves, and the hand being watched from what the bot saw of it if s.Ended
// does not have it. s.Ended comes again at every decision of the hand;
// reading it only here, at the first, counts each hand once.
func (st *Stats) catchUp(s sdk.State) {
	if st.watched && !slices.ContainsFunc(s.Ended, func(e sdk.HandEnd) bool { return e.Hand == st.hand }) {
		st.finish()
	}
	for _, e := range s.Ended {
		st.tally(len(e.Seats), s.Seat, e.History)
	}
}

// Acted records the move the bot made in the state it was last shown.
func (st *Stats) Acted(a sdk.Action) { st.acted = a }

// Get is chair's count for stat, and the hands the chair was seen in.
func (st *Stats) Get(seat int, stat string) (Count, int) {
	c := st.chairs[seat]
	if c == nil {
		return Count{}, 0
	}
	if x := c.stat[stat]; x != nil {
		return *x, c.hands
	}
	return Count{}, c.hands
}

func (st *Stats) chair(seat int) *chair {
	c := st.chairs[seat]
	if c == nil {
		c = &chair{stat: map[string]*Count{}}
		st.chairs[seat] = c
	}
	return c
}

func (st *Stats) count(seat int, stat string, yes bool) {
	c := st.chair(seat)
	x := c.stat[stat]
	if x == nil {
		x = &Count{}
		c.stat[stat] = x
	}
	x.Of++
	if yes {
		x.Yes++
	}
}

// finish counts the hand being watched from what the bot saw of it.
func (st *Stats) finish() {
	s := st.last
	events := slices.Clone(s.History)
	a := st.acted
	if a.Kind == sdk.Raise && s.Round < sdk.River && a.To < s.InRound+s.Stack {
		// The bot's bet ended the hand: whoever could call it folded.
		events = append(events, sdk.Event{Seat: s.Seat, Round: s.Round, Kind: sdk.Raise, To: a.To})
		for i, x := range s.Seats {
			if i != s.Seat && !x.Folded && x.Stack > 0 && x.Stack+x.InRound > a.To {
				events = append(events, sdk.Event{Seat: i, Round: s.Round, Kind: sdk.Fold})
			}
		}
	}
	st.tally(len(s.Seats), s.Seat, events)
}

// tally counts one hand at a table of seats chairs: a hand seen for every
// chair but the hero's, and every chance in its moves.
func (st *Stats) tally(seats, hero int, events []sdk.Event) {
	for i := range seats {
		if i != hero {
			st.chair(i).hands++
		}
	}
	st.countHand(events, hero)
}

// countHand counts every chance in a hand's moves (the hero's own are
// skipped).
func (st *Stats) countHand(events []sdk.Event, hero int) {
	raises, opener, preRaiser, threeBettor := 0, -1, -1, -1
	vpip, pfr := map[int]bool{}, map[int]bool{} // by chair, for chairs seen moving before the flop
	flopRaises, flopFirst := 0, -1
	flopChecked := map[int]bool{}
	flopLast, turnRaises, turnFirst, riverRaises := -1, 0, -1, 0
	for _, e := range events {
		mine := e.Seat == hero
		raise := e.Kind == sdk.Raise
		switch e.Round {
		case sdk.Preflop:
			if !mine {
				if _, ok := vpip[e.Seat]; !ok && raises == 0 {
					st.count(e.Seat, "limp", e.Kind == sdk.Call)
				}
				vpip[e.Seat] = vpip[e.Seat] || raise || e.Kind == sdk.Call
				pfr[e.Seat] = pfr[e.Seat] || raise
				switch {
				case raises == 3 && e.Seat == threeBettor:
					st.count(e.Seat, "fold_to_4bet", e.Kind == sdk.Fold)
				case raises == 1 && e.Seat != preRaiser:
					st.count(e.Seat, "3bet", raise)
				case raises == 2 && e.Seat == opener:
					st.count(e.Seat, "fold_to_3bet", e.Kind == sdk.Fold)
					st.count(e.Seat, "4bet", raise)
				case raises == 2 && e.Seat != preRaiser:
					st.count(e.Seat, "4bet", raise)
				}
			}
			if raise {
				if raises == 0 {
					opener = e.Seat
				}
				if raises == 1 {
					threeBettor = e.Seat
				}
				raises++
				preRaiser = e.Seat
			}
		case sdk.Flop:
			if !mine {
				switch {
				case flopRaises == 0 && e.Seat == preRaiser:
					st.count(e.Seat, "cbet", raise)
				case flopRaises == 1 && flopFirst == preRaiser && flopChecked[e.Seat]:
					st.count(e.Seat, "check_raise", raise)
					st.count(e.Seat, "fold_to_cbet", e.Kind == sdk.Fold)
				case flopRaises == 1 && flopFirst == preRaiser:
					st.count(e.Seat, "fold_to_cbet", e.Kind == sdk.Fold)
				case flopRaises == 1 && flopChecked[e.Seat]:
					st.count(e.Seat, "check_raise", raise)
				}
			}
			if e.Kind == sdk.Check {
				flopChecked[e.Seat] = true
			}
			if raise {
				if flopRaises == 0 {
					flopFirst = e.Seat
				}
				flopRaises++
				flopLast = e.Seat
			}
		case sdk.Turn:
			if !mine {
				switch {
				case turnRaises == 0 && e.Seat == flopLast:
					st.count(e.Seat, "barrel", raise)
				case turnRaises == 1 && turnFirst == flopLast && e.Seat != flopLast:
					st.count(e.Seat, "fold_to_barrel", e.Kind == sdk.Fold)
				}
			}
			if raise {
				if turnRaises == 0 {
					turnFirst = e.Seat
				}
				turnRaises++
			}
		case sdk.River:
			if !mine && riverRaises == 1 {
				st.count(e.Seat, "fold_to_river_bet", e.Kind == sdk.Fold)
			}
			if raise {
				riverRaises++
			}
		}
		if e.Round > sdk.Preflop && !mine && (raise || e.Kind == sdk.Call) {
			st.count(e.Seat, "aggression", raise)
		}
	}
	for seat, yes := range vpip {
		st.count(seat, "vpip", yes)
		st.count(seat, "pfr", pfr[seat])
	}
}

// describe is a count in words for the trace: "vpip 12/30 (40%)".
func describe(stat string, c Count) string {
	return fmt.Sprintf("%s %d/%d", stat, c.Yes, c.Of)
}
