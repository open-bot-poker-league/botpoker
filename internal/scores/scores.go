// Package scores is the challenger's scores over a run: its result split
// four ways (hands it won or lost, with or without a showdown), its rank
// at each table, how its hands ended, its result by position, how it
// played, and each opponent's. They go in results.json; the summary that
// ends a run shows the first two, botpoker report all. Package
// scores/tally reads them from a run's session.sqlite; this package holds
// only what they are, so the server, which has no hand database, can
// take them too (a feedback message's run).
package scores

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// Part is the hands of one kind and their share of the result: Chips is
// their net, BB100 their net per 100 of all the run's hands (so the
// parts add up to the result) and SE2 its ±.
type Part struct {
	Hands int     `json:"hands"`
	Chips int64   `json:"chips"`
	BB100 float64 `json:"bb100"`
	SE2   float64 `json:"se2"`
}

// Split is the challenger's hands four ways. A hand is won if its net is
// above 0 and lost if not: a fold with nothing in the pot is lost, at 0,
// as is a pot split even at a showdown. A hand is at a showdown if the
// challenger had not folded when the cards were shown.
type Split struct {
	WonWithout  Part `json:"won_without_showdown"`
	LostWithout Part `json:"lost_without_showdown"`
	WonAt       Part `json:"won_at_showdown"`
	LostAt      Part `json:"lost_at_showdown"`
}

// Parts are the four parts in the order they are shown.
func (s Split) Parts() []Part { return []Part{s.WonWithout, s.LostWithout, s.WonAt, s.LostAt} }

// Table is the challenger at one table: its result there and its rank
// among the table's six by the chips of each chair (1 the best; a tie shares
// the better rank). A stand-in's chips are its chair's, as in Finish Points, so
// Chips and Rank can seem to disagree at a table where a bot stopped. Rank is 0
// at a table that dealt no hand.
type Table struct {
	Table int     `json:"table"`
	Hands int     `json:"hands"`
	Chips int64   `json:"chips"`
	BB100 float64 `json:"bb100"`
	SE2   float64 `json:"se2"`
	Rank  int     `json:"rank"`
}

// Rank is the challenger's rank averaged over the tables that dealt a
// hand, and that average's ± (0 under MinTables).
type Rank struct {
	Mean   float64 `json:"mean"`
	SE2    float64 `json:"se2"`
	Of     int     `json:"of"`     // the bots at a table
	Tables int     `json:"tables"` // the tables averaged
}

// Endings are how hands ended for the challenger: it folded before the
// flop, on the flop, the turn or the river; everyone else folded; or a
// showdown. Each is a Part of the result.
type Endings struct {
	FoldPreflop Part `json:"fold_preflop"`
	FoldFlop    Part `json:"fold_flop"`
	FoldTurn    Part `json:"fold_turn"`
	FoldRiver   Part `json:"fold_river"`
	Uncontested Part `json:"uncontested"`
	Showdown    Part `json:"showdown"`
}

// Parts are the six endings in the order they are shown.
func (e Endings) Parts() []Part {
	return []Part{e.FoldPreflop, e.FoldFlop, e.FoldTurn, e.FoldRiver, e.Uncontested, e.Showdown}
}

// Net is some hands and how they went: their net in chips, bb/100 over
// those hands alone, and its ±.
type Net struct {
	Hands int     `json:"hands"`
	Chips int64   `json:"chips"`
	BB100 float64 `json:"bb100"`
	SE2   float64 `json:"se2"`
}

// Positions are the challenger's hands by its seat from the button, at
// tables of six.
type Positions struct {
	BTN Net `json:"btn"`
	SB  Net `json:"sb"`
	BB  Net `json:"bb"`
	UTG Net `json:"utg"`
	HJ  Net `json:"hj"`
	CO  Net `json:"co"`
}

// Nets are the six positions in the order they are shown, from the
// button.
func (p Positions) Nets() []Net { return []Net{p.BTN, p.SB, p.BB, p.UTG, p.HJ, p.CO} }

// Count is how many times a bot did something, of the times it could.
type Count struct {
	N  int `json:"n"`
	Of int `json:"of"`
}

// Style is how a bot played. VPIP: hands it put chips in before the flop
// by a call or a raise (a blind alone doesn't count), of its hands. PFR:
// hands it raised before the flop. CBet: it made the last raise before
// the flop, and bet the flop when it first acted there, of the hands it
// made that raise and was the first to bet or raise on the flop.
// FoldToCBet: it folded to such a bet, of the times it faced one before
// anyone raised it.
type Style struct {
	VPIP       Count `json:"vpip"`
	PFR        Count `json:"pfr"`
	CBet       Count `json:"cbet"`
	FoldToCBet Count `json:"fold_to_cbet"`
}

// Versus is the chips that went between the challenger and one opponent,
// per hand they played together: a hand's chips go from the seats that
// lost them to the seats that won them, each loser's loss shared among
// the winners in proportion to what each won.
type Versus struct {
	Chips float64 `json:"chips"` // the challenger's, from this opponent, over their hands together
	BB100 float64 `json:"bb100"`
	SE2   float64 `json:"se2"`
}

