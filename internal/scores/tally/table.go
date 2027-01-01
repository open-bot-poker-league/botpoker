package tally

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/open-bot-poker-league/botpoker/internal/scores"
)

// seatsAtATable is how many bots a table seats: its first entries.
const seatsAtATable = 6

// Sums are some hands' count, net and net squared, in chips.
type Sums struct {
	N   int   `json:"n"`
	Sum int64 `json:"sum"`
	Sq  int64 `json:"sq"`
}

// Add adds a hand of that net.
func (a *Sums) Add(net int64) { a.N, a.Sum, a.Sq = a.N+1, a.Sum+net, a.Sq+net*net }

// Plus adds o's hands.
func (a *Sums) Plus(o Sums) { a.N, a.Sum, a.Sq = a.N+o.N, a.Sum+o.Sum, a.Sq+o.Sq }

// Shares are sums of fractions of chips.
type Shares struct {
	N   int     `json:"n"`
	Sum float64 `json:"sum"`
	Sq  float64 `json:"sq"`
}

func (a *Shares) add(x float64) { a.N, a.Sum, a.Sq = a.N+1, a.Sum+x, a.Sq+x*x }

func (a *Shares) plus(o Shares) { a.N, a.Sum, a.Sq = a.N+o.N, a.Sum+o.Sum, a.Sq+o.Sq }

// Table is what one table's hands add up to for the challenger's scores, in
// counts and sums, so that tables add up to a run whichever run dealt them.
type Table struct {
	N          int      `json:"table"`      // its number, from 1
	BigBlind   int      `json:"big_blind"`  // chips; 0 if not known, of a table with no hand
	Bots       []string `json:"bots"`       // the fingerprints of its first entries
	Challenger int      `json:"challenger"` // the challenger's entry; -1 if not known, of a table with no hand

	// Seats are the bots' hands, by entry, those without the challenger too.
	Seats [seatsAtATable]Sums `json:"seats"`

	// Chairs are each chair's chips, with what a stand-in won or lost there for
	// a bot that stopped. A chair has the number of its bot's entry.
	Chairs [seatsAtATable]int64 `json:"chairs"`

	// The rest are of the hands the challenger played.

	Split     [4]Sums             `json:"split"`     // as scores.Split.Parts
	Endings   [6]Sums             `json:"endings"`   // as scores.Endings.Parts
	Positions [seatsAtATable]Sums `json:"positions"` // as scores.Positions.Nets
	Style     scores.Style        `json:"style"`
	Opponents []Opponent          `json:"opponents"` // in the order they first sat
}

// Opponent is one of the other bots over the hands it played with the
// challenger.
type Opponent struct {
	Entry int          `json:"entry"`
	Own   Sums         `json:"own"`
	Style scores.Style `json:"style"`
	You   Shares       `json:"you"` // the challenger's chips from it
}

// Seat is a chair in one hand.
type Seat struct {
	Chair  int
	Entry  int
	Net    int64
	Folded bool
}

// Action is a move in one hand.
type Action struct {
	Street int // 0 preflop to 3 river
	Chair  int
	Kind   string // as session.Event's
}

// Hand is one hand: its number, button, whether it reached a showdown, its
// seats by chair and its moves in order.
type Hand struct {
	Number, Button int
	Showdown       bool
	Seats          []Seat
	Actions        []Action
}

// The endings, as scores.Endings lists them.
const (
	foldPreflop = iota // folds on street s are foldPreflop + s
	_
	_
	_
	uncontested
	showdown
)

