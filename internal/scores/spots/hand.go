package spots

import (
	"fmt"
	"math"
	"slices"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
)

// Record is one hand as it was played: as session.sqlite has it, or as it ends
// at the table.
type Record struct {
	Number, Button int
	Board          []engine.Card
	Returned       int64 // an uncalled bet, given back
	Seats          []Seat
	Moves          []Move
}

// Seat is who sat in a chair, and how the hand went there.
type Seat struct {
	Chair, Entry         int
	Cards                []engine.Card
	Start, Put, Won, Net int64
	Folded               bool
}

// Move is one move, and the chips it added.
type Move struct {
	tally.Action
	Cost int64
}

// Moves, as session.sqlite names them.
const (
	fold  = "fold"
	check = "check"
	call  = "call"
	bet   = "bet"
	raise = "raise"
)

func raises(kind string) bool { return kind == bet || kind == raise }

// The places in Names.Did after the flop. The first three are of the street's
// lead: the bot that made the last bet or raise on the street before.
const (
	ledOn = iota
	gaveUpLead
	tookLead
	raisedBet
	calledBet
	foldedToBet
	checkedThrough
	allIn
)

// The places in Names.Situation.
const (
	foldedFirst = iota
	wonFirst
	limped // and heads-up; multiway is one more
	_
	youRaised
	calledRaise // and heads-up; multiway is one more
	_
	threeBetPot
)

// decision is a spot in which the coach's bot chose to stay in the hand, and
// what it won from there on, in chips. A fold there would have been 0.
type decision struct {
	street, had, did int
	chips            int64
}

// table is what a hand is sorted by, of its table.
type table struct {
	number     int
	challenger int   // its entry
	opponents  []int // by entry: the bot's index in Run.Opponents, or None
	bigBlind   float64
}

// share is some chips of a pot in big blinds, to the hundredth of a chip. It is
// rounded here and nowhere else: a page and the figures take it as it is.
func (t *table) share(chips float64) float64 {
	return math.Round(chips*figures.PerChip) / figures.PerChip / t.bigBlind
}

// opponent is the index in Run.Opponents of the bot in s, None for a stand-in.
func (t *table) opponent(s Seat) int {
	if s.Entry < len(t.opponents) {
		return t.opponents[s.Entry]
	}
	return None
}

// sort sorts a hand that the coach's bot is in.
func (t *table) sort(r *Record) (Hand, []decision, error) {
	mi := slices.IndexFunc(r.Seats, func(s Seat) bool { return s.Entry == t.challenger })
	me := r.Seats[mi]
	h := Hand{Table: t.number, Number: r.Number, Net: float64(me.Net) / t.bigBlind, Position: None, First: None}
	at := map[int]*Seat{} // by chair
	gained := int64(0)
	pot := -r.Returned
	for i := range r.Seats {
		s := &r.Seats[i]
		if len(s.Cards) != 2 {
			return h, nil, fmt.Errorf("chair %d has %d cards", s.Chair, len(s.Cards))
		}
		at[s.Chair] = s
		gained += max(s.Net, 0)
		pot += s.Put
	}
	for _, m := range r.Moves {
		if at[m.Chair] == nil {
			return h, nil, fmt.Errorf("a move by chair %d, which is empty", m.Chair)
		}
	}
	h.Pot = float64(pot) / t.bigBlind
	if len(r.Seats) == len(words.Positions) {
		h.Position = ((me.Chair-r.Button)%6 + 6) % 6
	}

	acts := make([]tally.Action, len(r.Moves))
	for i, m := range r.Moves {
		acts[i] = m.Action
	}
	style := tally.Styles(acts)
	h.Flags = flagsOf(style(me.Chair))
	bluffs, err := r.folds(me, at)
	if err != nil {
		return h, nil, err
	}
	for _, s := range r.Seats {
		if o := t.opponent(s); o != None && s.Chair != me.Chair {
			h.Against = append(h.Against, Against{Opponent: o, From: t.share(tally.From(me.Net, s.Net, gained)),
				Net: float64(s.Net) / t.bigBlind, Flags: flagsOf(style(s.Chair)), Bluffs: bluffs[s.Chair]})
		}
	}

	h.Ending = 5
	if !slices.ContainsFunc(r.Seats, func(s Seat) bool { return s.Chair != me.Chair && !s.Folded }) {
		h.Ending = 4
	}
	for _, m := range r.Moves {
		if m.Chair == me.Chair && m.Kind == fold {
			h.Ending = m.Street
		}
	}
	decisions, err := r.streets(me, &h)
	if err != nil {
		return h, nil, err
	}
	h.River = r.river(me, at, t.share)
	return h, decisions, nil
}

