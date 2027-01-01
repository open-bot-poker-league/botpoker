package main

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

const (
	chairs   = 6
	bigBlind = 100
	// Every chair starts a hand with the same stack, drawn log-uniformly
	// between these depths (in big blinds): the net plays one stack depth
	// per hand (it sets aside chips beyond its own), so training spreads
	// the depths it sees. Hands are independent; nothing carries over.
	minDepth = 40
	maxDepth = 400
	// equitySamples is how many boards estimate a chair's showdown equity
	// before the river.
	equitySamples = 64
)

// Table is who sits at a round's tables: Learners chairs play the net being
// trained and record their decisions, Snapshots chairs play earlier weights,
// and the rest are opponents (the Starter Bots). Chairs are shuffled every
// hand.
type Table struct {
	Learners  int
	Snapshots int
}

// A worker plays one table at a time with its own copies of the
// opponents: opp.bots[idx], read at every hand, so a copy seated again
// after a fault (seated.reseat) is the one it plays next.
type worker struct {
	opp *seated // nil: no opponents
	idx int
}

// opponents is the worker's copies of the opponents now.
func (w *worker) opponents() []*arena.Bot {
	if w.opp == nil {
		return nil
	}
	return w.opp.bots[w.idx]
}

// Round is one round's request.
type Round struct {
	Net       *nn.Net
	Snapshots []*nn.Net // none: the snapshot chairs play Net
	Samples   int       // learner decisions to record, at least
	Seed      uint64
	Logits    bool // also keep every record's logits (the parity check)
}

// Result is a round's records and what they add up to.
type Result struct {
	Records []Record
	Logits  [][nn.NActions]float32
	Hands   int
	// LearnerChips is the learner chairs' result over the round in big
	// blinds, LearnerHands the chair-hands it is over.
	LearnerChips float64
	LearnerHands int
}

// play plays r with ws: each worker plays tables until it has its share of
// the samples. The result depends only on r, the table and the number of
// workers.
func play(r Round, t Table, ws []*worker) Result {
	n := len(ws)
	parts := make([]Result, n)
	var wg sync.WaitGroup
	for i, w := range ws {
		quota := (r.Samples + n - 1 - i) / n
		wg.Add(1)
		go func() {
			defer wg.Done()
			parts[i] = w.play(r, t, quota, i)
		}()
	}
	wg.Wait()
	var out Result
	for _, p := range parts {
		out.Records = append(out.Records, p.Records...)
		out.Logits = append(out.Logits, p.Logits...)
		out.Hands += p.Hands
		out.LearnerChips += p.LearnerChips
		out.LearnerHands += p.LearnerHands
	}
	return out
}

// seat is what a chair plays in a hand.
type seat struct {
	learner bool
	bot     sdk.Bot    // nil for a learner
	rand    *rand.Rand // the bot's own; nil for a learner
}

