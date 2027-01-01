// Package figures is what a table's hands add up to for each of the six bots at
// it: how often, and for how much, it held, did and met what. botpoker sends
// them with a league table, and the league's website adds them up over a
// session. They are totals only: no hand is in them.
//
// internal/scores/spots counts the hands, and turns a Bot's figures into what a
// page or a report shows (spots.SumsOf), by the same code for both.
package figures

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// Format is the number of the figures' form. The places in a Bot's arrays are
// those in spots' lists of words, so a change to a list is a new format too.
const Format = 1

// MaxBytes is the most a table's figures may take as JSON. A 600-hand table's
// are about 17 KB.
const MaxBytes = 64 << 10

// Seats is how many bots a table has.
const Seats = 6

// Table is one table's figures, or those of several tables (Add).
type Table struct {
	Format int        `json:"format"`
	Bots   [Seats]Bot `json:"bots"` // of a table: by chair, as the upload's seats; of a session: in an order of the caller's, the challenger first, say
}

// Bot is one bot's figures, over the hands that it played itself: not those of a
// stand-in, after it stopped. They are whole numbers, so in whatever order
// tables are added, the sums are the same to the last digit shown.
type Bot struct {
	Hands     int        `json:"hands"`
	Dealt     [7]Sum     `json:"dealt"`     // as spots.Names.Dealt
	Held      [3][7]Sum  `json:"held"`      // flop, turn, river; then as Names.Held
	Did       [4][8]Sum  `json:"did"`       // by street, preflop first; then as Names.Did
	Positions [6]Sum     `json:"positions"` // as Names.Positions
	Endings   [6]Sum     `json:"endings"`   // as Names.Endings: every hand is in one
	River     [4]Judged  `json:"river"`     // facing a bet on the river, as Names.River
	Style     Style      `json:"style"`
	Against   []Opponent `json:"against"` // by the index of the other bot in Table.Bots; its own place is empty
}

// Sum is some hands' number, and what they won or lost, in chips.
type Sum struct {
	N   int
	Net int64
	Pot int64 // the final pots, without what was returned
	Sq  int64 // each hand's net squared, for its ±
}

// PerChip is how many parts a chip has in Judged and Share: what a bot wins from
// one other need not be whole chips. It is as fine as a run's page has it.
const PerChip = 100

// Judged is how often a bot called or folded so on the river, and what that
// won, or was worth, in parts of a chip.
type Judged struct {
	N   int
	Net int64 // of folds: above 0 what they saved, below 0 what they gave up
}

// Share is as Sum, in parts of a chip.
type Share struct {
	N       int
	Net, Sq int64
}

// Style is in how many hands a bot did, or could have done, each of these.
type Style struct{ Chose, Raised, CouldCBet, CBet, FacedCBet, FoldedCBet int }

// Opponent is another bot, over the hands that both played themselves. What a
// bot wins from the other's stand-in is in its own figures, but not here.
type Opponent struct {
	From  Share `json:"from"` // what the bot won from it, or lost to it (below 0)
	Net   Sum   `json:"net"`  // its own; Pot is 0
	Style Style `json:"style"`
	Folds Folds `json:"folds"`
}

// Folds are those after the flop between a bot and an opponent, to a bet of
// the other of the two.
type Folds struct{ It, ItBest, You, YouBest int } // Best: with the better hand

// Add puts b into s.
func (s *Sum) Add(b Sum) {
	s.N += b.N
	s.Net += b.Net
	s.Pot += b.Pot
	s.Sq += b.Sq
}

// Hand puts one hand into s.
func (s *Sum) Hand(net, pot int64) { s.Add(Sum{1, net, pot, net * net}) }

// Add puts b into s.
func (s *Share) Add(b Share) {
	s.N += b.N
	s.Net += b.Net
	s.Sq += b.Sq
}

// Hand puts what one hand won, in chips, into s.
func (s *Share) Hand(chips float64) {
	net := parts(chips)
	s.Add(Share{1, net, net * net})
}

// Add puts b into j.
func (j *Judged) Add(b Judged) {
	j.N += b.N
	j.Net += b.Net
}

// Hand puts one call or fold into j.
func (j *Judged) Hand(chips float64) { j.Add(Judged{1, parts(chips)}) }

func parts(chips float64) int64 { return int64(math.Round(chips * PerChip)) }

// Add puts b into s.
func (s *Style) Add(b Style) {
	s.Chose += b.Chose
	s.Raised += b.Raised
	s.CouldCBet += b.CouldCBet
	s.CBet += b.CBet
	s.FacedCBet += b.FacedCBet
	s.FoldedCBet += b.FoldedCBet
}

// Add puts b into f.
func (f *Folds) Add(b Folds) {
	f.It += b.It
	f.ItBest += b.ItBest
	f.You += b.You
	f.YouBest += b.YouBest
}

// Add puts o into p.
func (p *Opponent) Add(o Opponent) {
	p.From.Add(o.From)
	p.Net.Add(o.Net)
	p.Style.Add(o.Style)
	p.Folds.Add(o.Folds)
}

