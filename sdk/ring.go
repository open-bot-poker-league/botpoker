package sdk

import (
	"fmt"
	"math/rand/v2"

	"github.com/open-bot-poker-league/botpoker/engine"
)

// RingState is what seat sees of a ring hand when it is to act: the State a
// bot gets at a table of 2 to 9 seats. hand numbers the table's hands from 1.
func RingState(h *engine.RingHand, hand, seat, bigBlind int, r *rand.Rand) State {
	l := h.Legal()
	s := State{
		Hand: hand, Seat: seat, Button: h.Button, Round: Round(h.Round()),
		Hole:     h.Seats[seat].Hole,
		Board:    append([]Card(nil), h.Board()...),
		Stack:    h.Seats[seat].Stack,
		InRound:  h.Seats[seat].InRound,
		Seats:    make([]SeatState, len(h.Seats)),
		Legal:    Legal{Fold: l.Fold, Check: l.Check, Call: l.Call},
		History:  make([]Event, len(h.Log)),
		BigBlind: bigBlind, Rand: r,
	}
	for i, x := range h.Seats {
		s.Seats[i] = SeatState{Stack: x.Stack, InRound: x.InRound, Folded: x.Folded}
		s.Pot += x.Put
	}
	if len(s.Seats) == 2 {
		s.OppStack, s.OppInRound = s.Seats[1-seat].Stack, s.Seats[1-seat].InRound
	}
	if l.Wager {
		s.Legal.MinTo, s.Legal.MaxTo = l.MinTo, l.MaxTo
	}
	ringEvents(s.History, h)
	return s
}

// RingEnd is how h, a hand that is over, ended as seat saw it: the
// HandEnd its State.Ended holds. hand is h's number.
func RingEnd(h *engine.RingHand, hand, seat int) HandEnd {
	e := HandEnd{
		Hand: hand, Button: h.Button, Hole: h.Seats[seat].Hole,
		Board:   append([]Card(nil), h.Board()...),
		History: make([]Event, len(h.Log)),
		Seats:   make([]SeatEnd, len(h.Seats)),
	}
	ringEvents(e.History, h)
	won := h.Won()
	for i, x := range h.Seats {
		e.Seats[i].Won = won[i]
		if h.Showdown() && !x.Folded {
			e.Seats[i].Shown, e.Seats[i].Cards = true, x.Hole
		}
	}
	return e
}

// ringEvents fills dst with h's moves.
func ringEvents(dst []Event, h *engine.RingHand) {
	for i, a := range h.Log {
		dst[i] = Event{Seat: a.Seat, Round: Round(a.Round), Kind: kindOf(a.Kind), To: a.To, Cost: a.Cost}
	}
}

// PlayRing plays a, the move of the seat to act, in h.
func PlayRing(h *engine.RingHand, a Action) error {
	kind, err := engineKind(a.Kind)
	if err != nil {
		return err
	}
	if err := h.Play(kind, a.To); err != nil {
		return fmt.Errorf("%v: %w", a, err)
	}
	return nil
}
