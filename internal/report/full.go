package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
)

// Read reads the results.json at path and checks it. A file that is not
// a run's results is an error, ErrOlder for one written by a botpoker
// from before the scores.
func Read(path string) (Results, error) {
	b, err := readFile(path, limits.ResultsBytes)
	if err != nil {
		return Results{}, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return Results{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, ok := keys["scores"]; !ok {
		if _, run := keys["kind"]; run {
			return Results{}, fmt.Errorf("%s: %w", path, ErrOlder)
		}
	}
	b, old, err := scores.FromSE(b)
	if err != nil {
		return Results{}, fmt.Errorf("%s: %w", path, err)
	}
	var r Results
	if err := json.Unmarshal(b, &r); err != nil {
		return Results{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := r.Check(); err != nil {
		return Results{}, fmt.Errorf("%s: %w", path, err)
	}
	if old { // its result's ± was from hands; its tables are there for its own bot only
		var tables scores.Tables
		for _, t := range r.Scores.Tables {
			tables.Add(t.Hands, t.Chips)
		}
		if se2, ok := tables.SE2(r.Scores.BigBlind); ok {
			r.Seats[0].SE2 = se2
		}
		if r.Scores.Rank.Tables < scores.MinTables {
			r.Scores.Rank.SE2 = 0
		}
	}
	return r, nil
}

// readFile is the file at path, if it is a regular file of at most max
// bytes; else an error, without reading it. The file is opened without
// waiting where an open can wait (openNoWait: on Unix a FIFO opens at
// once, with no writer), and what is
// checked is the file opened, not the path, so a swap of the path between
// a check and the open changes nothing. No more than max+1 bytes are read,
// so a file that grows past max as it is read is refused too.
func readFile(path string, max int64) ([]byte, error) {
	return readRegular(path, max, "results.json", ": not a run's results")
}

func readRegular(path string, max int64, name, suffix string) ([]byte, error) {
	check := func(fi os.FileInfo) error {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file%s", path, suffix)
		}
		if fi.Size() > max {
			return fmt.Errorf("%s is %d bytes, over the %d a run's %s may be%s", path, fi.Size(), max, name, suffix)
		}
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := check(fi); err != nil {
		return nil, err
	}
	f, err := openNoWait(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if err := check(fi); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s grew past the %d bytes a run's %s may be as it was read%s", path, max, name, suffix)
	}
	return b, nil
}

// ErrOlder is the error of a run's results written by an older botpoker,
// which kept no scores.
var ErrOlder = errors.New("results from an older botpoker, which kept no scores: botpoker report shows runs played since; play the run again for its report")

// Full prints the whole report of a run: what broke, the summary's scores, then each
// table, how the challenger's hands ended, its result by position, how it
// played and each opponent.
func Full(w io.Writer, r Results) error {
	if err := r.Check(); err != nil {
		return err
	}
	var b strings.Builder
	s := r.Scores
	if s := broke(r); s != "" {
		b.WriteString(s + "\n")
	}
	scoreHeader(&b, r)
	if r.Session != "" {
		fmt.Fprintf(&b, "session %s; %s\n", botlabel.Escape(r.Session), plusMinusIs)
	} else {
		fmt.Fprintf(&b, "seed %d; %s\n", r.Seed, plusMinusIs)
	}
	if r.Stopped != "" {
		fmt.Fprintf(&b, "Stopped early: %s\n", botlabel.Escape(r.Stopped))
	}
	if r.HereOnly {
		b.WriteString(hereOnly + "\n")
	}
	faults(&b, r)
	if f := r.Fuel; f != nil {
		fmt.Fprintf(&b, "Your fuel per decision: mean %.1f, p95 ≈%d, p99 ≈%d, max %d (%d decisions)\n", f.Mean, f.P95, f.P99, f.Max, f.Decisions)
	}
	sessionTables(&b, r, true)
	if r.Hands == 0 {
		b.WriteString("\n")
		ending(&b, r)
		_, err := io.WriteString(w, b.String())
		return err
	}
	label := labels(r)

	fmt.Fprintf(&b, "\n%-26s %9s %6s %9s\n", "RESULT", "bb/100", "±", "hands")
	me := r.Seats[0]
	line(&b, "overall", me.BB100, me.SE2, me.Hands)
	for i, p := range s.Split.Parts() {
		line(&b, "  "+partNames[i], p.BB100, p.SE2, p.Hands)
	}

	fmt.Fprintf(&b, "\n%-12s %10s %6s %9s   %-6s   %s\n", "TABLES", "bb/100", "±", "hands", "rank", "its other bots")
	for i, t := range s.Tables {
		rank := "-"
		if t.Rank > 0 {
			rank = fmt.Sprintf("%d of %d", t.Rank, s.Rank.Of)
		}
		fmt.Fprintf(&b, "  table %-4d %10s %6s %9s   %-6s   %s\n", t.Table, signed(t.BB100), column(t.SE2), thousands(t.Hands), rank, others(r, i, label))
	}
	if s.Rank.Tables > 1 {
		of := fmt.Sprint(s.Rank.Of)
		if x := scores.PlusMinus(s.Rank.SE2); x != "" {
			of += ", ± " + x
		}
		fmt.Fprintf(&b, "  average rank %.1f of %s over the %d tables (1 is the best)\n", s.Rank.Mean, of, s.Rank.Tables)
	}

	fmt.Fprintf(&b, "\n%-26s %9s %6s %9s %8s %6s\n", "WHERE YOUR HANDS ENDED", "hands", "%", "net bb", "bb/100", "±")
	for i, p := range s.Endings.Parts() {
		fmt.Fprintf(&b, "  %-24s %9s %6.1f %9s %8s %6s\n", endingNames[i], thousands(p.Hands), percent(p.Hands, s.Hands), bigBlinds(p.Chips, s.BigBlind),
			signed(p.BB100), column(p.SE2))
	}
	fmt.Fprintf(&b, "  %-24s %9s %6.1f %9s %8s %6s\n", "all", thousands(s.Hands), 100.0, bigBlinds(me.Chips, s.BigBlind), signed(me.BB100), column(me.SE2))
	fmt.Fprintf(&b, "  (bb/100 here is of all %s hands, so the rows add up to the result)\n", thousands(s.Hands))

	fmt.Fprintf(&b, "\n%-26s %9s %9s %8s %6s\n", "BY POSITION", "hands", "net bb", "bb/100", "±")
	for i, n := range s.Positions.Nets() {
		fmt.Fprintf(&b, "  %-24s %9s %9s %8s %6s\n", positionNames[i], thousands(n.Hands), bigBlinds(n.Chips, s.BigBlind), signed(n.BB100), column(n.SE2))
	}
	b.WriteString("  (the blinds put chips in before they see their cards: most bots lose there)\n")

	fmt.Fprintf(&b, "\n%-44s %5s %6s %11s\n", "HOW YOU PLAYED", "you", "±", "chances")
	for i, c := range styleCounts(s.Style) {
		p, se := proportion(c)
		fmt.Fprintf(&b, "  %-42s %5s %6s %11s\n", styleNames[i], p, column(se), thousands(c.Of))
	}

	fmt.Fprintf(&b, "\n%-20s %15s  %5s %5s  %5s %5s  %15s\n", "OPPONENTS", "its result", "VPIP", "PFR", "c-bet", "(of)", "you vs it")
	fmt.Fprintf(&b, "%-20s %8s %6s  %5s %5s  %5s %5s  %8s %6s\n", "", "bb/100", "±", "", "", "", "", "bb/100", "±")
	least, most := math.MaxInt, 0
	for _, o := range s.Opponents {
		cbet, _ := proportion(o.Style.CBet)
		vpip, _ := proportion(o.Style.VPIP)
		pfr, _ := proportion(o.Style.PFR)
		fmt.Fprintf(&b, "  %-18s %8s %6s  %5s %5s  %5s %5s  %8s %6s\n", label[o.Fingerprint].name(18), signed(o.Own.BB100), column(o.Own.SE2),
			vpip, pfr, cbet, thousands(o.Style.CBet.Of), signed(o.You.BB100), column(o.You.SE2))
		least, most = min(least, o.Own.Hands), max(most, o.Own.Hands)
	}
	if len(s.Opponents) > 0 {
		with := thousands(least)
		if most != least {
			with = thousands(least) + " to " + thousands(most)
		}
		fmt.Fprintf(&b, "  Each played %s hands with you. 'its result' is its own,\n", with)
		b.WriteString("  over those hands; 'you vs it' is the chips that went between you and\n")
		b.WriteString("  it, per 100 of them: a hand's losers' chips are shared among its\n")
		b.WriteString("  winners in proportion to what each won.\n")
	}
	b.WriteString("\n")
	ending(&b, r)
	_, err := io.WriteString(w, b.String())
	return err
}

// line is one bb/100 line of the result.
func line(b *strings.Builder, label string, bb100, se float64, hands int) {
	fmt.Fprintf(b, "  %-24s %9s %6s %9s\n", label, signed(bb100), column(se), thousands(hands))
}

var endingNames = [...]string{"folded before the flop", "folded on the flop", "folded on the turn", "folded on the river",
	"won, everyone folded", "showdown"}

var positionNames = [...]string{"BTN", "SB", "BB", "UTG", "HJ", "CO"}

var styleNames = [...]string{"put chips in before the flop (VPIP)", "raised before the flop (PFR)",
	"bet the flop after raising last (c-bet)", "folded to a flop c-bet"}

func styleCounts(s scores.Style) []scores.Count {
	return []scores.Count{s.VPIP, s.PFR, s.CBet, s.FoldToCBet}
}

// proportion is n of of as a whole percent, and its ± in points, the
// chances taken as independent; "-" with no chances. The standard error
// doubled is the larger of the plain one and one figured as if there had
// been two more chances taken and two more not (Agresti and Coull): so a
// share of 0% or 100% does not read as exact, and with few chances the
// error is never less than the plain one.
func proportion(c scores.Count) (string, float64) {
	if c.Of == 0 {
		return "-", 0
	}
	p := float64(c.N) / float64(c.Of)
	adj, of := float64(c.N+2)/float64(c.Of+4), float64(c.Of+4)
	plain := math.Sqrt(p * (1 - p) / float64(c.Of))
	return fmt.Sprintf("%.0f%%", 100*p), 2 * 100 * max(plain, math.Sqrt(adj*(1-adj)/of))
}

func percent(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return 100 * float64(n) / float64(of)
}

// bigBlinds is chips in big blinds, signed and with separators.
func bigBlinds(chips int64, bigBlind int) string {
	bb := math.RoundToEven(float64(chips) / float64(bigBlind))
	s := thousands(int(math.Abs(bb)))
	switch {
	case bb > 0:
		return "+" + s
	case bb < 0:
		return "-" + s
	}
	return s
}

// labels are the other bots' seats by fingerprint, for their names, the
// first defender seat's for each: a copy of the challenger among them
// goes by its own seat's name, not the challenger's.
func labels(r Results) map[string]Seat {
	label := map[string]Seat{}
	for _, s := range r.Seats[min(1, len(r.Seats)):] {
		if _, ok := label[s.Fingerprint]; !ok {
			label[s.Fingerprint] = s
		}
	}
	return label
}

// others are the bots at table i besides the challenger: when the run
// has one defender more than the table, the one left out.
func others(r Results, i int, label map[string]Seat) string {
	bots := r.Tables[i].Bots
	challenger := slices.Index(bots, r.Challenger) // checked by Full
	at := slices.Concat(bots[:challenger], bots[challenger+1:])
	if len(r.Defenders) == len(at)+1 {
		seated := map[string]bool{}
		for _, fp := range at {
			seated[fp] = true
		}
		for _, d := range r.Defenders {
			if !seated[d] {
				return "all but " + label[d].name(0)
			}
		}
	}
	names := make([]string, len(at))
	for k, fp := range at {
		names[k] = label[fp].name(0)
	}
	return strings.Join(names, ", ")
}
