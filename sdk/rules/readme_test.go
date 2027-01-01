package rules

import (
	"os"
	"strings"
	"testing"
)

// readmeBook is the rule file behind the README's trace example.
const readmeBook = `rules:
  - name: value top pair+
    when: {street: flop, hand: [top_pair, strong]}
    play: [raise 2/3 pot 70%, call]
  - name: semibluff draws
    when: {street: flop, hand: draw, action: bet}
    play: [raise 3x 60%, call]
  - name: raise small cbets more
    kind: modifier
    when: {street: flop, action: cbet, bet: small}
    adjust: {raise: x1.5}
`

// readmeTrace is the README's trace example as the bot prints it: the
// CO opens, the BTN calls, the blinds fold; on the flop the CO bets 200
// and the BTN, holding AhTh on Td7h2h, decides.
func readmeTrace(t *testing.T) string {
	t.Helper()
	sp := spotAfter(t, "f f r250 c f f r200")
	s := sp.State
	s.Hole = holeCards(t, "Ah Th")
	s.Board = parseCards(t, "Td 7h 2h")
	return book(t, readmeBook).Decide(NewSpot(s, sp.Book, sp.Stats)).String()
}

// The README's trace example is what the bot prints for that spot.
func TestREADMETrace(t *testing.T) {
	got := readmeTrace(t)
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "```\n"+got+"\n```") {
		t.Errorf("the README's trace example is not what the bot prints; it prints:\n%s", got)
	}
}

// readmeSays checks that the README has text, word for word.
func readmeSays(t *testing.T, text string) {
	t.Helper()
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), text) {
		t.Errorf("the README doesn't say:\n%s", text)
	}
}

// What the README says of the players behind: a label or a stat is about
// every one of them, and "not" about the group. A stat takes no "not".
func TestREADMEBehind(t *testing.T) {
	readmeSays(t, "- `behind` is every player still to act after you on this street.\n"+
		"  `behind: nit` holds when every one of them is a nit. `not` is about the\n"+
		"  group as a whole: `behind: not nit` holds when at least one of them isn't.\n"+
		"  A stat must hold for every one.")
	const labels = "labels:\n  nit: {vpip: \"< 15% min 50\"}\n"
	rule := func(cond string) string {
		return labels + "rules:\n  - name: r\n    when: {" + cond + "}\n    play: call\n"
	}
	nit, loose, unknown := Count{0, 50}, Count{50, 50}, Count{0, 49}
	for _, c := range []struct {
		name           string
		btn, sb, bb    Count
		nits, not, low bool
	}{
		{"all nits", nit, nit, nit, true, false, true},
		{"one is loose", nit, loose, nit, false, true, false},
		{"one is a nit", loose, loose, nit, false, true, false},
		{"none is", loose, loose, loose, false, true, false},
		{"one has too few chances", nit, unknown, nit, false, true, false},
	} {
		sp := spotAfter(t, "f r250") // the CO decides, with the BTN, SB and BB behind
		sp.Stats = NewStats()
		for seat, n := range []Count{c.btn, c.sb, c.bb} {
			sp.Stats.chairs[seat] = &chair{hands: n.Of, stat: map[string]*Count{"vpip": &n}}
		}
		for cond, want := range map[string]bool{
			"behind: nit":                   c.nits,
			"behind: not nit":               c.not,
			"behind.vpip: \"< 15% min 50\"": c.low,
		} {
			if got := book(t, rule(cond)).Rules[0].When[0].Match(sp); got != want {
				t.Errorf("%s: %s: %v, want %v", c.name, cond, got, want)
			}
		}
	}
	for _, cond := range []string{"bb.vpip: \"not > 50% min 3\"", "behind.vpip: \"not < 15% min 50\""} {
		if _, err := Parse("test.yaml", []byte(rule(cond))); err == nil || !strings.Contains(err.Error(), `"not" is not a number`) {
			t.Errorf("%s: %v", cond, err)
		}
	}
}

