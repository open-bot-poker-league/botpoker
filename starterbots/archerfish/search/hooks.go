package search

import (
	"math"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Hooks customize Archerfish. A nil hook selects the stock policy.
// Give each bot its own stateful opponent model.
type Hooks struct {
	Opponent OpponentModel
	// Rollout plays the simulated hero after tree traversal. It receives
	// public history to that point and only the hero's cards. Ended and
	// Fuel are empty; Rand is local to the rollout. It must not learn
	// from these imaginary hands.
	Rollout func(sdk.State) sdk.Action
	// RaiseSizes supplies up to three raise-to totals in chips, in preference order.
	// It must be deterministic from the public spot; tree children use this order.
	RaiseSizes func(Spot) []int
	// Budget requests fuel for this decision, still subject to the bot's bank.
	// It is ignored in fixed-iteration mode.
	Budget func(BudgetInput) int64
}

// Spot is the public context for an action. Historical spots have no pot,
// stack or exact price; only Seat, Round and Facing are set.
type Spot struct {
	Seat                                int
	Round                               sdk.Round
	Pot, BigBlind, Stack, InRound, Call int
	MinTo, MaxTo                        int
	Historical, Facing                  bool
}

// Observation is a newly seen real opponent action, never a simulated move.
type Observation struct {
	Hand int
	Spot Spot
	Move sdk.Event
}

// Weights are relative fold, check/call, and raise frequencies.
type Weights struct{ Fold, Call, Raise float64 }

// OpponentModel supplies frequencies before stock card-aware adjustment.
// Weights should not mutate the model; it is called repeatedly in search.
type OpponentModel interface {
	Observe(Observation)
	Weights(Spot) Weights
}

// BudgetInput describes the decision and the configured seat fuel rule.
type BudgetInput struct {
	Round sdk.Round
	PotBB float64
	Fuel  Fuel
}

// NewWithHooks makes a bot with optional policy overrides.
func NewWithHooks(cfg Config, hooks Hooks) *Bot {
	b := New(cfg)
	b.s.hooks = hooks
	return b
}

func spot(g *game, seat int) Spot {
	s := Spot{Seat: seat, Round: sdk.Round(g.round), Pot: g.pot(), BigBlind: g.bb,
		Stack: g.stack[seat], InRound: g.in[seat], Call: g.toCall(seat), Facing: g.facing(seat)}
	if g.raises < maxRaises && g.canRaise(seat) {
		s.MinTo, s.MaxTo = g.clampRaise(seat, 0), g.in[seat]+g.stack[seat]
	}
	return s
}

func normalized(w Weights, fold, raise bool, fallback [oppMoves]float64) [oppMoves]float64 {
	p := [oppMoves]float64{w.Fold, w.Call, w.Raise}
	if !fold {
		p[oppFold] = 0
	}
	if !raise {
		p[oppRaise] = 0
	}
	size := 0.0
	for _, x := range p {
		if x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return fallback
		}
		size = max(size, x)
	}
	if size == 0 {
		return fallback
	}
	sum := 0.0
	for i := range p {
		p[i] /= size
		sum += p[i]
	}
	for i := range p {
		p[i] /= sum
	}
	return p
}
