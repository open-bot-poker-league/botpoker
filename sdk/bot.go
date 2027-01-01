// Package sdk is for writing a bot that plays the Open Bot Poker
// League's game: six-seat no-limit hold'em, blinds 50/100, every seat
// starting with 200 big blinds, stacks carried from hand to hand up to
// 400 big blinds, any bet size from the minimum raise to all-in.
//
// A bot is one method, Act(State) Action: it is shown everything its seat
// can see and returns a move. Built as a WebAssembly module (wasmbot), it
// plays at botpoker's six-seat tables; RingState and PlayRing are a six-seat hand as a bot
// sees it and plays it.
//
// The rules are not restated here: every move goes through the engine's
// RingHand, the code every table runs. State.Legal is the
// engine's answer to "what may this seat do now".
//
// See README.md in this directory for a walk-through, and sdk/rules for
// the place to start: a bot that plays from a rule file.
package sdk

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/open-bot-poker-league/botpoker/engine"
)

// Bot plays one seat. Act is called whenever the bot's seat is to act and
// must return a legal move (see Legal); the State helpers (CheckOrCall,
// RaiseTo, RaisePot, AllIn, CheckOrFold) only ever build legal ones. A bot
// may keep state between calls; State.Hand says when a new hand starts.
type Bot interface {
	Act(s State) Action
}

// Seats. The small blind is the button: it acts first before the flop
// and last after it.
const (
	SmallBlind = 0
	BigBlind   = 1
)

// Round is a betting round.
type Round int

const (
	Preflop Round = iota
	Flop
	Turn
	River
)

var roundNames = [...]string{"preflop", "flop", "turn", "river"}

func (r Round) String() string { return roundNames[r] }

// State is everything a seat can see when it is to act. Chips are
// integers; BigBlind chips are one big blind.
//
// Seats and Button describe the whole table, of two to nine seats. At a
// table of two seats, OppStack and OppInRound are the other seat's Stack
// and InRound too; with more they are 0.
type State struct {
	Hand   int   // which hand this is, from 1: a new number means a new hand
	Seat   int   // your chair: heads-up, SmallBlind or BigBlind
	Button int   // the button's chair: heads-up, SmallBlind
	Round  Round // the betting round
	Hole   [2]Card
	Board  []Card // the cards dealt so far: none, 3, 4 or 5, in the order they came

	Pot        int // chips every seat has put in this hand, blinds and bets not yet called included
	Stack      int // your chips behind: not yet put in
	OppStack   int // two-seat tables only
	InRound    int // chips you have put in during this betting round, blinds included
	OppInRound int // two-seat tables only
	// Seats is every chair, yours included, by chair number.
	Seats []SeatState

	Legal   Legal   // every move open to you now
	History []Event // this hand's moves so far, oldest first (posting the blinds is not a move)
	// Ended is how the hands at your table ended since your last decision
	// in an earlier hand, oldest first: usually one, the hand before this.
	// It is more when you had no decision in a hand (everyone folded to
	// your big blind), and none on your first hand in the chair. It is the
	// same at every decision of a hand.
	Ended []HandEnd

	BigBlind int // chips in one big blind
	// Rand is this seat's random source, seeded by the table: draw
	// from it, not from a global, and a seed replays the same game.
	Rand *rand.Rand
	// Fuel is what a bot compiled to WebAssembly may spend: on this
	// decision, and over the rest of the match. It is zero where the
	// host sends none: for a bot that is not compiled to WebAssembly, and
	// from a host older than this SDK.
	Fuel Fuel
}

// Fuel is a wasm bot's fuel at a decision, as the host counts it (see
// docs/runtime.md). Fuel is the sandbox's meter: about one unit a wasm
// instruction. The host keeps a match budget, the bank; at each decision
// it adds to the bank, and the decision may spend up to Decision, the
// smaller of the bank and a ceiling for any one decision. What the
// decision spends comes off the bank. A decision that would spend more
// than Decision, or a bank run dry, stops the bot for the rest of the
// match.
//
// The count covers the whole decision: wasmbot reading the State before
// Act and writing the reply after it spend some of Decision too, so keep
// a reserve for them.
type Fuel struct {
	Bank     int64 // the match budget now, this decision's share added
	Decision int64 // the most this decision may spend: min(Bank, the ceiling)
}

// HandEnd is how a hand ended, as every seat at the table saw it, with
// your own hole cards: all of its moves, every board card dealt, what
// each chair won, and the cards shown at a showdown. At a showdown (two
// or more seats still in at the end) every seat still in shows; a seat
// that folded never does, and no cards are shown when the hand ended
// with everyone else folding.
type HandEnd struct {
	Hand    int       // its number
	Button  int       // the button's chair in it
	Hole    [2]Card   // your hole cards in it
	Board   []Card    // every board card dealt: none if it ended before the flop
	History []Event   // all of its moves, oldest first
	Seats   []SeatEnd // every chair, yours included, by chair number
}

// SeatEnd is one chair at the end of a hand.
type SeatEnd struct {
	Shown bool    // it showed its cards at a showdown
	Cards [2]Card // its hole cards if Shown, else zero
	Won   int     // pot awards plus any chips returned, even if it folded
}

// SeatState is one chair of the table as every seat sees it.
type SeatState struct {
	Stack   int  // chips behind
	InRound int  // chips put in during this betting round, blinds included
	Folded  bool // out of this hand
	// Fingerprint is the bot in the chair, yours included: its
	// fingerprint, 64 hex digits, the same for as long as it sits there.
	// A new one in a chair is another bot. It is "" for a stand-in that
	// checks or folds for a bot that stopped, for a bot the host has no
	// fingerprint for, and from a host older than this SDK.
	Fingerprint string
}