// Add adds a hand. One the challenger isn't in, as a stand-in plays its chair,
// is no part of its scores.
func (t *Table) Add(h Hand) error {
	mine := -1
	for i, s := range h.Seats {
		if s.Chair < 0 || s.Chair >= seatsAtATable {
			return fmt.Errorf("table %d, hand %d: a bot in chair %d", t.N, h.Number, s.Chair)
		}
		t.Chairs[s.Chair] += s.Net
		if s.Entry < seatsAtATable {
			t.Seats[s.Entry].Add(s.Net)
		}
		if s.Entry == t.Challenger {
			mine = i
		}
	}
	if mine < 0 {
		return nil
	}
	m := h.Seats[mine]
	t.Split[2*b(h.Showdown && !m.Folded)+b(m.Net <= 0)].Add(m.Net)

	ending := uncontested
	if h.Showdown {
		ending = showdown
	}
	if m.Folded {
		ending = -1
		for _, a := range h.Actions {
			if a.Chair == m.Chair && a.Kind == "fold" {
				ending = foldPreflop + a.Street
				break
			}
		}
		if ending < 0 {
			return fmt.Errorf("table %d, hand %d: the challenger folded with no fold", t.N, h.Number)
		}
	}
	t.Endings[ending].Add(m.Net)
	if len(h.Seats) == seatsAtATable {
		t.Positions[((m.Chair-h.Button)%seatsAtATable+seatsAtATable)%seatsAtATable].Add(m.Net)
	}

	st := styleOf(h.Actions)
	st.count(&t.Style, m.Chair)
	gained := int64(0) // the hand's chips won, which are its chips lost
	for _, s := range h.Seats {
		gained += max(s.Net, 0)
	}
	for _, s := range h.Seats {
		if s.Chair == m.Chair || s.Entry >= seatsAtATable {
			continue // a stand-in for a bot that stopped is no opponent
		}
		o := t.opponent(s.Entry)
		o.Own.Add(s.Net)
		st.count(&o.Style, s.Chair)
		o.You.add(From(m.Net, s.Net, gained))
	}
	return nil
}

// From is how many of a hand's chips a bot won from another (below 0: lost to
// it), by the net of each. The hand's winners gained that many chips in all:
// each loser's go to them in proportion.
func From(net, other, gained int64) float64 {
	switch {
	case net > 0 && other < 0:
		return float64(net) * float64(-other) / float64(gained)
	case net < 0 && other > 0:
		return -float64(other) * float64(-net) / float64(gained)
	}
	return 0
}

// Styles is the style of each chair in one hand, by its moves.
func Styles(acts []Action) func(chair int) scores.Style {
	h := styleOf(acts)
	return func(chair int) (s scores.Style) {
		h.count(&s, chair)
		return s
	}
}

// opponent is the one of that entry.
func (t *Table) opponent(entry int) *Opponent {
	for i := range t.Opponents {
		if t.Opponents[i].Entry == entry {
			return &t.Opponents[i]
		}
	}
	t.Opponents = append(t.Opponents, Opponent{Entry: entry})
	return &t.Opponents[len(t.Opponents)-1]
}

// handStyle is what a hand's moves say of each chair's style.
type handStyle struct {
	chose, raised    map[int]bool // put chips in, raised, before the flop
	cbetChance, cbet int          // the chair that could c-bet, -1 for none; whether it did (that chair, or -1)
	fcbChances, fcb  map[int]bool // chairs that faced the c-bet; that folded to it
}

func styleOf(acts []Action) handStyle {
	h := handStyle{chose: map[int]bool{}, raised: map[int]bool{}, cbetChance: -1, cbet: -1, fcbChances: map[int]bool{}, fcb: map[int]bool{}}
	aggressor := -1
	for _, a := range acts {
		if a.Street != 0 {
			continue
		}
		switch a.Kind {
		case "call":
			h.chose[a.Chair] = true
		case "bet", "raise":
			h.chose[a.Chair], h.raised[a.Chair] = true, true
			aggressor = a.Chair
		}
	}
	if aggressor < 0 {
		return h
	}
	var flop []Action
	for _, a := range acts {
		if a.Street == 1 {
			flop = append(flop, a)
		}
	}
	first := -1
	for i, a := range flop {
		if a.Chair == aggressor {
			first = i
			break
		}
		if a.Kind == "bet" || a.Kind == "raise" {
			return h // someone bet into the raiser first
		}
	}
	if first < 0 {
		return h // the raiser never acted on the flop
	}
	h.cbetChance = aggressor
	if flop[first].Kind != "bet" {
		return h
	}
	h.cbet = aggressor
	seen := map[int]bool{aggressor: true}
	for _, a := range flop[first+1:] {
		if !seen[a.Chair] {
			seen[a.Chair], h.fcbChances[a.Chair] = true, true
			if a.Kind == "fold" {
				h.fcb[a.Chair] = true
			}
		}
		if a.Kind == "raise" {
			break
		}
	}
	return h
}