// streets fills in what the coach's bot held and did on each street of h, and
// its first move, and returns its decisions.
func (r *Record) streets(me Seat, h *Hand) ([]decision, error) {
	var out []decision
	var own []int // its moves on the street, into r.Moves
	// from is a decision made with move i: what it won, less what it put in
	// from that move on.
	from := func(street, had, did, i int) {
		chips := me.Won
		for _, m := range r.Moves[i:] {
			if m.Chair == me.Chair {
				chips -= m.Cost
			}
		}
		out = append(out, decision{street, had, did, chips})
	}
	for i := range h.Streets {
		h.Streets[i] = Street{None, None}
	}

	folded := map[int]bool{}
	lead, bets := None, 0
	for i, m := range r.Moves {
		if m.Street != 0 {
			break
		}
		if m.Chair == me.Chair && len(own) == 0 {
			own = append(own, i)
			switch {
			case raises(m.Kind):
				h.First = min(bets, 1) + 3
			case m.Kind == call:
				h.First = min(bets, 2)
			}
		}
		if raises(m.Kind) {
			bets++
			lead = m.Chair
		}
		if m.Kind == fold {
			folded[m.Chair] = true
		}
	}
	left := len(r.Seats) - len(folded)
	did := calledRaise
	switch {
	case folded[me.Chair]:
		did = foldedFirst
	case left == 1:
		did = wonFirst
	case bets >= 2:
		did = threeBetPot
	case bets == 1 && lead == me.Chair:
		did = youRaised
	case bets == 0:
		did = limped
	}
	if (did == limped || did == calledRaise) && left > 2 {
		did++
	}
	h.Streets[0] = Street{dealt(me.Cards), did}
	if h.First != None {
		from(0, h.Streets[0].Had, h.First, own[0])
	}

	for street := 1; street < 4 && !folded[me.Chair] && len(r.Seats)-len(folded) > 1; street++ {
		if len(r.Board) < street+2 {
			return nil, fmt.Errorf("a board of %d cards on the %s", len(r.Board), words.Streets[street])
		}
		did, with, led, faced := None, None, None, false
		for i, m := range r.Moves {
			if m.Street != street {
				continue
			}
			// Its first move counts, but after a check without the lead, its
			// answer to a bet.
			if m.Chair == me.Chair && (did == None || did == checkedThrough && faced) {
				with = i
				switch {
				case faced && m.Kind == raise:
					did = raisedBet
				case faced && m.Kind == call:
					did = calledBet
				case faced && m.Kind == fold:
					did = foldedToBet
				case !faced && raises(m.Kind) && lead == me.Chair:
					did = ledOn
				case !faced && raises(m.Kind):
					did = tookLead
				case !faced && lead == me.Chair:
					did = gaveUpLead
				default:
					did = checkedThrough
				}
			}
			if raises(m.Kind) {
				led, faced = m.Chair, true
			}
			if m.Kind == fold {
				folded[m.Chair] = true
			}
		}
		lead = led
		if did == None {
			did = allIn
		}
		had := held(me.Cards, r.Board[:street+2])
		h.Streets[street] = Street{had, did}
		if with != None && r.Moves[with].Kind != fold {
			from(street, had, did, with)
		}
	}
	return out, nil
}

// folds are the folds after the flop between the coach's bot and each other
// chair, to a bet of the other of the two.
func (r *Record) folds(me Seat, at map[int]*Seat) (map[int]Bluffs, error) {
	out := map[int]Bluffs{}
	street, bettor := 0, None
	for _, m := range r.Moves {
		if m.Street != street {
			street, bettor = m.Street, None
		}
		if raises(m.Kind) {
			bettor = m.Chair
		}
		if m.Kind != fold || street == 0 || bettor == None || m.Chair != me.Chair && bettor != me.Chair {
			continue
		}
		if len(r.Board) < street+2 {
			return nil, fmt.Errorf("a board of %d cards on the %s", len(r.Board), words.Streets[street])
		}
		board := r.Board[:street+2]
		better := engine.Strength(at[m.Chair].Cards, board) > engine.Strength(at[bettor].Cards, board)
		o, kinds := m.Chair, [2]Bluffs{ItFolded, ItFoldedBest}
		if m.Chair == me.Chair {
			o, kinds = bettor, [2]Bluffs{YouFolded, YouFoldedBest}
		}
		out[o] |= kinds[0]
		if better {
			out[o] |= kinds[1]
		}
	}
	return out, nil
}

