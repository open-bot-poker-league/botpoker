package spots

import (
	"fmt"
	"strings"

	"github.com/open-bot-poker-league/botpoker/engine"
)

const (
	ten, queen, ace = 8, 10, 12 // engine's ranks
	straight, quads = 4, 7      // engine's categories
)

// dealt is what two cards are, as an index into Names.Dealt.
func dealt(hole []engine.Card) int {
	a, b := hole[0], hole[1]
	if b.Rank() > a.Rank() {
		a, b = b, a
	}
	switch {
	case a.Rank() == b.Rank() && a.Rank() >= ten:
		return 0
	case a.Rank() == b.Rank():
		return 1
	case a.Rank() == ace && b.Rank() >= queen:
		return 2
	case a.Rank() == ace:
		return 3
	case b.Rank() >= ten:
		return 4
	case a.Suit() == b.Suit() && a.Rank()-b.Rank() <= 2:
		return 5
	}
	return 6
}

// The places in Names.Held.
const (
	twoPair = iota
	overpair
	topPair
	middlePair
	lowPair
	draw
	nothing
)

// held is what two cards make with a board of 3 to 5, as an index into
// Names.Held. It counts what the two cards add: a pair on the board, or a hand
// that the board has by itself, is nobody's.
func held(hole, board []engine.Card) int {
	on := [13]int{} // the board's cards of each rank
	hi, lo := 0, ace
	for _, c := range board {
		on[c.Rank()]++
		hi, lo = max(hi, c.Rank()), min(lo, c.Rank())
	}
	a, b := hole[0].Rank(), hole[1].Rank()

	strength := engine.Strength(hole, board)
	switch cat := engine.HandCategory(strength); {
	case cat == quads: // a kicker beside the board's four isn't a hand
		for _, r := range []int{a, b} {
			mine := 1
			if a == b {
				mine = 2
			}
			if on[r]+mine == 4 {
				return twoPair
			}
		}
	case cat >= straight && (len(board) < 5 || strength > engine.Strength(nil, board)):
		return twoPair
	}

	place := func(rank int) int {
		switch rank {
		case hi:
			return topPair
		case lo:
			return lowPair
		}
		return middlePair
	}
	switch {
	case a == b && on[a] > 0:
		return twoPair // a set
	case a == b && a > hi:
		return overpair
	case a == b && a < lo:
		return lowPair
	case a == b:
		return middlePair
	case on[a] > 0 && on[b] > 0, on[a] > 1, on[b] > 1:
		return twoPair
	case on[a] > 0:
		return place(a)
	case on[b] > 0:
		return place(b)
	case len(board) < 5 && drawing(hole, board):
		return draw
	}
	return nothing
}

// drawing is whether the two cards are part of four to a flush, or of four in
// a row that a card at either end completes.
func drawing(hole, board []engine.Card) bool {
	var suits [4]int
	var ranks [13]bool
	for _, cs := range [][]engine.Card{hole, board} {
		for _, c := range cs {
			suits[c.Suit()]++
			ranks[c.Rank()] = true
		}
	}
	for _, c := range hole {
		if suits[c.Suit()] == 4 {
			return true
		}
	}
	for lo := 0; lo+3 < ace; lo++ { // jack to ace has one end only
		if !ranks[lo] || !ranks[lo+1] || !ranks[lo+2] || !ranks[lo+3] {
			continue
		}
		for _, c := range hole {
			if c.Rank() >= lo && c.Rank() <= lo+3 {
				return true
			}
		}
	}
	return false
}

// parseCards reads cards as session.sqlite has them, "As Td".
func parseCards(s string) ([]engine.Card, error) {
	var cards []engine.Card
	for _, f := range strings.Fields(s) {
		c, err := engine.ParseCard(f)
		if err != nil {
			return nil, err
		}
		cards = append(cards, c)
	}
	if len(cards) > 5 {
		return nil, fmt.Errorf("%d cards in %q", len(cards), s)
	}
	return cards, nil
}
