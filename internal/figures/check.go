package figures

import (
	"fmt"
	"math"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// Six bots with limits.SeatChips each are the most a hand can have at a league
// table: so no pot is over maxChips, and no bot wins more than maxFrom from one
// other. The squares of 900 tables of 600 hands fit in an int64.
const (
	maxFrom  = limits.SeatChips
	maxChips = Seats * maxFrom
	// maxRiver is the most bets that a bot can answer on one river. All but the
	// all-ins are at least a big blind more than the one before.
	maxRiver = maxFrom/limits.BigBlind + Seats
)

// check is why t can't be the figures of one table whose bots played so many
// hands with those nets.
func (t *Table) check(hands [Seats]int, nets [][]int) error {
	// first is what chair c won in the table's first n hands.
	first := func(c, n int) (s Sum) {
		for _, row := range nets[:n] {
			s.Hand(int64(row[c]), 0)
		}
		return s
	}
	for _, row := range nets {
		if len(row) != Seats {
			return fmt.Errorf("a hand of %d nets", len(row))
		}
	}
	for i := range t.Bots {
		if hands[i] < 0 || hands[i] > len(nets) {
			return fmt.Errorf("bot %d played %d of %d hands", i, hands[i], len(nets))
		}
		b := &t.Bots[i]
		if err := b.check(first(i, hands[i]), i); err != nil {
			return fmt.Errorf("bot %d: %w", i, err)
		}
		for j, o := range b.Against {
			if want := first(j, min(hands[i], hands[j])); j != i && o.Net != want {
				return fmt.Errorf("bot %d has bot %d's hands as %+v, and they are %+v", i, j, o.Net, want)
			}
		}
	}
	// What two bots have of each other is the same, seen from both sides.
	for i := range t.Bots {
		for j := range i {
			a, b := t.Bots[i].Against[j], t.Bots[j].Against[i]
			if a.From.N != b.From.N || a.From.Net != -b.From.Net || a.From.Sq != b.From.Sq ||
				a.Folds.It != b.Folds.You || a.Folds.ItBest != b.Folds.YouBest || a.Folds.You != b.Folds.It || a.Folds.YouBest != b.Folds.ItBest {
				return fmt.Errorf("bots %d and %d don't agree about each other", j, i)
			}
		}
	}
	return nil
}

// check is why b, which sits in chair me, can't be the figures of hands that come
// to that. It leaves Net of its opponents to t.check.
func (b *Bot) check(is Sum, me int) error {
	if b.Hands != is.N {
		return fmt.Errorf("%d hands, and the table's result has %d", b.Hands, is.N)
	}
	all := b.All()
	if all.N != is.N || all.Net != is.Net || all.Sq != is.Sq {
		return fmt.Errorf("its endings are %+v, and its hands %+v", all, is)
	}
	total := func(ss []Sum) (s Sum, err error) {
		for _, x := range ss {
			if err := x.check(b.Hands); err != nil {
				return s, err
			}
			s.Add(x)
		}
		return s, nil
	}
	before := all
	for street := range b.Did {
		had := b.Dealt[:]
		if street > 0 {
			had = b.Held[street-1][:]
		}
		h, err := total(had)
		if err != nil {
			return err
		}
		d, err := total(b.Did[street][:])
		if err != nil {
			return err
		}
		if h != d || street == 0 && h != all || h.N > before.N {
			return fmt.Errorf("street %d: what it held and what it did don't add up", street)
		}
		before = h
	}
	for _, ss := range [][]Sum{b.Positions[:], b.Endings[:]} {
		if s, err := total(ss); err != nil || s != all {
			return fmt.Errorf("its positions or endings don't add up (%v)", err)
		}
	}
	for i, r := range b.River {
		// A call that won, and a fold that saved chips, are above 0 or round to it.
		if won := i == 0 || i == 3; won && r.Net < 0 || !won && r.Net > 0 {
			return fmt.Errorf("%+v can't be calls and folds on the river of kind %d", r, i)
		}
		if r.N < 0 || r.N > b.Hands*maxRiver || math.Abs(float64(r.Net)) > float64(r.N)*maxChips*PerChip {
			return fmt.Errorf("%+v can't be calls and folds on the river", r)
		}
	}
	if err := b.Style.check(b.Hands); err != nil {
		return err
	}
	if len(b.Against) != Seats {
		return fmt.Errorf("%d opponents, not %d places", len(b.Against), Seats)
	}
	if b.Against[me] != (Opponent{}) {
		return fmt.Errorf("it is its own opponent")
	}
	for _, o := range b.Against {
		f := o.Folds
		if o.From.N != o.Net.N || o.Net.Pot != 0 || min(f.It, f.ItBest, f.You, f.YouBest) < 0 ||
			f.ItBest > f.It || f.YouBest > f.You || f.It > o.Net.N || f.You > o.Net.N-f.It {
			return fmt.Errorf("an opponent's figures don't add up")
		}
		for _, err := range []error{o.From.check(b.Hands), o.Style.check(o.Net.N)} {
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s Sum) check(hands int) error {
	n := float64(s.N)
	if s.N < 0 || s.N > hands || s.Pot < 0 || s.Sq < 0 || float64(s.Pot) > n*maxChips || float64(s.Sq) > n*maxChips*maxChips ||
		math.Abs(float64(s.Net)) > n*maxChips || float64(s.Net)*float64(s.Net) > n*float64(s.Sq)*(1+1e-9) {
		return fmt.Errorf("%+v can't be the sum of hands", s)
	}
	return nil
}

func (s Share) check(hands int) error {
	n, net, sq := float64(s.N), float64(s.Net)/PerChip, float64(s.Sq)/PerChip/PerChip
	if s.N < 0 || s.N > hands || s.Sq < 0 || sq > n*maxFrom*maxFrom || math.Abs(net) > n*maxFrom || net*net > n*sq*(1+1e-9) {
		return fmt.Errorf("%+v can't be the sum of hands", s)
	}
	return nil
}

func (s Style) check(hands int) error {
	if min(s.Raised, s.CBet, s.FoldedCBet) < 0 || s.Raised > s.Chose || s.CBet > s.CouldCBet || s.FoldedCBet > s.FacedCBet ||
		max(s.Chose, s.CouldCBet, s.FacedCBet) > hands {
		return fmt.Errorf("%+v can't be how it played %d hands", s, hands)
	}
	return nil
}
