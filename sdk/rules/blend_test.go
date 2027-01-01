package rules

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The chart a coach first wrote: two "fold the rest" rules with no hand
// condition, each blending into the rules it was meant to complete.
func TestBlendWarnings(t *testing.T) {
	src, err := os.ReadFile("testdata/blend/chart.yaml")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Parse("chart.yaml", src)
	if err != nil {
		t.Fatal(err)
	}
	got := b.WarningsText()
	want := []string{
		`chart.yaml:14:5: warning: rule "fold the rest unopened": it has no hand condition, so it holds for every hand of "open UTG" (line 5) (and of "open HJ", "open SB") and blends with it there;`,
		`(for "open UTG":  hand: "not 77+, ATs+, KQs, AJo+, KQo")`,
		`chart.yaml:23:5: warning: rule "fold the rest facing an open": it has no hand condition, so it holds for every hand of "3bet value in position" (line 17) (and of "defend the big blind") and blends with it there;`,
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("warnings lack %q:\n%s", w, got)
		}
	}
	// The cbet rule only overlaps the value bet (it asks for the raiser,
	// heads-up, on the flop): taken as meant.
	if n := strings.Count(got, "\n") + 1; len(b.Warnings) != 2 || n != 2 {
		t.Errorf("%d warnings, want 2:\n%s", len(b.Warnings), got)
	}
	// KK under the gun: the blend the warning is about.
	if d := b.Decide(spotAfter(t, "")).String(); !strings.Contains(d, `base     "fold the rest unopened"`) {
		t.Errorf("KK at UTG: the fold rule does not take part:\n%s", d)
	}
	// The README's example of the mistake warns too, as the README shows.
	b, err = Parse("chart.yaml", []byte(readmeNoOtherwise))
	if err != nil {
		t.Fatal(err)
	}
	w, _, _ := strings.Cut(b.WarningsText(), ";")
	if !strings.Contains(w, `rule "UTG folds": it has no hand condition, so it holds for every hand of "open UTG"`) ||
		!strings.Contains(readFile(t, "README.md"), "```\n"+w+"; ...\n```") {
		t.Errorf("the README does not show the example's warning, %q", w)
	}
}