// All is every hand of b.
func (b *Bot) All() (s Sum) {
	for _, e := range b.Endings {
		s.Add(e)
	}
	return s
}

// Add puts a's figures into b. Opponent i of a is opponent to[i] of b, whose
// Against grows as needed; one with to[i] below 0 is left out.
func (b *Bot) Add(a *Bot, to []int) {
	b.Hands += a.Hands
	sums(b.Dealt[:], a.Dealt[:])
	for i := range b.Held {
		sums(b.Held[i][:], a.Held[i][:])
	}
	for i := range b.Did {
		sums(b.Did[i][:], a.Did[i][:])
	}
	sums(b.Positions[:], a.Positions[:])
	sums(b.Endings[:], a.Endings[:])
	for i := range b.River {
		b.River[i].Add(a.River[i])
	}
	b.Style.Add(a.Style)
	for i, o := range a.Against {
		if i >= len(to) || to[i] < 0 {
			continue
		}
		for len(b.Against) <= to[i] {
			b.Against = append(b.Against, Opponent{})
		}
		b.Against[to[i]].Add(o)
	}
}

func sums(to, from []Sum) {
	for i := range to {
		to[i].Add(from[i])
	}
}

// Add puts one table's figures into t, a session's. bots[i] is the session's
// number of the table's bot i.
func (t *Table) Add(one *Table, bots [Seats]int) {
	t.Format = Format
	for i, b := range bots {
		t.Bots[b].Add(&one.Bots[i], bots[:])
	}
}

// In JSON a Sum and the like are arrays of their fields in order, and [] with
// nothing in them: a table has some 700.

func (s Sum) MarshalJSON() ([]byte, error)    { return list(s.N, s.Net, s.Pot, s.Sq) }
func (s Share) MarshalJSON() ([]byte, error)  { return list(s.N, s.Net, s.Sq) }
func (j Judged) MarshalJSON() ([]byte, error) { return list(j.N, j.Net) }
func (s Style) MarshalJSON() ([]byte, error) {
	return list(s.Chose, s.Raised, s.CouldCBet, s.CBet, s.FacedCBet, s.FoldedCBet)
}
func (f Folds) MarshalJSON() ([]byte, error) { return list(f.It, f.ItBest, f.You, f.YouBest) }

func (s *Sum) UnmarshalJSON(b []byte) error    { return unlist(b, &s.N, &s.Net, &s.Pot, &s.Sq) }
func (s *Share) UnmarshalJSON(b []byte) error  { return unlist(b, &s.N, &s.Net, &s.Sq) }
func (j *Judged) UnmarshalJSON(b []byte) error { return unlist(b, &j.N, &j.Net) }
func (s *Style) UnmarshalJSON(b []byte) error {
	return unlist(b, &s.Chose, &s.Raised, &s.CouldCBet, &s.CBet, &s.FacedCBet, &s.FoldedCBet)
}
func (f *Folds) UnmarshalJSON(b []byte) error {
	return unlist(b, &f.It, &f.ItBest, &f.You, &f.YouBest)
}

func list(xs ...any) ([]byte, error) {
	for _, x := range xs {
		if x != 0 && x != int64(0) {
			return json.Marshal(xs)
		}
	}
	return []byte("[]"), nil
}

func unlist(b []byte, to ...any) error {
	var xs []json.RawMessage
	if err := json.Unmarshal(b, &xs); err != nil {
		return err
	}
	if len(xs) != 0 && len(xs) != len(to) {
		return fmt.Errorf("%d numbers, not %d", len(xs), len(to))
	}
	for i, x := range xs {
		if err := json.Unmarshal(x, to[i]); err != nil {
			return err
		}
	}
	return nil
}

// Read reads a table's figures from raw, as an upload has them, and checks them
// against the rest of the upload, which has been accepted: hands is how many
// hands each bot played itself, the table's first, and nets each hand's net by
// chair. An error says why the figures can't be used; it says nothing about the
// table.
//
// It finds mistakes. Somebody who makes up figures that fit the nets isn't found
// out by it.
func Read(raw []byte, hands [Seats]int, nets [][]int) (*Table, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("%d bytes, more than %d", len(raw), MaxBytes)
	}
	var form struct{ Format int }
	if err := json.Unmarshal(raw, &form); err != nil {
		return nil, err
	}
	if form.Format != Format {
		return nil, fmt.Errorf("format %d, not %d", form.Format, Format)
	}
	t := &Table{}
	if err := json.Unmarshal(raw, t); err != nil {
		return nil, err
	}
	// encoding/json passes over what it doesn't know, and over an array of
	// another length.
	var is bytes.Buffer
	if err := json.Compact(&is, raw); err != nil {
		return nil, err
	}
	if want, err := json.Marshal(t); err != nil || !bytes.Equal(is.Bytes(), want) {
		return nil, fmt.Errorf("not written as botpoker writes them")
	}
	if err := t.check(hands, nets); err != nil {
		return nil, err
	}
	return t, nil
}