// play plays the tables of the round's worker number number.
func (w *worker) play(r Round, t Table, quota, number int) Result {
	var res Result
	// rng deals, seats and draws the learners' moves. No bot is given it: one
	// built for it could work out the cards from what it draws. As at a league
	// table, each bot has a generator of its own.
	rng := rand.New(rand.NewPCG(r.Seed, uint64(number)))
	snaps := make([]*nn.Bot, max(1, len(r.Snapshots)))
	if len(r.Snapshots) == 0 {
		snaps[0] = nn.New(r.Net)
	}
	for i, s := range r.Snapshots {
		snaps[i] = nn.New(s)
	}
	players := len(snaps) + len(w.opponents()) // the same for every worker
	own := make([]*rand.Rand, players)
	for i := range own {
		own[i] = session.EntryRand(r.Seed, number*players+i)
	}
	var step nn.Step
	for hand := 1; len(res.Records) < quota; hand++ {
		seats := make([]seat, 0, chairs)
		for range t.Learners {
			seats = append(seats, seat{learner: true})
		}
		for range t.Snapshots {
			k := rng.IntN(len(snaps))
			seats = append(seats, seat{bot: snaps[k], rand: own[k]})
		}
		ops := w.opponents()
		for _, k := range rng.Perm(len(ops))[:chairs-len(seats)] {
			seats = append(seats, seat{bot: ops[k], rand: own[len(snaps)+k]})
		}
		rng.Shuffle(chairs, func(i, j int) { seats[i], seats[j] = seats[j], seats[i] })

		stack := int(math.Round(bigBlind * math.Exp(math.Log(minDepth)+rng.Float64()*(math.Log(maxDepth)-math.Log(minDepth)))))
		stacks := make([]int, chairs)
		for i := range stacks {
			stacks[i] = stack
		}
		deck := rng.Perm(52)
		cards := make([]engine.Card, engine.RingCards(chairs))
		for i := range cards {
			cards[i] = engine.Card(deck[i])
		}
		h, err := engine.NewRingHand(stacks, rng.IntN(chairs), bigBlind/2, bigBlind, cards)
		if err != nil {
			panic(err)
		}
		var mine [chairs][]int // each learner chair's records this hand
		for !h.Over() {
			c := h.ToAct()
			s := sdk.RingState(h, hand, c, bigBlind, seats[c].rand)
			var a sdk.Action
			if seats[c].learner {
				r.Net.Step(s, rng.Float64(), &step)
				a = step.Action
				rec := Record{Obs: step.Obs, Entry: uint8(step.Entry), Street: uint8(s.Round), Mask: step.Mask, LogP: float32(step.LogP)}
				rec.Others, rec.Equity = others(h, c, rng)
				mine[c] = append(mine[c], len(res.Records))
				res.Records = append(res.Records, rec)
				if r.Logits {
					res.Logits = append(res.Logits, step.Logits)
				}
			} else {
				a = seats[c].bot.Act(s)
			}
			if sdk.PlayRing(h, a) != nil { // a move the table refuses: check if it can, else fold
				fallback := sdk.Action{Kind: sdk.Fold}
				if h.Legal().Check {
					fallback.Kind = sdk.Check
				}
				if err := sdk.PlayRing(h, fallback); err != nil {
					panic(err)
				}
			}
		}
		res.Hands++
		for c := range chairs {
			if !seats[c].learner {
				continue
			}
			won := float64(h.Seats[c].Stack-stack) / bigBlind
			for _, i := range mine[c] {
				res.Records[i].Reward = float32(won)
			}
			res.LearnerChips += won
			res.LearnerHands++
		}
	}
	return res
}

// others is what the critic sees beyond the player's own view: the hole
// cards of the live seats to c's left, and c's showdown equity against
// them over the cards still to come.
func others(h *engine.RingHand, c int, rng *rand.Rand) ([nOthers]uint16, float32) {
	var o [nOthers]uint16
	var opp [][2]engine.Card
	for k := 1; k < chairs; k++ {
		s := &h.Seats[(c+k)%chairs]
		if s.Folded {
			o[2*(k-1)], o[2*(k-1)+1] = none, none
			continue
		}
		o[2*(k-1)], o[2*(k-1)+1] = uint16(s.Hole[0]), uint16(s.Hole[1])
		opp = append(opp, s.Hole)
	}
	return o, float32(equity(h.Seats[c].Hole, opp, h.Board(), rng))
}

// equity is hole's share of the pot at a showdown against opp on board,
// exact on the river and over equitySamples random boards before it.
func equity(hole [2]engine.Card, opp [][2]engine.Card, board []engine.Card, rng *rand.Rand) float64 {
	if len(opp) == 0 {
		return 1
	}
	var used [52]bool
	for _, c := range hole {
		used[c] = true
	}
	for _, p := range opp {
		used[p[0]], used[p[1]] = true, true
	}
	for _, c := range board {
		used[c] = true
	}
	var rest []engine.Card
	for c := range 52 {
		if !used[c] {
			rest = append(rest, engine.Card(c))
		}
	}
	full := make([]engine.Card, 5)
	copy(full, board)
	missing := 5 - len(board)
	samples := equitySamples
	if missing == 0 {
		samples = 1
	}
	share := 0.0
	for range samples {
		for i := range missing { // a partial shuffle draws the missing cards
			j := i + rng.IntN(len(rest)-i)
			rest[i], rest[j] = rest[j], rest[i]
			full[len(board)+i] = rest[i]
		}
		mine := engine.Strength(hole[:], full)
		best, ties := mine, 1
		for _, p := range opp {
			v := engine.Strength(p[:], full)
			switch {
			case v > best:
				best, ties = v, 0
			case v == best && best == mine:
				ties++
			}
		}
		if best == mine && ties > 0 {
			share += 1 / float64(ties)
		}
	}
	return share / float64(samples)
}
