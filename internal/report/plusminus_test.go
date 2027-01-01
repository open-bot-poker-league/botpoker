package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
)

// pairs collects every number under v that has a ±, with it, as printed.
func pairs(v reflect.Value, into map[string]bool) {
	add := func(x, se2 float64) {
		is := fmt.Sprintf("±%.1f", se2)
		switch {
		case se2 == 0: // it isn't known, and none is shown
			return
		case is == "±0.0":
			is = "±<0.1"
		}
		into[signed(x)+is] = true
		into[fmt.Sprintf("%.2f", x)+is] = true
		into[fmt.Sprintf("%.1f", x)+is] = true
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			pairs(v.Elem(), into)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			pairs(v.Index(i), into)
		}
	case reflect.Struct:
		if !v.CanInterface() {
			return
		}
		switch x := v.Interface().(type) {
		case spots.Sum:
			add(x.Mean(), x.SE2())
			return
		case scores.Count:
			p, se2 := proportion(x)
			into[fmt.Sprintf("%s±%.1f", p, se2)] = true
			return
		}
		if se2 := v.FieldByName("SE2"); se2.IsValid() {
			for _, name := range []string{"BB100", "Mean"} {
				if x := v.FieldByName(name); x.IsValid() {
					add(x.Float(), se2.Float())
				}
			}
		}
		for i := range v.NumField() {
			pairs(v.Field(i), into)
		}
	}
}

var (
	inline = regexp.MustCompile(`([+-]?[\d,.]+%?)(?: bb/100| of \d+,)? ± (<?[\d.]+)`)
	number = regexp.MustCompile(`[+-]?<?\d[\d,.]*%?`)
	place  = regexp.MustCompile(` of \d `) // in "3.5 of 6"
)

