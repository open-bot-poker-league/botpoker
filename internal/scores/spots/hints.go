package spots

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

// A spot is a hint if the bot was in it often enough, and what it won there is
// below 0, what folding would have won, by more than its ±.
const (
	HintHands = 30
	maxHints  = 3
)

// spot is a decision's kind.
type spot struct{ street, had, did int }

// inSpot is what a hand won from its decision in a spot on.
type inSpot struct {
	hand  int32 // in the order of hints.add
	table int32
	no    int32 // its number at the table
	chips int64
}

// hints finds the spots where folding would have been better.
type hints struct {
	hands int32
	in    map[spot][]inSpot
}

func (h *hints) add(table, number int, ds []decision) {
	if h.in == nil {
		h.in = map[spot][]inSpot{}
	}
	for _, d := range ds {
		k := spot{d.street, d.had, d.did}
		h.in[k] = append(h.in[k], inSpot{h.hands, int32(table), int32(number), d.chips})
	}
	h.hands++
}

// Behind is a hand behind a hint, and what it won from there on.
type Behind struct {
	Table, Number int
	Net           float64
}

// tooFew is whether no kind of decision came up often enough to be a hint.
func (h *hints) tooFew() bool {
	for _, in := range h.in {
		if len(in) >= HintHands {
			return false
		}
	}
	return true
}

// worst are the hints, the one that cost the most first, and the hands behind
// each, those that cost the most first. A hand counts for one hint only, so
// what a hand lost isn't said twice.
func (h *hints) worst(bigBlind float64) (out []Hint, behind [][]Behind) {
	used := map[int32]bool{}
	for len(out) < maxHints {
		var best Hint
		var at spot
		for k, in := range h.in {
			var sum, sq float64
			n := 0
			for _, x := range in {
				if !used[x.hand] {
					bb := float64(x.chips) / bigBlind
					n, sum, sq = n+1, sum+bb, sq+bb*bb
				}
			}
			if n < HintHands {
				continue
			}
			mean := sum / float64(n)
			se2 := 2 * math.Sqrt(max(0, sq-sum*mean)/float64(n-1)/float64(n))
			if mean >= -se2 {
				continue
			}
			if best.Hands == 0 || cmp.Or(cmp.Compare(sum, best.Net), cmp.Compare(k.street, at.street), cmp.Compare(k.had, at.had), cmp.Compare(k.did, at.did)) < 0 {
				at, best = k, Hint{Text: k.text(), Street: k.street, Had: k.had, Did: k.did, Hands: n, Net: sum, Mean: mean, SE2: se2}
			}
		}
		if best.Hands == 0 {
			break
		}
		var hands []Behind
		for _, x := range h.in[at] {
			if !used[x.hand] {
				used[x.hand] = true
				hands = append(hands, Behind{int(x.table), int(x.no), float64(x.chips) / bigBlind})
			}
		}
		slices.SortStableFunc(hands, func(a, b Behind) int { return cmp.Compare(a.Net, b.Net) })
		out, behind = append(out, best), append(behind, hands)
	}
	return out, behind
}

// text is a spot in words: "Called a bet with middle pair on the river".
func (k spot) text() string {
	if k.street == 0 {
		return fmt.Sprintf("%s with %s before the flop", words.First[k.did], words.DealtWith[k.had])
	}
	return fmt.Sprintf("%s with %s on the %s", words.Did[k.street][k.did], strings.ToLower(words.Held[k.had]), words.Streets[k.street])
}
