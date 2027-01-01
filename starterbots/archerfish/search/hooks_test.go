package search

import (
	"math"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

func TestPerchStyleRolloutChangesRootChoice(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 23))
	cfg := Default()
	cfg.Iterations = 64
	cfg.CardAware = false
	// The chosen deal is fixed; do not search for another if this one
	// stops distinguishing stock search from the worked rollout.
	for hand := 1; hand <= 17; hand++ {
		h := deal(t, r)
		if h.Over() || len(h.Seats) != 6 {
			continue
		}
		seed := r.Uint64()
		if hand != 17 {
			continue
		}
		state := func() sdk.State { return sdk.RingState(h, hand, h.ToAct(), 100, rand.New(rand.NewPCG(seed, 9))) }
		stock := NewWithHooks(cfg, Hooks{}).Act(state())
		calls := 0
		variant := NewWithHooks(cfg, Hooks{Rollout: func(s sdk.State) sdk.Action { calls++; return PerchStyleRollout(s) }}).Act(state())
		if calls == 0 || stock.Kind != sdk.Call || variant.Kind != sdk.Fold {
			t.Fatalf("stock %v, example %v, rollout calls %d", stock, variant, calls)
		}
		return
	}
	t.Fatal("fixed six-seat deal changed")
}

func TestRolloutStateFollowsEngine(t *testing.T) {
	r := rand.New(rand.NewPCG(73, 51))
	var streets [4]bool
	for hand := 1; hand <= 64; hand++ {
		h := deal(t, r)
		if h.Over() {
			continue
		}
		root := sdk.RingState(h, hand, h.ToAct(), 100, r)
		g, _ := rootGame(root, nil)
		for i := range h.Seats {
			g.hole[i] = h.Seats[i].Hole
		}
		var history []sdk.Event
		for !h.Over() {
			live := sdk.RingState(h, hand, h.ToAct(), 100, r)
			copy(g.board[:], h.Board())
			got := rolloutState(&g, hand, history, r)
			// Simulation caps bet/raise count; other legal actions still match.
			if g.raises >= maxRaises {
				live.Legal.MinTo, live.Legal.MaxTo = 0, 0
			}
			streets[live.Round] = true
			if len(live.History) == 0 {
				live.History = nil
			}
			if !reflect.DeepEqual(got, live) {
				t.Fatalf("hand %d: got %+v; want %+v", hand, got, live)
			}
			a := sdk.Random{}.Act(got)
			m := move{kind: a.Kind, to: a.To}
			if a.Kind == sdk.Check {
				m.kind = sdk.Call
			}
			if len(got.History) > 0 {
				got.History[0] = sdk.Event{Seat: -1}
			}
			if len(got.Board) > 0 {
				got.Board[0] = 0
			}
			got.Seats[0].Stack = -1
			history = append(history, eventFor(&g, g.actor, m))
			g.play(g.actor, m)
			if err := sdk.PlayRing(h, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	if streets != [4]bool{true, true, true, true} {
		t.Fatal(streets)
	}
}

func TestOpponentWeightsAndSizes(t *testing.T) {
	fallback := [oppMoves]float64{.25, .75, 0}
	for _, w := range []Weights{{}, {Fold: math.NaN()}, {Call: -1}, {Call: math.Inf(1)}} {
		if got := normalized(w, true, false, fallback); got != fallback {
			t.Fatal(got)
		}
	}
	if got := normalized(Weights{math.MaxFloat64, math.MaxFloat64, math.MaxFloat64}, false, true, fallback); got != [oppMoves]float64{0, .5, .5} {
		t.Fatal(got)
	}
	_, state := fixed(t, []int{20000, 20000, 20000, 20000, 20000, 20000})
	g, _ := rootGame(state, nil)
	s := searcher{hooks: Hooks{RaiseSizes: func(x Spot) []int { return []int{x.MaxTo, x.MaxTo + 10, x.MinTo, x.MinTo + 50} }}}
	var moves [maxKids]move
	n := s.heroMoves(&g, state.Seat, &moves)
	if n != 4 || moves[2].to != state.Legal.MaxTo || moves[3].to != state.Legal.MinTo {
		t.Fatal(moves, n)
	}
}

type countingOpponent struct {
	observed      []Observation
	current, past int
}

func (m *countingOpponent) Observe(a Observation) { m.observed = append(m.observed, a) }
func (m *countingOpponent) Weights(s Spot) Weights {
	if s.Historical {
		m.past++
	} else {
		m.current++
	}
	return Weights{Call: 1}
}
func TestOpponentOnlyLearnsNewRealEvents(t *testing.T) {
	_, st := fixed(t, []int{20000, 20000, 20000, 20000, 20000, 20000}, sdk.Action{Kind: sdk.Call})
	m := &countingOpponent{}
	cfg := Default()
	cfg.Iterations = 8
	b := NewWithHooks(cfg, Hooks{Opponent: m})
	for range 2 {
		if a := b.Act(st); !st.Legal.Allows(a) {
			t.Fatal(a)
		}
	}
	if len(m.observed) != 1 || m.observed[0].Move != st.History[0] || m.past == 0 || m.current == 0 {
		t.Fatalf("observation/model calls: %+v", m)
	}
}
func TestBudgetHookRespectsBank(t *testing.T) {
	_, st := fixed(t, []int{20000, 20000, 20000, 20000, 20000, 20000})
	cfg := Default()
	cfg.Clock = func() time.Duration { return 0 }
	n := 0
	b := NewWithHooks(cfg, Hooks{Budget: func(in BudgetInput) int64 {
		n++
		if in.Round != st.Round || in.PotBB != float64(st.Pot)/float64(st.BigBlind) || in.Fuel != cfg.Fuel {
			t.Fatal(in)
		}
		return -1
	}})
	if a := b.Act(st); n != 1 || a != st.CheckOrCall() {
		t.Fatalf("zero spend: %v, %d requests", a, n)
	}
	if got := b.bank.allow(math.MaxInt64, overhead(0)); got != int64(keep*float64(cfg.Fuel.Ceiling))-overhead(0) {
		t.Fatal(got)
	}
}

func TestInvalidRolloutActionFallsBack(t *testing.T) {
	_, st := fixed(t, []int{20000, 20000, 20000, 20000, 20000, 20000})
	cfg := Default()
	cfg.Iterations = 16
	cfg.CardAware = false
	choose := func(rollout func(sdk.State) sdk.Action) sdk.Action {
		state := st
		state.Rand = rand.New(rand.NewPCG(2, 7))
		return NewWithHooks(cfg, Hooks{Rollout: rollout}).Act(state)
	}
	want := choose(func(s sdk.State) sdk.Action { return s.CheckOrCall() })
	got := choose(func(sdk.State) sdk.Action { return sdk.Action{Kind: sdk.Raise, To: -1} })
	if got != want {
		t.Fatalf("invalid rollout: %v; check/call rollout: %v", got, want)
	}
}