// count adds chair's part of the hand to its style.
func (h handStyle) count(s *scores.Style, chair int) {
	s.VPIP.Of++
	s.PFR.Of++
	s.VPIP.N += b(h.chose[chair])
	s.PFR.N += b(h.raised[chair])
	if h.cbetChance == chair {
		s.CBet.Of++
		s.CBet.N += b(h.cbet == chair)
	}
	if h.fcbChances[chair] {
		s.FoldToCBet.Of++
		s.FoldToCBet.N += b(h.fcb[chair])
	}
}

func plus(a *scores.Style, o scores.Style) {
	for _, c := range []struct{ to, from *scores.Count }{{&a.VPIP, &o.VPIP}, {&a.PFR, &o.PFR}, {&a.CBet, &o.CBet}, {&a.FoldToCBet, &o.FoldToCBet}} {
		c.to.N, c.to.Of = c.to.N+c.from.N, c.to.Of+c.from.Of
	}
}

// Check says what is wrong with a table read from a file, if anything: what Add
// can't have made. Scores takes it for granted that a table passes.
func (t *Table) Check() error {
	if t.N < 1 || t.BigBlind < 1 || len(t.Bots) != seatsAtATable || t.Challenger < 0 || t.Challenger >= seatsAtATable {
		return fmt.Errorf("table %d with a big blind of %d, %d bots and the challenger's entry %d", t.N, t.BigBlind, len(t.Bots), t.Challenger)
	}
	for i, s := range t.Seats {
		if !s.valid() {
			return fmt.Errorf("entry %d: %+v", i, s)
		}
	}
	me := t.Seats[t.Challenger]
	for _, p := range []struct {
		name  string
		parts []Sums
	}{{"parts", t.Split[:]}, {"endings", t.Endings[:]}, {"positions", t.Positions[:]}} {
		var all Sums
		for _, s := range p.parts {
			if !s.valid() {
				return fmt.Errorf("the %s have %+v", p.name, s)
			}
			all.Plus(s)
		}
		if all != me {
			return fmt.Errorf("the %s add up to %+v, the challenger to %+v", p.name, all, me)
		}
	}
	if !styled(t.Style, me.N) {
		return fmt.Errorf("a style of %+v in %d hands", t.Style, me.N)
	}
	seen := map[int]bool{t.Challenger: true}
	for _, o := range t.Opponents {
		if o.Entry < 0 || o.Entry >= seatsAtATable || seen[o.Entry] {
			return fmt.Errorf("an opponent of entry %d, twice or not at the table", o.Entry)
		}
		seen[o.Entry] = true
		if !o.Own.valid() || o.Own.N < 1 || o.Own.N > min(me.N, t.Seats[o.Entry].N) || o.You.N != o.Own.N || !(o.You.Sq >= 0) ||
			math.IsInf(o.You.Sq, 0) || math.IsNaN(o.You.Sum) || math.IsInf(o.You.Sum, 0) || !styled(o.Style, o.Own.N) {
			return fmt.Errorf("the opponent of entry %d: %+v", o.Entry, o)
		}
	}
	return nil
}

func (a Sums) valid() bool { return a.N >= 0 && a.Sq >= 0 && (a.N > 0 || a == Sums{}) }

// styled says whether s can be the style of a bot in that many hands.
func styled(s scores.Style, hands int) bool {
	for _, c := range []scores.Count{s.VPIP, s.PFR, s.CBet, s.FoldToCBet} {
		if c.N < 0 || c.N > c.Of || c.Of > hands {
			return false
		}
	}
	return s.VPIP.Of == hands && s.PFR.Of == hands
}

