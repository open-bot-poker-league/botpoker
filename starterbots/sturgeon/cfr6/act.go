package cfr6

import (
	"math"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// The one bet size of each abstract raise, in chips. A raise that would
// leave less than allInBelow of the stack behind is made all-in instead,
// and so is the last raise a cap allows (preflop's 4th, heads-up
// postflop's 3rd).
const allInBelow = 0.4

// Move is the legal sdk.Action that abstract action a stands for in s.
// Info is s's abstract view (Abstract(s, ...)).
func Move(s *sdk.State, in *Info, a int) sdk.Action {
	switch a {
	case F:
		return s.CheckOrFold()
	case C:
		return s.CheckOrCall()
	}
	if !s.Legal.CanRaise() || in.Raises >= in.Cap {
		return s.CheckOrCall()
	}
	if a == A {
		return s.RaiseTo(s.Legal.MaxTo)
	}
	return s.RaiseTo(raiseTo(s, in))
}

// raiseTo is the size rule: the round total the seat raises to.
func raiseTo(s *sdk.State, in *Info) int {
	if in.Raises+1 == in.Cap && in.Cap != MultiwayCap {
		return s.Legal.MaxTo // the cap's last raise is all-in
	}
	bet := 0 // the most any seat has in this round: what a call matches
	for _, x := range s.Seats {
		bet = max(bet, x.InRound)
	}
	to := raiseSize(len(s.Seats), s.Button, s.Seat, s.BigBlind, s.Round, in.Raises, in.Limpers, bet, s.Pot)
	if behind := s.Stack - (to - s.InRound); float64(behind) < allInBelow*float64(s.Stack) {
		return s.Legal.MaxTo
	}
	return to
}

// raiseSize is the size rule's round total before the all-in rules, for
// seat of n with the button at button: raises abstract raises before it
// in the round, limpers the preflop limps before the first raise, bet the
// round's bet faced and pot the pot before the raise. raiseKind reads it
// for raises already made, so a history is mapped with the sizes the
// strategy plays.
func raiseSize(n, button, seat, bb int, round sdk.Round, raises, limpers, bet, pot int) int {
	switch {
	case round == sdk.Preflop && raises == 0:
		if limpers > 0 { // over limpers: 3 big blinds plus one per limper
			return (3 + limpers) * bb
		}
		if sb := (button + 1) % n; n > 2 && seat == sb {
			return 3 * bb
		}
		return bb * 5 / 2
	case round != sdk.Preflop && bet == 0:
		return int(math.Round(2.0 / 3.0 * float64(pot)))
	}
	return 3 * bet
}
