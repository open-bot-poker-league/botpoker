package search

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Two seats that raise each other by the least they can make a hand of
// hundreds of moves. All of them are in the state the bot reads, and count
// when its search deals those seats cards. In the sandbox it still keeps to
// its fuel, to the end of a hand it is held in whatever it chooses.
func TestRaiseWarKeepsToTheFuel(t *testing.T) {
	testtier.Push(t)
	wasm, err := arena.Build("..", "-trimpath", "-buildvcs=false")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archerfish.wasm")
	if err := os.WriteFile(path, wasm, 0600); err != nil {
		t.Fatal(err)
	}
	m, err := session.Load(t.Context(), "Archerfish", path, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Forget)
	for _, c := range []struct {
		name string
		war
	}{
		{"from before the flop", war{from: sdk.Preflop, deal: 1}},
		{"from the flop", war{from: sdk.Flop, deal: 1}},
		{"from the flop, the others in it", war{from: sdk.Flop, deal: 1, all: true}},
		{"from the flop, the others in it, other cards", war{from: sdk.Flop, deal: 4, all: true}},
		{"from the turn, the others in it", war{from: sdk.Turn, deal: 6, all: true}},
	} {
		t.Run(c.name, func(t *testing.T) { c.play(t, m) })
	}
}

// war is a hand in which seats 1 and 2 raise whenever they can from round from
// on, and the bot, in seat 0, calls. The other three fold; with all they call,
// and their moves and cards count in the bot's search as well.
type war struct {
	from sdk.Round
	deal uint64 // the seed of the cards
	all  bool
}

func (w war) play(t *testing.T, m *session.Module) {
	b, err := m.StartSeat(true, nil, func(uint64) {}, arena.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	r := rand.New(rand.NewPCG(w.deal, 9))
	const stack, bb = 40000, 100 // 400 big blinds
	cards := make([]engine.Card, engine.RingCards(6))
	for i, c := range r.Perm(52)[:len(cards)] {
		cards[i] = engine.Card(c)
	}
	h, err := engine.NewRingHand([]int{stack, stack, stack, stack, stack, stack}, 1, bb/2, bb, cards)
	if err != nil {
		t.Fatal(err)
	}
	asked, longest := 0, 0
	for !h.Over() {
		seat := h.ToAct()
		s := sdk.RingState(h, 1, seat, bb, r)
		a := s.CheckOrFold()
		switch {
		case seat == 0:
			b.Act(s)
			if f := b.Report().Fault; f != nil {
				t.Fatalf("stopped at its decision %d, after %d moves of the hand: %v", asked+1, len(s.History), f)
			}
			asked, longest = asked+1, len(s.History)
			a = s.CheckOrCall()
		case seat <= 2 && s.Round >= w.from && s.Legal.CanRaise():
			a = s.RaiseTo(s.Legal.MinTo)
		case seat <= 2 || w.all:
			a = s.CheckOrCall()
		}
		if err := sdk.PlayRing(h, a); err != nil {
			t.Fatal(err)
		}
	}
	if longest < 400 {
		t.Fatalf("asked %d times, the last after %d moves: no raise war", asked, longest)
	}
}
