package cfr6_test

import (
	"bytes"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

// smallBlueprint is testdata/small.bp: a blueprint the cfr6 trainer wrote
// in 20,000 single-worker iterations, small enough to keep in the repo.
func smallBlueprint(t *testing.T) []byte {
	b, err := os.ReadFile("testdata/small.bp")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The bot plays only legal moves, at every stack depth, against random
// players and itself, and the blueprint survives a write and a read.
func TestBotLegal(t *testing.T) {
	bp, err := cfr6.ParseBlueprint(smallBlueprint(t))
	if err != nil {
		t.Fatal(err)
	}
	if bp.Header.Infosets == 0 || bp.Header.Abstraction != cfr6.AbstractionID {
		t.Fatalf("header %+v", bp.Header)
	}
	r := rand.New(rand.NewPCG(7, 8))
	bot := cfr6.NewBot(bp)
	for hand := 1; hand <= 3000; hand++ {
		n := 2 + r.IntN(5)
		deck := r.Perm(52)
		cs := make([]engine.Card, engine.RingCards(n))
		for i := range cs {
			cs[i] = engine.Card(deck[i])
		}
		stacks := make([]int, n)
		for i := range stacks {
			stacks[i] = 1 + r.IntN(50000)
		}
		h, err := engine.NewRingHand(stacks, r.IntN(n), 50, 100, cs)
		if err != nil {
			t.Fatal(err)
		}
		for !h.Over() {
			seat := h.ToAct()
			s := sdk.RingState(h, hand, seat, 100, r)
			var a sdk.Action
			if seat%2 == 0 {
				a = bot.Act(s)
			} else {
				a = sdk.Random{}.Act(s)
			}
			if !s.Legal.Allows(a) {
				t.Fatalf("hand %d seat %d: %v is not legal (%+v)", hand, seat, a, s.Legal)
			}
			if err := sdk.PlayRing(h, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	if bot.Decisions == 0 || bot.Fallbacks == bot.Decisions {
		t.Fatalf("decisions %d, fallbacks %d", bot.Decisions, bot.Fallbacks)
	}
	t.Logf("decisions %d, fallbacks %d", bot.Decisions, bot.Fallbacks)
}

func TestBlueprintRefusesOtherAbstraction(t *testing.T) {
	b, err := cfr6.EncodeBlueprint(cfr6.Header{}, []uint64{1, 2}, []uint8{255, 0, 0, 0, 0, 255, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	bp, err := cfr6.ParseBlueprint(b)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := bp.Probs(2); !ok || p != [cfr6.NumActions]uint8{0, 255, 0, 0} {
		t.Fatalf("Probs(2) = %v %v", p, ok)
	}
	if _, ok := bp.Probs(3); ok {
		t.Fatal("found a key that is not there")
	}
	bad := bytes.Replace(b, []byte(cfr6.AbstractionID), []byte("cfr6-v0"), 1)
	if _, err := cfr6.ParseBlueprint(bad); err == nil {
		t.Fatal("read a blueprint of another abstraction")
	}
	if _, err := cfr6.EncodeBlueprint(cfr6.Header{}, []uint64{2, 1}, make([]uint8, 2*cfr6.NumActions)); err == nil {
		t.Fatal("encoded keys out of order")
	}
}

func TestQuantize(t *testing.T) {
	for _, p := range [][cfr6.NumActions]float64{{1, 1, 1, 1}, {0.5, 0.25, 0.25, 0}, {0, 0, 7, 0}, {1e-9, 1, 0, 0}, {0, 0, 0, 2}} {
		q, ok := cfr6.Quantize(p)
		if !ok || int(q[0])+int(q[1])+int(q[2])+int(q[3]) != 255 {
			t.Fatalf("Quantize(%v) = %v %v", p, q, ok)
		}
	}
	if _, ok := cfr6.Quantize([cfr6.NumActions]float64{0, -1, 0, 0}); ok {
		t.Fatal("quantized a zero distribution")
	}
}
