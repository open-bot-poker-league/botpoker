package spots

import (
	"fmt"
	"math"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
)

// Counter adds up a table's figures as its hands are played.
type Counter struct {
	bigBlind float64
	t        figures.Table
}

// NewCounter counts a table with that big blind.
func NewCounter(bigBlind int) *Counter {
	c := &Counter{bigBlind: float64(bigBlind), t: figures.Table{Format: figures.Format}}
	for i := range c.t.Bots {
		c.t.Bots[i].Against = make([]figures.Opponent, figures.Seats)
	}
	return c
}

// Add counts one hand for each bot in it. The first entry of each chair is its
// bot, and has the chair's number; a later one is a stand-in, which has no
// figures. After an error the figures lack something: they are of no use.
func (c *Counter) Add(r *Record) error {
	t := table{bigBlind: c.bigBlind, opponents: make([]int, figures.Seats)}
	for _, s := range r.Seats {
		if s.Entry >= figures.Seats {
			continue
		}
		t.challenger = s.Entry
		for e := range t.opponents {
			t.opponents[e] = e
		}
		t.opponents[s.Entry] = None
		h, _, err := t.sort(r)
		if err != nil {
			return fmt.Errorf("hand %d: %w", r.Number, err)
		}
		count(&c.t.Bots[s.Entry], &h, c.bigBlind)
	}
	return nil
}

// Table is the figures so far.
func (c *Counter) Table() *figures.Table { return &c.t }

// count puts h into b, whose Against has a place for each opponent.
func count(b *figures.Bot, h *Hand, bigBlind float64) {
	chips := func(bb float64) int64 { return int64(math.Round(bb * bigBlind)) } // whole, but for what the division left
	net, pot := chips(h.Net), chips(h.Pot)
	b.Hands++
	for street, x := range h.Streets {
		if x.Had == None {
			continue
		}
		if street == 0 {
			b.Dealt[x.Had].Hand(net, pot)
		} else {
			b.Held[street-1][x.Had].Hand(net, pot)
		}
		b.Did[street][x.Did].Hand(net, pot)
	}
	if h.Position != None {
		b.Positions[h.Position].Hand(net, pot)
	}
	b.Endings[h.Ending].Hand(net, pot)
	for _, r := range h.River {
		b.River[r.Kind].Hand(r.BB * bigBlind)
	}
	b.Style.Add(styleOf(h.Flags))
	for _, a := range h.Against {
		o := &b.Against[a.Opponent]
		o.From.Hand(a.From * bigBlind)
		o.Net.Hand(chips(a.Net), 0)
		o.Style.Add(styleOf(a.Flags))
		o.Folds.Add(figures.Folds{It: int(a.Bluffs & ItFolded / ItFolded), ItBest: int(a.Bluffs & ItFoldedBest / ItFoldedBest),
			You: int(a.Bluffs & YouFolded / YouFolded), YouBest: int(a.Bluffs & YouFoldedBest / YouFoldedBest)})
	}
}

func styleOf(f Flags) figures.Style {
	return figures.Style{Chose: int(f & Chose / Chose), Raised: int(f & Raised / Raised), CouldCBet: int(f & CouldCBet / CouldCBet),
		CBet: int(f & CBet / CBet), FacedCBet: int(f & FacedCBet / FacedCBet), FoldedCBet: int(f & FoldedCBet / FoldedCBet)}
}

// Words are the words for the places in a Bot's figures.
func Words() Names { return words }

// SumsOf are b's figures as a page or a summary shows them, in big blinds.
// Opponents are as b.Against.
func SumsOf(b *figures.Bot, bigBlind int) *Sums {
	unit := float64(bigBlind) * figures.PerChip // as a run's page counts
	sum := func(s figures.Sum) Sum {
		const parts = figures.PerChip
		return newSum(s.N, float64(s.Net)*parts, float64(s.Pot)*parts, float64(s.Sq)*parts*parts, unit)
	}
	sums := func(ss []figures.Sum) (out []Sum) {
		for _, s := range ss {
			out = append(out, sum(s))
		}
		return out
	}
	s := &Sums{Hands: b.Hands, All: sum(b.All()), Positions: sums(b.Positions[:]), Endings: sums(b.Endings[:]), You: Styles(b.Style)}
	s.Had[0] = sums(b.Dealt[:])
	for i := range b.Held {
		s.Had[i+1] = sums(b.Held[i][:])
	}
	for i := range b.Did {
		s.Did[i] = sums(b.Did[i][:])
	}
	for _, r := range b.River {
		s.River = append(s.River, RiverSum{r.N, float64(r.Net) / unit})
	}
	for _, o := range b.Against {
		s.Opponents = append(s.Opponents, OpponentSum{Hands: o.Net.N, From: newSum(o.From.N, float64(o.From.Net), 0, float64(o.From.Sq), unit), Net: sum(o.Net), Style: Styles(o.Style),
			ItFolded: o.Folds.It, ItFoldedBest: o.Folds.ItBest, YouFolded: o.Folds.You, YouFoldedBest: o.Folds.YouBest})
	}
	return s
}
