package spots

import "math"

// Sums are what a run's hands add up to, for a summary of it.
type Sums struct {
	Hands     int
	All       Sum
	Had, Did  [4][]Sum // by street, then as Names.Dealt or Held, and as Names.Did
	Positions []Sum
	Endings   []Sum
	River     []RiverSum
	Opponents []OpponentSum // as Run.Opponents
	You       Styles
	Behind    [][]Behind // the hands behind each of Run.Hints
}

// Sum is some hands' number, and what they won or lost.
type Sum struct {
	N             int
	Net, Pot, se2 float64
}

// newSum is n hands that come to net and pot, their nets' squares to sq. All
// three are whole numbers, of which unit make a big blind (its square for sq).
func newSum(n int, net, pot, sq, unit float64) Sum {
	return Sum{n, net / unit, pot / unit, se2(float64(n), net, sq) / unit}
}

// se2 is the ± of the mean of n whole numbers, by their sum and the sum of their
// squares: 2 standard errors, 0 for a single one. A run's page has the same steps
// in the same order, or a ± halfway between two that are shown could be either.
func se2(n, sum, squares float64) float64 {
	if n < 2 {
		return 0
	}
	return 2 * math.Sqrt(max(0, squares-float64(sum*sum)/n)/(n-1)/n)
}

// Mean is the net of a hand.
func (s Sum) Mean() float64 { return s.Net / float64(max(1, s.N)) }

// SE2 is Mean's ±, 2 standard errors: 0 for a single hand.
func (s Sum) SE2() float64 { return s.se2 }

// ClearHands is the least number of hands that says anything about a spot.
const ClearHands = 200

// Clear is whether s says that the bot wins or loses there: with enough hands,
// and by more than its ±. A mean of 0 never does.
func (s Sum) Clear() bool { return isClear(s.N, s.Mean(), s.SE2()) }

// Clear is the same of a result, by its own ±, which may be from its tables.
func (r Result) Clear() bool { return isClear(r.Hands, r.BB100, r.SE2) }

func isClear(n int, mean, se2 float64) bool { return n >= ClearHands && math.Abs(mean) > se2 }

// RiverSum is how often, and for how much, the bot called or folded so.
type RiverSum struct {
	N  int
	BB float64
}

// OpponentSum is one opponent, over the hands that it and the coach's bot
// were both dealt.
type OpponentSum struct {
	Hands     int
	From, Net Sum // as Against's
	Style     Styles
	// The folds after the flop between the two, to a bet of the other.
	ItFolded, ItFoldedBest, YouFolded, YouFoldedBest int
}

// Styles is how many hands have each of Flags.
type Styles struct{ Chose, Raised, CouldCBet, CBet, FacedCBet, FoldedCBet int }