// river is each call and fold of the coach's bot to a bet on the river, judged
// by the hands still in: what the call won or lost, or would have. A tie for every
// pot it plays for is left out, and what comes to exactly 0.
func (r *Record) river(me Seat, at map[int]*Seat, share func(chips float64) float64) []River {
	var out []River
	in := map[int]int64{} // what each chair has put in so far
	for c, s := range at {
		in[c] = s.Put
	}
	for _, m := range r.Moves {
		in[m.Chair] -= m.Cost // leaves the blinds
	}
	folded := map[int]bool{}
	for _, m := range r.Moves {
		if m.Street == 3 && m.Chair == me.Chair && (m.Kind == call || m.Kind == fold) {
			// A fold is judged by the moment it was made, a call by how the hand ended.
			put, gone := in, folded
			if m.Kind == call {
				put, gone = map[int]int64{}, map[int]bool{}
				for c, s := range at {
					put[c], gone[c] = s.Put, s.Folded
				}
			}
			chips := r.calling(me, at, in, put, gone)
			switch {
			case chips == 0:
			case m.Kind == call && chips > 0:
				out = append(out, River{0, share(chips)})
			case m.Kind == call:
				out = append(out, River{1, share(chips)})
			case chips > 0:
				out = append(out, River{2, share(-chips)})
			default:
				out = append(out, River{3, share(-chips)})
			}
		}
		in[m.Chair] += m.Cost
		if m.Kind == fold {
			folded[m.Chair] = true
		}
	}
	return out
}

// calling is what the coach's bot wins by calling on the river, less the price,
// against a fold. Each chair has put in what in says; put is that and what it
// puts in later, and the chairs in folded don't play for the pots. It is 0 with
// nothing to pay, and with a tie for all it can win. If the bot folds after all,
// it is the price.
//
// It goes pot by pot, up to what the call puts in: a call after a raise counts
// by itself. A bot plays for a pot if its chips reach that far, also those it
// hasn't put in: when a fold is judged, it might still have acted. A split pot is
// shared evenly: the odd chip, which goes to one bot at the table, to nobody here.
func (r *Record) calling(me Seat, at map[int]*Seat, in, put map[int]int64, folded map[int]bool) float64 {
	most := int64(0)
	for _, x := range in {
		most = max(most, x)
	}
	most = min(most, me.Start)
	price := most - in[me.Chair]
	if price <= 0 {
		return 0
	}
	if folded[me.Chair] {
		return -float64(price)
	}
	tops := []int64{0, most} // where a pot ends: at what a bot put in, or can
	for c, s := range at {
		if tops = append(tops, min(put[c], most)); !folded[c] {
			tops = append(tops, min(s.Start, most))
		}
	}
	slices.Sort(tops)
	tops = slices.Compact(tops)

	mine := engine.Strength(me.Cards, r.Board)
	won, tie := 0., true
	for i, to := range tops[1:] {
		from := tops[i]
		pot := to - from // its own part
		best, same := uint32(0), 0
		for c, s := range at {
			if c == me.Chair {
				continue
			}
			pot += max(0, min(put[c], to)-from)
			if folded[c] || s.Start < to {
				continue
			}
			strength := engine.Strength(s.Cards, r.Board)
			best = max(best, strength)
			if strength == mine {
				same++
			}
		}
		if best <= mine {
			won += float64(pot) / float64(1+same)
		}
		tie = tie && best == mine
	}
	if tie {
		return 0
	}
	return won - float64(price)
}

func flagsOf(s scores.Style) (f Flags) {
	for _, x := range []struct {
		is   bool
		flag Flags
	}{{s.VPIP.N > 0, Chose}, {s.PFR.N > 0, Raised}, {s.CBet.Of > 0, CouldCBet}, {s.CBet.N > 0, CBet}, {s.FoldToCBet.Of > 0, FacedCBet}, {s.FoldToCBet.N > 0, FoldedCBet}} {
		if x.is {
			f |= x.flag
		}
	}
	return f
}