// The same chart with each fold given the rest of the range, or marked
// hand: any to blend on purpose: no warning.
func TestNoBlendWarnings(t *testing.T) {
	cases := map[string]string{
		"chart": strings.NewReplacer(
			"position: [UTG, HJ, CO, BTN, SB]}", "position: UTG, hand: \"not 77+, ATs+, KQs, AJo+, KQo\"}",
			"position: [UTG, HJ, CO, BTN, SB, BB]}", "position: [UTG, HJ, CO, BTN, SB, BB], hand: any}",
		).Replace(readFile(t, "testdata/blend/chart.yaml")),
		"readme default": "rules:\n  - name: open UTG\n    when: {street: preflop, position: UTG, action: unopened, hand: top 16%}\n    play: raise 2.25bb\n  - name: UTG folds\n    when: {street: preflop, position: UTG, action: unopened, hand: not top 16%}\n    play: fold\n",
		"narrower":       "rules:\n  - name: open\n    when: {street: preflop, action: unopened, hand: top 16%}\n    play: raise 2.25bb\n  - name: UTG folds\n    when: {street: preflop, position: UTG, action: unopened}\n    play: fold\n",
		"a modifier":     "rules:\n  - name: open UTG\n    when: {street: preflop, position: UTG, action: unopened, hand: top 16%}\n    play: raise 2.25bb\n  - name: bigger\n    kind: modifier\n    when: {street: preflop, position: UTG}\n    adjust: {size: x1.2}\n",
	}
	for name, src := range cases {
		b, err := Parse(name, []byte(src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w := b.WarningsText(); w != "" {
			t.Errorf("%s: %s", name, w)
		}
	}
}

// A condition that names every word of a key that is unset in some
// spots (no opener before anyone opens, no villain, no aggressor before
// the flop) does not hold everywhere, so it covers nothing: in a real
// unopened spot the hand rule holds and the hand-free rule does not.
func TestNoBlendWhereAKeyCanBeUnset(t *testing.T) {
	const open = "  - name: open\n    when: {street: preflop, action: unopened, hand: top 16%}\n    play: raise 2.25bb\n"
	for key, words := range map[string]string{
		"opener":           "[UTG, UTG1, MP, LJ, HJ, CO, BTN, SB, BB]",
		"villain_position": "[UTG, UTG1, MP, LJ, HJ, CO, BTN, SB, BB]",
		"aggressor":        "[hero, villain, none]",
	} {
		b := book(t, "rules:\n"+open+"  - name: folds\n    when: {street: preflop, action: unopened, "+key+": "+words+"}\n    play: fold\n")
		if w := b.WarningsText(); w != "" {
			t.Errorf("%s: %s", key, w)
		}
		sp := spotAfter(t, "")
		if !b.Rules[0].When[2].Match(sp) || b.Rules[1].When[2].Match(sp) {
			t.Errorf("%s: in an unopened spot the open rule's hand should hold (KK) and the %s condition should not", key, key)
		}
	}
}

// The way out the warning offers is a condition to copy only when it is
// the plain complement; a list, a "not" or an "and" gets words instead,
// since "not" in front of them would mean something else or not parse.
func TestBlendWarningComplement(t *testing.T) {
	for hand, want := range map[string]string{
		`"77+, AK"`:              `hand: "not 77+, AK"`,
		`top 16%`:                `hand: "not top 16%"`,
		`"AA and KK"`:            "a hand condition that holds for exactly the hands that rule's does not",
		`"  not top 16%"`:        "a hand condition that holds for exactly the hands that rule's does not",
		`" top 16% "`:            `hand: "not top 16%"`,
		`[top_pair, flush_draw]`: "a hand condition that holds for exactly the hands that rule's does not",
		`not top 16%`:            "a hand condition that holds for exactly the hands that rule's does not",
	} {
		b := book(t, "rules:\n  - name: open\n    when: {street: preflop, position: UTG, hand: "+hand+"}\n    play: raise 2.25bb\n  - name: folds\n    when: {street: preflop, position: UTG}\n    play: fold\n")
		if w := b.WarningsText(); !strings.Contains(w, want) {
			t.Errorf("hand %s: %s", hand, w)
		}
	}
}

// The coverage rules, case by case: a condition the hand rule has with
// the same text (here a number) or as the same truth value (spelled any
// way YAML reads it) is covered; a hand rule that is not a base, or whose
// hand is any, is never the one blended into.
func TestBlendCoverage(t *testing.T) {
	const fold = "  - name: folds\n    when: {street: preflop, %s}\n    play: fold\n"
	for _, c := range []struct {
		name, hand, other string
		warns             bool
	}{
		{"same number", "    when: {street: preflop, call: \">2\", hand: top 16%}\n    play: call\n", "call: \">2\"", true},
		{"other number", "    when: {street: preflop, call: \">2\", hand: top 16%}\n    play: call\n", "call: \">3\"", false},
		{"true as 1", "    when: {street: preflop, in_position: true, hand: top 16%}\n    play: call\n", "in_position: \"1\"", true},
		{"True", "    when: {street: preflop, in_position: True, hand: top 16%}\n    play: call\n", "in_position: true", true},
		{"false", "    when: {street: preflop, in_position: true, hand: top 16%}\n    play: call\n", "in_position: false", false},
		{"a modifier", "    kind: modifier\n    when: {street: preflop, position: UTG, hand: top 16%}\n    adjust: {raise: x2}\n", "position: UTG", false},
		{"an override", "    kind: override\n    when: {street: preflop, position: UTG, hand: top 16%}\n    play: call\n", "position: UTG", false},
		{"hand any", "    when: {street: preflop, position: UTG, hand: any}\n    play: call\n", "position: UTG", false},
		{"hand any in a list", "    when: {street: preflop, position: UTG, hand: [any, AA]}\n    play: call\n", "position: UTG", false},
		{"hand list", "    when: {street: preflop, position: UTG, hand: [AA, KK]}\n    play: call\n", "position: UTG", true},
	} {
		src := "rules:\n  - name: plays\n" + c.hand + fmt.Sprintf(fold, c.other)
		b, err := Parse(c.name, []byte(src))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if warns := len(b.Warnings) > 0; warns != c.warns {
			t.Errorf("%s: warns %v, want %v: %s", c.name, warns, c.warns, b.WarningsText())
		}
	}
}

// hand: any holds for every hand.
func TestHandAny(t *testing.T) {
	b := book(t, "rules:\n  - name: all\n    when: {hand: any}\n    play: fold\n")
	if !b.Rules[0].When[0].Match(spotAfter(t, "")) || !b.Rules[0].When[0].Match(spotAfter(t, "c c c c c k")) {
		t.Error("hand: any does not hold")
	}
}

// Every book in the tree parses without a warning.
func TestBooksHaveNoBlendWarnings(t *testing.T) {
	books, _ := filepath.Glob("../../starterbots/*/book.yaml")
	if len(books) == 0 {
		t.Fatal("no books found")
	}
	for _, f := range books {
		b, err := Parse(f, []byte(readFile(t, f)))
		if err != nil {
			t.Fatal(err)
		}
		if w := b.WarningsText(); w != "" {
			t.Error(w)
		}
	}
}

func readFile(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
