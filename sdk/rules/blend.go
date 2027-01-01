package rules

import (
	"fmt"
	"slices"
	"strings"
)

// blendWarnings warns of the mistake the rule language makes easy: a base
// with no hand condition written as "everything else" for another base's
// spot. There is no "otherwise": wherever the other base holds, this one
// holds too, whatever the hand, and the two blend (the README's "There is
// no otherwise"). The warning is for a base without a hand condition that
// holds everywhere a base with one does; one that only overlaps it, or
// that says hand: any, is taken as meant. A base whose hand condition
// takes any hand is hand-free too, so it is never the one blended into.
func blendWarnings(rules []*Rule) []Problem {
	var ws []Problem
	for _, h := range rules {
		if h.Kind != Base || hasHand(h) {
			continue
		}
		var under []*Rule
		for _, x := range rules {
			if x != h && x.Kind == Base && hasHand(x) && !anyHand(x) && covers(h, x) {
				under = append(under, x)
			}
		}
		if len(under) == 0 {
			continue
		}
		x := under[0]
		also, fix := "", "give it the rest of the range, "+complement(x)
		if len(under) > 1 {
			names := make([]string, len(under)-1)
			for i, u := range under[1:] {
				names[i] = fmt.Sprintf("%q", u.Name)
			}
			also = fmt.Sprintf(" (and of %s)", strings.Join(names, ", "))
			fix = fmt.Sprintf("write it once for each of those rules' spots, with the rest of that rule's range (for %q: %s)", x.Name, complement(x))
		}
		ws = append(ws, Problem{Line: h.Line, Col: h.Col, Rule: h.Name, Msg: fmt.Sprintf(
			"it has no hand condition, so it holds for every hand of %q (line %d)%s and blends with it there; "+
				"rules have no \"otherwise\". To play it only for the hands left over, %s. To blend on purpose, say  hand: any",
			x.Name, x.Line, also, fix)})
	}
	return ws
}

func hasHand(r *Rule) bool {
	return slices.ContainsFunc(r.When, func(c Cond) bool { return c.Key == "hand" })
}

// anyHand reports whether r's hand condition names any: it holds for
// every hand.
func anyHand(r *Rule) bool {
	return slices.ContainsFunc(r.When, func(c Cond) bool { return c.Key == "hand" && slices.Contains(c.words, "any") })
}

// complement says how to write the hands r's hand condition leaves
// out: a condition to copy when it is one word or range written plainly
// (not a list, no "not", no "and"; spaces around it ignored, as the
// parser ignores them), else in words.
func complement(r *Rule) string {
	for _, c := range r.When {
		if t := strings.TrimSpace(c.Text); c.Key == "hand" && !strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "not ") && !strings.Contains(t, " and ") {
			return fmt.Sprintf(" hand: \"not %s\"", t)
		}
	}
	return "a hand condition that holds for exactly the hands that rule's does not"
}

// covers reports whether h holds wherever x does, hands aside: each of
// h's conditions is one x has with the same or fewer words, or the same
// text, or one whose words cover every value its key can take.
func covers(h, x *Rule) bool {
	for _, c := range h.When {
		i := slices.IndexFunc(x.When, func(d Cond) bool { return d.Key == c.Key })
		switch {
		case i >= 0 && x.When[i].Text == c.Text:
		case i >= 0 && c.words != nil && x.When[i].words != nil:
			for _, w := range x.When[i].words {
				if !slices.Contains(c.words, w) {
					return false
				}
			}
		case i < 0 && c.words != nil && everyValue[c.Key] != nil:
			for _, w := range everyValue[c.Key] {
				if !slices.Contains(c.words, w) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// everyValue is every value a word condition takes in every spot at a
// table of six: a condition naming all of them holds always. Conditions
// that hold in no word in some spots are left out: opener (no one has
// opened), villain_position (no villain), aggressor (before the flop).
// in_position and multiway take one value, so never name both.
var everyValue = map[string][]string{
	"street":   condWords["street"],
	"position": sixSeats,
	"hero_was": condWords["hero_was"],
	"pot_type": condWords["pot_type"],
}

var sixSeats = []string{"UTG", "HJ", "CO", "BTN", "SB", "BB"}
