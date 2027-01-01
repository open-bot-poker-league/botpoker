package search

import (
	"math/rand/v2"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// eventFor records the move before next() can reset the round's totals.
// Check and fold leave Cost and To zero, just as the SDK's engine does.
func eventFor(g *game, i int, m move) sdk.Event {
	e := sdk.Event{Seat: i, Round: sdk.Round(g.round), Kind: m.kind}
	switch m.kind {
	case sdk.Call:
		e.Cost = g.toCall(i)
		if e.Cost == 0 {
			e.Kind = sdk.Check
		} else {
			e.To = g.in[i] + e.Cost
		}
	case sdk.Raise:
		e.To, e.Cost = m.to, m.to-g.in[i]
	}
	return e
}

func opponentEvents(g *game, i int) [oppMoves]sdk.Event {
	return [oppMoves]sdk.Event{
		eventFor(g, i, move{kind: sdk.Fold}),
		eventFor(g, i, move{kind: sdk.Call}),
		eventFor(g, i, move{kind: sdk.Raise, to: g.raiseTo(i, .75)}),
	}
}

func rolloutState(g *game, hand int, history []sdk.Event, rng *rand.Rand) sdk.State {
	i := g.actor
	x := spot(g, i)
	s := sdk.State{Hand: hand, Seat: i, Button: g.button, Round: x.Round, Hole: g.hole[i],
		Board: append([]sdk.Card(nil), g.board[:boardSize(g.round)]...), Pot: x.Pot,
		Stack: x.Stack, InRound: x.InRound, BigBlind: g.bb, Rand: rng,
		Seats: make([]sdk.SeatState, g.n), History: append([]sdk.Event(nil), history...),
		Legal: sdk.Legal{Fold: x.Facing, Check: !x.Facing, Call: x.Call, MinTo: x.MinTo, MaxTo: x.MaxTo}}
	for j := range s.Seats {
		s.Seats[j] = sdk.SeatState{Stack: g.stack[j], InRound: g.in[j], Folded: g.folded[j]}
	}
	if g.n == 2 {
		s.OppStack, s.OppInRound = g.stack[1-i], g.in[1-i]
	}
	return s
}

func (s *searcher) rolloutWithHook(g *game, hero int, history []sdk.Event, iteration int) {
	var rng *rand.Rand
	for !g.over() {
		i := g.actor
		if i == hero {
			if rng == nil {
				rng = rand.New(rand.NewPCG(s.rolloutSeed, uint64(iteration)))
			}
			state := rolloutState(g, s.hand, history, rng)
			a := s.hooks.Rollout(state)
			// The callback owns its slices, but cannot amend this scalar legal range.
			if !state.Legal.Allows(a) {
				a = state.CheckOrCall()
			}
			m := move{kind: a.Kind, to: a.To}
			if a.Kind == sdk.Check {
				m.kind = sdk.Call
			}
			history = append(history, eventFor(g, i, m))
			g.play(i, m)
		} else {
			events := opponentEvents(g, i)
			k := s.oppMove(g, i, false)
			history = append(history, events[k])
		}
	}
}