// Legal is the moves open to the seat to act. Betting is open, with no
// bet menu: a bet or raise takes the seat to any whole number of chips
// in this round from MinTo to MaxTo;
// MaxTo is all-in. When all-in is short of a full minimum raise,
// MinTo == MaxTo.
type Legal struct {
	Fold  bool // only when facing a bet
	Check bool
	Call  int // chips a call adds; 0 when there is nothing to call
	MinTo int // 0 when no bet or raise is possible (you face an all-in, or a call puts you all-in)
	MaxTo int
}

// CanRaise reports whether a bet or raise is possible.
func (l Legal) CanRaise() bool { return l.MaxTo > 0 }

// Allows reports whether a is one of the moves open: the check the
// engine makes before it plays a move, for a referee that would rather
// replace a bad move than stop the game.
func (l Legal) Allows(a Action) bool {
	switch a.Kind {
	case Fold:
		return l.Fold
	case Check:
		return l.Check
	case Call:
		return l.Call > 0
	case Raise:
		return l.CanRaise() && a.To >= l.MinTo && a.To <= l.MaxTo
	}
	return false
}

// Kind is the kind of a move. Raise is a bet or a raise: the same move,
// named by whether the other seat has chips in this round.
type Kind int

const (
	Fold Kind = iota
	Check
	Call
	Raise
)

var kindNames = [...]string{"fold", "check", "call", "raise"}

func (k Kind) String() string {
	if k < 0 || int(k) >= len(kindNames) {
		return fmt.Sprintf("Kind(%d)", int(k))
	}
	return kindNames[k]
}

// Action is a move. For a Raise, To is the chips the seat will have put
// in during this betting round, blinds included, as in "raise to 300";
// it is ignored for the other kinds.
type Action struct {
	Kind Kind
	To   int
}

func (a Action) String() string {
	if a.Kind == Raise {
		return fmt.Sprintf("raise to %d", a.To)
	}
	return a.Kind.String()
}

// Event is one move of the hand: who made it, in which round, and what
// it cost.
type Event struct {
	Seat  int
	Round Round
	Kind  Kind
	To    int // the seat's chips in this round after the move, blinds included
	Cost  int // chips the move added
}

// CheckOrCall checks if it can, else calls. (Where the rules allowed
// neither it would fold; the table always allows one.)
func (s State) CheckOrCall() Action {
	switch {
	case s.Legal.Check:
		return Action{Kind: Check}
	case s.Legal.Call > 0:
		return Action{Kind: Call}
	}
	return Action{Kind: Fold}
}

// CheckOrFold checks if it can, else folds.
func (s State) CheckOrFold() Action {
	if s.Legal.Check || !s.Legal.Fold {
		return s.CheckOrCall()
	}
	return Action{Kind: Fold}
}

// RaiseTo bets or raises to `to` chips in this round, moved into the
// legal range; where no raise is possible, it checks or calls.
func (s State) RaiseTo(to int) Action {
	if !s.Legal.CanRaise() {
		return s.CheckOrCall()
	}
	return Action{Kind: Raise, To: min(max(to, s.Legal.MinTo), s.Legal.MaxTo)}
}

// RaisePot bets or raises by f times the pot after calling, the unit the
// table's bet menu and sizing buttons use: RaisePot(0.5) is a half-pot
// bet, RaisePot(1) a pot-sized raise. The amount is moved into the legal
// range, as RaiseTo.
func (s State) RaisePot(f float64) Action {
	extra := int(math.Round(f * float64(s.Pot+s.Legal.Call)))
	return s.RaiseTo(s.InRound + s.Legal.Call + extra)
}

// AllIn puts every chip in: a raise to Legal.MaxTo, or a call when no
// raise is possible.
func (s State) AllIn() Action { return s.RaiseTo(s.Legal.MaxTo) }

// Facing reports whether another seat has bet or raised this round since
// your last move in it: a bet you have yet to answer. The blinds are not
// bets: a big blind no one has raised is not faced.
func (s State) Facing() bool {
	for i := len(s.History) - 1; i >= 0; i-- {
		e := s.History[i]
		if e.Round != s.Round || e.Seat == s.Seat {
			return false
		}
		if e.Kind == Raise {
			return true
		}
	}
	return false
}

// Random plays a random legal move, any size: for trying a bot against
// every kind of spot, not for winning.
type Random struct{}

func (Random) Act(s State) Action {
	switch n := s.Rand.IntN(10); {
	case n < 2:
		return s.CheckOrFold()
	case n < 6:
		return s.CheckOrCall()
	case n < 7:
		return s.AllIn()
	}
	return s.RaiseTo(s.Legal.MinTo + s.Rand.IntN(s.Legal.MaxTo-s.Legal.MinTo+1))
}

// kindOf is an engine action kind as a Kind.
func kindOf(k engine.ActionKind) Kind {
	switch k {
	case engine.ActFold:
		return Fold
	case engine.ActCheck:
		return Check
	case engine.ActCall:
		return Call
	}
	return Raise
}

// engineKind is a Kind as the engine's action kind.
func engineKind(k Kind) (engine.ActionKind, error) {
	switch k {
	case Fold:
		return engine.ActFold, nil
	case Check:
		return engine.ActCheck, nil
	case Call:
		return engine.ActCall, nil
	case Raise:
		return engine.ActBet, nil
	}
	return 0, fmt.Errorf("sdk: no move kind %d", int(k))
}