// The README's sentence on a condition about a player who isn't there, for
// each way to name one: what it says of every word is what matches.
func TestREADMENoSuchPlayer(t *testing.T) {
	readmeSays(t, "If there's no such player, or no villain, `none` matches, and `any`, a label\n"+
		"or a stat doesn't. `not` turns that around, for words but not for stats:\n"+
		"`btn: not nit` also matches when there's no such player, or too few chances\n"+
		"to tell. `btn: any and not nit` needs a player there.")
	// The big blind, last to act, in a pot nobody raised and the BTN folded;
	// and the CO after a raise, with players behind.
	gone, there := spotAfter(t, "f f c f c"), spotAfter(t, "f r250")
	gone.Stats, there.Stats = NewStats(), NewStats()
	// Everyone is seen, and no one has the hands to be a nit.
	const labels = "labels:\n  seen: {hands: \">= 0\"}\n  nit: {vpip: \"< 15% min 50\"}\n"
	for _, who := range []string{"villain", "behind", "btn"} {
		for _, c := range []struct {
			cond        string
			gone, there bool
		}{
			{": none", true, false},
			{": any", false, true},
			{": seen", false, true},
			{".hands: \">= 0\"", false, true},
			{": not none", false, true},
			{": not any", true, false},
			{": not seen", true, false},
			{": not nit", true, true},
			{": any and not nit", false, true},
		} {
			b := book(t, labels+"rules:\n  - name: r\n    when: {"+who+c.cond+"}\n    play: call\n")
			match := b.Rules[0].When[0].Match
			if g, h := match(gone), match(there); g != c.gone || h != c.there {
				t.Errorf("%s%s: %v with no such player and %v with one, want %v and %v", who, c.cond, g, h, c.gone, c.there)
			}
		}
	}
}

// The README says that a position is the player there, if that isn't you: on
// the button, btn names no one.
func TestREADMEYourOwnSeat(t *testing.T) {
	readmeSays(t, "- A position in lower case, such as `bb` or `btn`, is the player there, if\n"+
		"  that isn't you: `bb.3bet: \"< 8% min 30\"`.")
	you, other := spotAfter(t, "f f f"), spotAfter(t, "f f") // the BTN decides, and the CO before it
	you.Stats, other.Stats = NewStats(), NewStats()
	const labels = "labels:\n  seen: {hands: \">= 0\"}\n  nit: {vpip: \"< 15% min 50\"}\n"
	for _, c := range []struct {
		cond       string
		you, other bool
	}{
		{"btn: none", true, false},
		{"btn: any", false, true},
		{"btn: seen", false, true},
		{"btn.hands: \">= 0\"", false, true},
		{"btn: not nit", true, true},
		{"btn: any and not nit", false, true},
	} {
		match := book(t, labels+"rules:\n  - name: r\n    when: {"+c.cond+"}\n    play: call\n").Rules[0].When[0].Match
		if y, o := match(you), match(other); y != c.you || o != c.other {
			t.Errorf("%s: %v on the button and %v before it, want %v and %v", c.cond, y, o, c.you, c.other)
		}
	}
}

// readmeNoOtherwise is the README's "no otherwise" example: a fold rule
// with no hand condition, which takes part with KK too.
const readmeNoOtherwise = `rules:
  - name: open UTG
    when: {street: preflop, position: UTG, action: unopened, hand: top 16%}
    play: raise 2.25bb
  - name: UTG folds
    when: {street: preflop, position: UTG, action: unopened}
    play: fold
`

// The README's "no otherwise" example is its book and what the bot prints
// for it, UTG holding KK.
func TestREADMENoOtherwise(t *testing.T) {
	got := book(t, readmeNoOtherwise).Decide(spotAfter(t, "")).String()
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	example := "```yaml\n" + strings.TrimPrefix(readmeNoOtherwise, "rules:\n") + "```\n\nKK at UTG gets both:\n\n```\n" + got + "\n```"
	if !strings.Contains(string(readme), example) {
		t.Errorf("the README's no-otherwise example is not this book and what the bot prints:\n%s", example)
	}
}