// shown are the numbers with a ± in a text, those in a table by their column.
func shown(text string) (out []string) {
	say := func(x, se2 string) { out = append(out, strings.ReplaceAll(x, ",", "")+"±"+se2) }
	var ends []int // of the columns headed ±, in the table being read
	for _, line := range strings.Split(text, "\n") {
		for _, m := range inline.FindAllStringSubmatch(line, -1) {
			say(m[1], m[2])
		}
		runes := []rune(line)
		if strings.Contains(line, "  ± ") || strings.HasSuffix(line, "  ±") {
			ends = nil
			for i, r := range runes {
				if r == '±' {
					ends = append(ends, i+1)
				}
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			ends = nil
		}
		if strings.Contains(line, "±") {
			continue
		}
		for _, end := range ends {
			if len(runes) < end || !strings.HasPrefix(line, "  ") && line[0] != '*' { // no row of it
				continue
			}
			found := number.FindAllString(place.ReplaceAllString(string(runes[:end]), " "), -1)
			if k := len(found); k > 1 && strings.HasSuffix(string(runes[:end]), found[k-1]) {
				say(found[k-2], found[k-1])
			}
		}
	}
	return out
}

// wrong are the ± in text that aren't their number's of those allowed.
func wrong(text string, allowed map[string]bool) (out []string) {
	for _, s := range shown(text) {
		if !allowed[s] {
			out = append(out, s)
		}
	}
	return out
}

// Every ± botpoker writes is 2 standard errors of the number before it.
func TestEveryPlusMinus(t *testing.T) {
	runs := []Named{named(t, "a", 1, 5), named(t, "b", 2, 6), named(t, "c", 3, 7)}
	for i := range runs {
		r := &runs[i].Results
		var n int
		var sum, squares float64
		var tables scores.Tables
		for _, x := range r.Scores.Tables {
			n, sum = n+x.Hands, sum+float64(x.Chips)
			squares += math.Pow(x.SE2/2, 2)*float64(x.Hands)*float64(x.Hands-1) + math.Pow(float64(x.Chips), 2)/float64(x.Hands)
			tables.Add(x.Hands, x.Chips)
		}
		r.Defenders = nil
		for _, s := range r.Seats[1:] {
			r.Defenders = append(r.Defenders, s.Fingerprint)
		}
		me := &r.Seats[0]
		me.Chips = int64(sum)
		me.BB100, me.SE2 = scores.Result(n, sum, squares, tables, r.Scores.BigBlind)
	}
	one := runs[0].Results
	run, sums, _, err := bySpots(t.Context(), one, true)
	if err != nil {
		t.Fatal(err)
	}
	views := views(t, one, false)
	s, page, summary := several(t, runs...)
	parts, err := Choose(runs)
	if err != nil {
		t.Fatal(err)
	}
	_, together, _, err := parts.counted().together(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, v := range []any{one, *run, *sums, *page, *together} {
		pairs(reflect.ValueOf(v), allowed)
	}
	rank := one.Scores.Rank
	allowed[fmt.Sprintf("%.1f±%.1f", rank.Mean, rank.SE2)] = true

	texts := map[string]string{"summary.md": readFileString(t, views.Summary), "summary.md of several": summary, "report of several": text(t, s)}
	for name, print := range map[string]func(*bytes.Buffer) error{
		"run log": func(b *bytes.Buffer) error { return Summary(b, one) },
		"report":  func(b *bytes.Buffer) error { return Full(b, one) },
	} {
		var b bytes.Buffer
		if err := print(&b); err != nil {
			t.Fatal(err)
		}
		texts[name] = b.String()
	}
	for name, text := range texts {
		if n := len(shown(text)); n < 4 {
			t.Errorf("%s: only %d ± found:\n%s", name, n, text)
		}
		if bad := wrong(text, allowed); bad != nil {
			t.Errorf("%s: %q aren't 2 standard errors:\n%s", name, bad, text)
		}
		for _, old := range []string{"two ±", "is the standard error", "estimated standard error"} {
			if strings.Contains(text, old) {
				t.Errorf("%s says %q", name, old)
			}
		}
	}

	// One standard error, planted: in the run's result, and in a table's row.
	planted := one
	planted.Seats = append([]Seat{}, one.Seats...)
	planted.Seats[0].SE2 /= 2
	var b bytes.Buffer
	if err := Full(&b, planted); err != nil {
		t.Fatal(err)
	}
	if bad := wrong(b.String(), allowed); len(bad) != 2 { // the result, and the endings' last row
		t.Errorf("a planted standard error: found %q", bad)
	}
}

// What rounds to 0 has no minus, in the summary's rows of a street too.
func TestNoMinusZero(t *testing.T) {
	for x, want := range map[float64]string{-0.004: "0.00", -0.006: "-0.01", 0: "0.00", 0.004: "0.00", -10: "-10.00", -100.004: "-100.00"} {
		var of figures.Bot
		of.Hands = 1000
		of.Dealt[0] = figures.Sum{N: 1000, Net: int64(math.Round(x * 100 * 1000)), Sq: 1e12}
		run := spots.Run{Names: spots.Words()}
		rows := panelRows("had-preflop", &run, spots.SumsOf(&of, 100))
		if len(rows) != 1 || !strings.HasPrefix(rows[0][3], want+" ± ") {
			t.Errorf("%v: %q, not %s", x, rows, want)
		}
	}
}

// The ± of the summary's rows of a street, worked out here from the hands.
func TestAStreetsPlusMinus(t *testing.T) {
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	var run spots.Run
	writeHTML = func(_ io.Writer, r *spots.Run) error { run = *r; return nil }
	summary := readFileString(t, views(t, played(t, t.TempDir()), false).Summary)
	nets := map[int][]float64{}
	for _, h := range run.Hands {
		nets[h.Streets[0].Had] = append(nets[h.Streets[0].Had], h.Net)
	}
	with := 0
	for i, x := range nets {
		n, sum, squares := float64(len(x)), 0., 0.
		for _, net := range x {
			sum += math.Round(100 * net) // whole chips, so a sum halfway between two numbers shown is just that
		}
		sum /= 100
		for _, net := range x {
			squares += (net - sum/n) * (net - sum/n)
		}
		want := fmt.Sprintf("%.2f", sum/n)
		if squares > 0 {
			want += fmt.Sprintf(" ± %.1f", 2*math.Sqrt(squares/(n-1)/n))
			with++
		}
		row := fmt.Sprintf(`(?m)^\|%s\|%d\|\d+\|%s( unclear)?\|`, regexp.QuoteMeta(run.Names.Dealt[i]), len(x), regexp.QuoteMeta(want))
		if !regexp.MustCompile(row).MatchString(summary) {
			t.Errorf("no row %s", row)
		}
	}
	if with < 3 {
		t.Errorf("only %d rows with a ±", with)
	}
	if t.Failed() {
		t.Log(summary)
	}
}

// Where a ± isn't known there is none, and never one of 0.0.
func TestNoPlusMinus(t *testing.T) {
	r := starterSample(runDir)
	r.Seats[0].SE2, r.Seats[1].SE2, r.Scores.Split.WonAt.SE2, r.Scores.Rank.SE2 = 0, 0.004, 0, 0
	r.Scores.Tables[0].SE2, r.Scores.Positions.SB.SE2, r.Scores.Endings.FoldTurn.SE2 = 0, 0, 0
	r.Scores.Opponents[0].Own.SE2, r.Scores.Opponents[0].You.SE2, r.Scores.Style.CBet = 0, 0, scores.Count{}
	for name, c := range map[string]struct {
		print func(io.Writer, Results) error
		has   []string
	}{
		"summary": {Summary, []string{"  -2.5       -\n", "  -1.2    <0.1\n", "result                        -2.5      -    10,000", "won at showdown            +40.0      -       500", "4.2 of 6      -    tables 1-6"}},
		"report": {Full, []string{"overall                       -2.5      -    10,000", "table 1          -0.6      -     1,667", "average rank 4.2 of 6 over the 6 tables",
			"  -100     -1.0      -\n", "-10     -0.6      -\n", "(c-bet)        -      -           0", "bot b                   0.0      -    25%   20%    75%    40       0.0      -\n"}},
	} {
		var b bytes.Buffer
		if err := c.print(&b, r); err != nil {
			t.Fatal(err)
		}
		for _, want := range c.has {
			if !strings.Contains(b.String(), want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
		if t.Failed() {
			t.Log(b.String())
		}
	}
	one := &spots.Run{Result: spots.Result{Hands: 1, BB100: -100, Net: -1}}
	var b bytes.Buffer
	if err := (&Several{Run: one, Views: &Views{}}).Text(&b); err != nil {
		t.Fatal(err)
	}
	if text := b.String(); strings.Contains(text, "±") || !strings.Contains(text, "-100.0 bb/100, -1 bb over") {
		t.Error(text)
	}
	if text := hintLine(spots.Hint{Text: "Called", Hands: 30, Net: -30, Mean: -1}); !strings.HasSuffix(text, "30 times, -1.0 each") {
		t.Error(text)
	}
}

// A run of botpoker 0.3.10 has its standard errors as se: each is doubled, and
// the bot's own result, over enough tables, is by them.
func TestAnOldRunsPlusMinus(t *testing.T) {
	r := starterSample(t.TempDir())
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "results.json")
	if err := os.WriteFile(path, bytes.ReplaceAll(b, []byte(`"se2":`), []byte(`"se":`)), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var tables scores.Tables
	for _, x := range r.Scores.Tables {
		tables.Add(x.Hands, x.Chips)
	}
	want, ok := tables.SE2(r.Scores.BigBlind)
	if !ok || !near(got.Seats[0].SE2, want) || near(want, 2*r.Seats[0].SE2) {
		t.Errorf("the result's ± is %v, want %v", got.Seats[0].SE2, want)
	}
	if got.Seats[1].SE2 != 2*r.Seats[1].SE2 || got.Scores.Rank.SE2 != 2*r.Scores.Rank.SE2 || got.Scores.Split.WonAt.SE2 != 2*r.Scores.Split.WonAt.SE2 {
		t.Errorf("not doubled: %+v", got)
	}
	if got.Seed != r.Seed {
		t.Errorf("seed %d, was %d", got.Seed, r.Seed)
	}
	// It gave an average rank over few tables a ± too, which isn't shown any more.
	r = played(t, t.TempDir())
	r.Scores.Rank.SE2 = 1
	for _, x := range r.Scores.Tables {
		r.Seats[0].Chips += x.Chips
	}
	for _, s := range r.Seats[1:] {
		r.Defenders = append(r.Defenders, s.Fingerprint)
	}
	if b, err = json.Marshal(r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(b, []byte(`"se2":`), []byte(`"se":`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = Read(path); err != nil || got.Scores.Rank.Tables != 2 || got.Scores.Rank.SE2 != 0 {
		t.Errorf("%v: rank %+v", err, got.Scores.Rank)
	}
}