// Scores are the challenger's scores over tables, one of each number, in any
// order. A table with no hand has its place in Scores.Tables too. One of which
// only Seats and Chairs are known counts in Hands, Rank and Tables. The rest is then of the
// other tables, and the parts of the result add up to theirs.
func Scores(tables []*Table) (scores.Scores, error) {
	tables = slices.SortedFunc(slices.Values(tables), func(a, b *Table) int { return cmp.Compare(a.N, b.N) })
	s := scores.Scores{Rank: scores.Rank{Of: seatsAtATable}}
	var all Table
	opponents := map[string]*Opponent{}
	own := map[string]*scores.Tables{} // each opponent's Own by table
	var order []string                 // the opponents' fingerprints, in the order they first sit
	for i, t := range tables {
		if i > 0 && t.N == tables[i-1].N {
			return scores.Scores{}, fmt.Errorf("table %d is there twice", t.N)
		}
		if t.BigBlind != 0 && s.BigBlind != 0 && t.BigBlind != s.BigBlind {
			return scores.Scores{}, fmt.Errorf("big blinds of %d and %d", s.BigBlind, t.BigBlind)
		}
		s.BigBlind = max(s.BigBlind, t.BigBlind)
		for i := range t.Split {
			all.Split[i].Plus(t.Split[i])
		}
		for i := range t.Endings {
			all.Endings[i].Plus(t.Endings[i])
		}
		for i := range t.Positions {
			all.Positions[i].Plus(t.Positions[i])
		}
		plus(&all.Style, t.Style)
		for _, o := range t.Opponents {
			fp := t.Bots[o.Entry]
			sum := opponents[fp]
			if sum == nil {
				sum = &Opponent{}
				own[fp] = &scores.Tables{}
				opponents[fp] = sum
				order = append(order, fp)
			}
			sum.Own.Plus(o.Own)
			own[fp].Add(o.Own.N, o.Own.Sum)
			plus(&sum.Style, o.Style)
			sum.You.plus(o.You)
		}
	}
	for _, t := range tables {
		if t.Challenger >= 0 {
			s.Hands += t.Seats[t.Challenger].N
		}
	}
	detailed := 0 // the hands of which more than the net is known
	for _, x := range all.Split {
		detailed += x.N
	}

	part := func(x Sums) scores.Part {
		r, se := scores.Rate(detailed, float64(x.Sum), float64(x.Sq), s.BigBlind)
		if x.N < 2 {
			se = 0
		}
		return scores.Part{Hands: x.N, Chips: x.Sum, BB100: r, SE2: se}
	}
	net := func(x Sums) scores.Net {
		r, se := scores.Rate(x.N, float64(x.Sum), float64(x.Sq), s.BigBlind)
		return scores.Net{Hands: x.N, Chips: x.Sum, BB100: r, SE2: se}
	}
	p, e, q := all.Split, all.Endings, all.Positions
	s.Split = scores.Split{WonWithout: part(p[0]), LostWithout: part(p[1]), WonAt: part(p[2]), LostAt: part(p[3])}
	s.Endings = scores.Endings{FoldPreflop: part(e[0]), FoldFlop: part(e[1]), FoldTurn: part(e[2]), FoldRiver: part(e[3]),
		Uncontested: part(e[uncontested]), Showdown: part(e[showdown])}
	s.Positions = scores.Positions{BTN: net(q[0]), SB: net(q[1]), BB: net(q[2]), UTG: net(q[3]), HJ: net(q[4]), CO: net(q[5])}
	s.Style = all.Style
	for _, fp := range order {
		o := opponents[fp]
		n := net(o.Own)
		_, n.SE2 = scores.Result(o.Own.N, float64(o.Own.Sum), float64(o.Own.Sq), *own[fp], s.BigBlind)
		r, se := scores.Rate(o.You.N, o.You.Sum, o.You.Sq, s.BigBlind)
		s.Opponents = append(s.Opponents, scores.Opponent{Fingerprint: fp, Own: n, Style: o.Style,
			You: scores.Versus{Chips: o.You.Sum, BB100: r, SE2: se}})
	}

	var ranks []float64
	for _, t := range tables {
		var me Sums
		if t.Challenger >= 0 {
			me = t.Seats[t.Challenger]
		}
		n := net(me)
		tb := scores.Table{Table: t.N, Hands: n.Hands, Chips: n.Chips, BB100: n.BB100, SE2: n.SE2}
		if me.N > 0 {
			tb.Rank = 1
			for _, chips := range t.Chairs { // as the table's Finish Points
				if chips > t.Chairs[t.Challenger] {
					tb.Rank++
				}
			}
			ranks = append(ranks, float64(tb.Rank))
		}
		s.Tables = append(s.Tables, tb)
	}
	s.Rank.Tables = len(ranks)
	if k := float64(len(ranks)); k > 0 {
		var sum float64
		for _, r := range ranks {
			sum += r
		}
		s.Rank.Mean = sum / k
		if len(ranks) >= scores.MinTables {
			var v float64
			for _, r := range ranks {
				v += (r - s.Rank.Mean) * (r - s.Rank.Mean)
			}
			s.Rank.SE2 = 2 * math.Sqrt(v/(k-1)/k)
		}
	}
	return s, nil
}

func b(x bool) int {
	if x {
		return 1
	}
	return 0
}