// Opponent is one of the other bots over the hands it played with the
// challenger: its own result there, its style, and what went between it
// and the challenger.
type Opponent struct {
	Fingerprint string `json:"fingerprint"`
	Own         Net    `json:"own"`
	Style       Style  `json:"style"`
	You         Versus `json:"you"`
}

// Scores are the challenger's scores over a run.
type Scores struct {
	Hands     int        `json:"hands"`
	BigBlind  int        `json:"big_blind"` // chips; 0 if the database has no info row (no hand was committed)
	Split     Split      `json:"split"`
	Tables    []Table    `json:"tables"`
	Rank      Rank       `json:"rank"`
	Endings   Endings    `json:"endings"`
	Positions Positions  `json:"positions"`
	Style     Style      `json:"style"`     // the challenger's
	Opponents []Opponent `json:"opponents"` // in the order they first sit
}

// UnmarshalJSON reads what an older botpoker wrote too (see FromSE).
func (s *Scores) UnmarshalJSON(b []byte) error {
	b, _, err := FromSE(b)
	if err != nil {
		return err
	}
	type plain Scores
	return json.Unmarshal(b, (*plain)(s))
}

// FromSE is the JSON b, of scores or of a run's results, with an se2 for each
// se and no se left, and whether it had any. Until botpoker 0.4.0 the ± was
// one standard error, called se.
func FromSE(b []byte) ([]byte, bool, error) {
	if !bytes.Contains(b, []byte(`"se"`)) {
		return b, false, nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // a double would round a big number
	if err := dec.Decode(&v); err != nil {
		return nil, false, err
	}
	old := false
	var walk func(v any) error
	walk = func(v any) error {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				if err := walk(x); err != nil {
					return err
				}
			}
		case map[string]any:
			for _, x := range v {
				if err := walk(x); err != nil {
					return err
				}
			}
			if se, ok := v["se"].(json.Number); ok {
				x, err := se.Float64()
				if err != nil {
					return err
				}
				v["se2"], old = 2*x, true
				delete(v, "se")
			}
		}
		return nil
	}
	if err := walk(v); err != nil {
		return nil, false, err
	}
	b, err := json.Marshal(v)
	return b, old, err
}

// Every SE2 is 2 standard errors of the number it goes with, which is what ±
// means wherever one is shown. It is 0 where it isn't known.

// PlusMinus is an SE2 as every text has it, and "" for one that isn't known: of
// fewer than 2 hands, or of hands or tables that are all alike, which don't say
// how far the next would be.
func PlusMinus(se2 float64) string {
	switch {
	case se2 < 1e-6: // what is left of 0 after rounding too
		return ""
	case se2 < 0.05:
		return "<0.1"
	}
	return fmt.Sprintf("%.1f", se2)
}

// Rate is bb/100 and its ± from hands' nets in chips: their sum and the sum
// of their squares, over n hands, the hands taken as independent. A net of 0
// for the hands not counted makes it a share. A bot's result over several
// tables is Result's, not this.
func Rate(n int, sum, sq float64, bigBlind int) (bb100, se2 float64) {
	if n == 0 {
		return 0, 0
	}
	f := float64(n)
	mean := sum / f
	if n > 1 {
		se2 = 2 * math.Sqrt(max(0, (sq-sum*mean)/(f-1))/f) * 100 / float64(bigBlind)
	}
	return mean * 100 / float64(bigBlind), se2
}

// MinTables is the fewest tables whose spread says how noisy a result is. Over
// fewer, two or three alike by luck would make a wild result look exact.
const MinTables = 5

// Tables are a bot's results at tables, for the ± of its result over them.
type Tables struct {
	n                                 int
	hands, chips, hands2, chips2, mix float64 // sums of each, their squares and hands times chips
}

// Add adds a table where the bot played so many hands; one with none is no table.
func (t *Tables) Add(hands int, chips int64) {
	if hands > 0 {
		h, c := float64(hands), float64(chips)
		t.Plus(Tables{1, h, c, h * h, c * c, h * c})
	}
}

// Plus adds o's tables.
func (t *Tables) Plus(o Tables) {
	t.n += o.n
	t.hands, t.chips = t.hands+o.hands, t.chips+o.chips
	t.hands2, t.chips2, t.mix = t.hands2+o.hands2, t.chips2+o.chips2, t.mix+o.mix
}

// SE2 is the ± of the bb/100 over all the tables' hands, from how far each
// table is from it, a table weighing as its hands do; false under MinTables.
// The leaderboards and botpoker both show this one. Over tables of equal
// length it is 2 standard deviations of a table's bb/100 over √n.
func (t Tables) SE2(bigBlind int) (float64, bool) {
	if t.n < MinTables {
		return 0, false
	}
	n, mean := float64(t.n), t.chips/t.hands
	off := max(0, t.chips2-2*mean*t.mix+mean*mean*t.hands2) // the squares of chips - mean*hands
	return 2 * math.Sqrt(off*n/(n-1)) / t.hands * 100 / float64(bigBlind), true
}

// Result is a bot's bb/100 over tables and its ±: the tables' SE2, or Rate's
// if they are too few.
func Result(n int, sum, sq float64, tables Tables, bigBlind int) (bb100, se2 float64) {
	bb100, se2 = Rate(n, sum, sq, bigBlind)
	if x, ok := tables.SE2(bigBlind); ok {
		se2 = x
	}
	return bb100, se2
}
