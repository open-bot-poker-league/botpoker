package report

import (
	"cmp"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// maxBehind is the most hands the summary lists behind a hint.
const maxBehind = 50

// maxListed is the most tables the summary lists.
const maxListed = 60

// agentSummary writes the summary for agents: Markdown, short, and with
// the SQL that lists the hands behind each hint. runs are what run is of, in
// Run.Runs' order if they are several.
func agentSummary(w io.Writer, runs []Results, run *spots.Run, sums *spots.Sums, sources []spots.Source) error {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	p("# How %s did\n\n", cell(run.Bot.Label))
	p("bb is a big blind. %s. ", plusMinusIs)
	p("*Unclear* is a number that says nothing yet: under %d hands, or within its ± of 0. ", spots.ClearHands)
	p("The tables of each street, your positions and your opponents are marked so. Counts, shares, totals and the results of tables and runs carry no mark.\n\n")

	several := len(run.Runs) > 0
	res := run.Result
	p("- Result: %s bb/100%s over %s, %s bb in all\n", signed(res.BB100), plusMinus(res.SE2), handCount(res.Hands), whole(res.Net))
	switch n := len(run.Tables); {
	case n == 1 && run.Tables[0].Place > 0:
		p("- One table: place %d of %d\n", run.Tables[0].Place, runs[0].Scores.Rank.Of)
	case n > 1:
		p("- %d tables: first at %d of them", n, res.Firsts)
		if res.Points != nil {
			p(", %.2f Finish Points a table", *res.Points)
		}
		p("\n")
	}
	if several {
		p("- %d runs, listed below, each table counted once\n", len(runs))
	}
	for _, n := range run.Notes {
		p("- %s\n", markup.Replace(n))
	}
	for i, r := range runs {
		at := ""
		switch {
		case several:
			at = fmt.Sprintf("Run %d: ", i+1)
		case r.Session != "":
			p("- League session %s\n", inCode(r.Session))
		default:
			p("- Seed %d: the same bots and hands with this seed get the same cards\n", r.Seed)
		}
		if r.Stopped != "" {
			p("- %sStopped early: %s\n", at, inCode(botlabel.Escape(r.Stopped)))
		}
		for _, s := range r.Seats {
			if s.Fault != "" {
				p("- %s%s stopped: %s\n", at, cell(s.Label), inCode(botlabel.Escape(s.Fault)))
			}
		}
		if h := r.Seats[0].Health; h != nil && h.Errors+h.Illegal > 0 {
			p("- %sOf %s decisions, %s were errors and %s illegal moves: a check or a fold was made for each\n", at, thousands(h.Decisions), thousands(h.Errors), thousands(h.Illegal))
		}
	}
	covered(&b, run, sums)

	if several {
		runTable(&b, run)
	}
	if sums.Hands > 0 {
		hintSection(&b, run, luckOf(run, sums.Hands))
	}
	for _, panel := range run.Names.Panels {
		rows := panelRows(panel.Key, run, sums)
		if len(rows) == 0 || panel.Key == "t" && len(run.Tables) < 2 {
			continue
		}
		if panel.Key == "t" && len(rows) > maxListed {
			p("\n## %s\n\nThere are %d: too many to list here. Each run's own summary lists its own.\n", panel.Title, len(rows))
			continue
		}
		p("\n## %s\n\n", panel.Title)
		if panel.Note != "" {
			p("%s\n\n", panel.Note)
		}
		p("|%s|\n|%s\n", strings.Join(panel.Columns, "|"), strings.Repeat("---|", len(panel.Columns)))
		for _, row := range rows {
			p("|%s|\n", strings.Join(row, "|"))
		}
	}
	if sums.Hands > 0 {
		queries(&b, runs, run, sums, sources)
	}
	p("\n%s%d%s\n", coversFrom, sums.Hands, coversTo)
	_, err := io.WriteString(w, b.String())
	return err
}

// A summary's last line says how many hands it covers, for covers.
const coversFrom, coversTo = "<!-- hands covered: ", " -->"

// covers is how many hands the summary at path covers. It isn't known of one
// that doesn't say.
func covers(b []byte) (hands int, known bool) {
	text := strings.TrimSpace(string(b))
	last, from := strings.CutPrefix(text[strings.LastIndexByte(text, '\n')+1:], coversFrom)
	last, to := strings.CutSuffix(last, coversTo)
	hands, err := strconv.Atoi(last)
	return hands, from && to && err == nil
}

// panelRows are the rows of the panel of that key.
func panelRows(key string, run *spots.Run, sums *spots.Sums) (rows [][]string) {
	n := run.Names
	bb := func(x float64) string { return fmt.Sprintf("%.0f", math.RoundToEven(x)+0) } // as the page's, and no -0
	of := func(a, b int) string {
		if b == 0 {
			return "-"
		}
		return fmt.Sprintf("%.0f%%", math.Round(100*float64(a)/float64(b))) // up at halfway, as the page
	}
	marked := func(number string, s interface{ Clear() bool }) string {
		if !s.Clear() {
			number += " unclear"
		}
		return number
	}
	per100 := func(s spots.Sum) string { return marked(signed(100*s.Mean()), s) }
	switch key {
	case "bl":
		best := func(best, all int) string {
			if all == 0 {
				return "0"
			}
			return fmt.Sprintf("%d, %s of %d", best, of(best, all), all)
		}
		for i, o := range sums.Opponents {
			if o.Hands > 0 {
				rows = append(rows, []string{botName(run, i), best(o.ItFoldedBest, o.ItFolded), best(o.YouFoldedBest, o.YouFolded)})
			}
		}
	case "opp":
		if sums.Hands == 0 {
			return nil
		}
		several := len(run.Runs) > 0
		style := func(name string, hands int, s spots.Styles) []string {
			chances := func(a, b int) string {
				if b == 0 {
					return "-"
				}
				return fmt.Sprintf("%s /%d", of(a, b), b)
			}
			row := []string{name, of(s.Chose, hands), of(s.Raised, hands), chances(s.CBet, s.CouldCBet), chances(s.FoldedCBet, s.FacedCBet)}
			if several {
				row = slices.Insert(row, 1, fmt.Sprint(hands))
			}
			return row
		}
		// Over all the hands it is a result that the report shows, so it is marked by that one's ±.
		whole := func(s spots.Sum, r spots.Result) string {
			if s.N == r.Hands {
				return marked(signed(100*s.Mean()), r)
			}
			return per100(s)
		}
		rows = append(rows, append(style("You", sums.Hands, sums.You), "", "", whole(sums.All, run.Result)))
		for i, o := range sums.Opponents {
			if o.Hands > 0 {
				rows = append(rows, append(style(botName(run, i), o.Hands, o.Style), bb(o.From.Net), per100(o.From), whole(o.Net, run.Opponents[i].Own)))
			}
		}
	case "pos":
		for i, s := range sums.Positions {
			if s.N > 0 {
				rows = append(rows, []string{n.Positions[i], fmt.Sprint(s.N), bb(s.Net), per100(s)})
			}
		}
	case "end":
		for i, s := range sums.Endings {
			if s.N > 0 {
				rows = append(rows, []string{n.Endings[i], fmt.Sprint(s.N), of(s.N, sums.Hands), bb(s.Net)})
			}
		}
	case "riv":
		for i, s := range sums.River {
			if s.N > 0 {
				chips := bb(s.BB)
				if says := n.RiverSays[i]; says != "" { // a fold wins or loses nothing: no sign
					chips = bb(math.Abs(s.BB)) + " " + says
				}
				rows = append(rows, []string{n.River[i], fmt.Sprint(s.N), chips})
			}
		}
	case "t":
		for _, t := range run.Tables {
			points := "-"
			if t.Points != nil {
				points = strconv.FormatFloat(*t.Points, 'f', -1, 64)
			}
			row := []string{fmt.Sprint(t.Table), fmt.Sprint(t.Place), points, bb(t.Net), signed(t.BB100)}
			if t.Run > 0 {
				row = append([]string{fmt.Sprint(t.Run), fmt.Sprint(t.Number)}, row[1:]...)
			}
			rows = append(rows, row)
		}
	default: // had- or did-, and a street
		what, name, _ := strings.Cut(key, "-")
		street := slices.Index(n.Streets, name)
		words, had := n.Held, sums.Had[street]
		switch {
		case what == "did":
			words, had = n.Did[street], sums.Did[street]
		case street == 0:
			words = n.Dealt
		}
		for i, s := range had {
			if s.N == 0 {
				continue
			}
			mean := decimals(s.Mean(), 2) + plusMinus(s.SE2())
			rows = append(rows, []string{words[i], fmt.Sprint(s.N), fmt.Sprintf("%.0f", s.Pot/float64(s.N)), marked(mean, s), bb(s.Net)})
		}
	}
	return rows
}

// botName is opponent i in the summary: with its version, and what tells it
// from another of the same name.
func botName(run *spots.Run, i int) string {
	o := run.Opponents[i]
	same := 0
	for _, x := range run.Opponents {
		if x.Label == o.Label && x.Version == o.Version {
			same++
		}
	}
	name := cell(o.Label)
	if o.Version != "" {
		name += " " + cell(o.Version)
	}
	if same > 1 {
		name += " (" + short(o.Fingerprint) + ")"
	}
	return name
}

// hintSection writes the hints.
func hintSection(b *strings.Builder, run *spots.Run, luck string) {
	b.WriteString("\n## Where folding would have been better\n\n")
	switch {
	case run.TooFew:
		b.WriteString(tooFew + "\n")
		return
	case len(run.Hints) == 0:
		fmt.Fprintf(b, "No spot stands out. %s\n", luck)
		return
	}
	b.WriteString("Chips from that decision on, where a fold is 0. A hand counts for one line only; the page shows every hand of that kind for a line, so it can have more.\n\n")
	for i, h := range run.Hints {
		fmt.Fprintf(b, "%d. %s\n", i+1, hintLine(h))
	}
	fmt.Fprintf(b, "\n%s\n", luck)
}

// runTable lists the runs of several.
func runTable(b *strings.Builder, run *spots.Run) {
	b.WriteString("\n## The runs\n\n|Run|Folder|Command|Started (UTC)|Tables|First at|Hands|Net bb|bb/100|\n|---|---|---|---|---|---|---|---|---|\n")
	for i, r := range run.Runs {
		rate := "-"
		if r.Result.Hands > 0 {
			rate = signed(r.Result.BB100) + plusMinus(r.Result.SE2)
		}
		fmt.Fprintf(b, "|%d|%s|%s|%s|%d|%d|%d|%.0f|%s|\n", i+1, markup.Replace(botlabel.Escape(r.Name)), state.CommandOf(r.Kind), r.Started,
			r.Tables, r.Result.Firsts, r.Result.Hands, math.RoundToEven(r.Result.Net)+0, rate)
	}
}

// covered says which tables the tables below cover, if not all.
func covered(b *strings.Builder, run *spots.Run, sums *spots.Sums) {
	none := func(of string, tables []int) {
		if len(tables) > 0 {
			fmt.Fprintf(b, "- %sith no hand of your bot's in a result here (yet), so not in any number: table %s\n", of, list(tables))
		}
	}
	none("W", run.NotCounted)
	for i, r := range run.Runs {
		none(fmt.Sprintf("Run %d, w", i+1), r.NotCounted)
	}
	for i := 0; i < len(run.Tables); { // the tables of one run, one after another, with one reason
		t := run.Tables[i]
		var tables []int
		for ; i < len(run.Tables) && run.Tables[i].Run == t.Run && run.Tables[i].Missing == t.Missing; i++ {
			tables = append(tables, cmp.Or(run.Tables[i].Number, run.Tables[i].Table))
		}
		if t.Missing == "" {
			continue
		}
		what := numbers("table", tables)
		if t.Run > 0 {
			what = fmt.Sprintf("run %d, %s", t.Run, what)
		}
		fmt.Fprintf(b, "- %s only in the result and in the list of tables: %s\n", are(strings.ToUpper(what[:1])+what[1:], len(tables)), inCode(botlabel.Escape(t.Missing)))
	}
	if n := missing(run); n > 0 {
		fmt.Fprintf(b, "- So all else here covers %d of %s, %s\n", len(run.Tables)-n, count(len(run.Tables), "table"), handCount(sums.Hands))
	}
}

// inFile is a session.sqlite and the tables that are in it, by their numbers
// there.
type inFile struct {
	path   string
	run    int // of several; else 0
	tables []int
}

// queries writes the SQL: how to list the hands behind each hint, and to
// replay one. With more than one file it is written once, and each hint has
// its hands by file.
func queries(b *strings.Builder, runs []Results, run *spots.Run, sums *spots.Sums, sources []spots.Source) {
	var files []*inFile
	type place struct {
		file   *inFile
		number int
	}
	at := map[int]place{} // by Table.Table
	bigBlind := 0
	for _, r := range runs {
		bigBlind = max(bigBlind, r.Scores.BigBlind)
	}
	for i, s := range sources {
		t := run.Tables[i]
		if t.Missing != "" {
			continue
		}
		j := slices.IndexFunc(files, func(f *inFile) bool { return f.path == s.Path && f.run == t.Run })
		if j < 0 {
			j = len(files)
			files = append(files, &inFile{path: s.Path, run: t.Run})
		}
		files[j].tables = append(files[j].tables, s.Score.Table)
		at[t.Table] = place{files[j], s.Score.Table}
	}
	b.WriteString("\n## Every hand, in SQLite\n\nOpen it with `sqlite3 -readonly`. Amounts are in chips")
	fmt.Fprintf(b, ", %d to a big blind. A hand is a table_no and a hand. The columns are explained in the docs, under Reading Session Results.\n\n", bigBlind)
	for i, f := range files {
		if len(files) == 1 {
			fmt.Fprintf(b, "- %s\n", inCode(f.path))
			continue
		}
		fmt.Fprintf(b, "- File %d: %s: ", i+1, inCode(f.path))
		if f.run > 0 {
			fmt.Fprintf(b, "run %d, ", f.run)
		}
		fmt.Fprintf(b, "%s\n", numbers("table", f.tables))
	}
	query := func(hands string) {
		fmt.Fprintf(b, "\n```sql\nSELECT s.table_no, hand, s.cards, h.board, s.net FROM seats s JOIN chairs c ON c.table_no = s.table_no AND c.chair = s.entry JOIN hands h USING (table_no, hand)\nWHERE c.bot = 0 AND (s.table_no, hand) IN (VALUES %s)\nORDER BY s.net;\n```\n", hands)
	}
	if len(files) > 1 && len(sums.Behind) > 0 {
		b.WriteString("\nTo list hands of one file, put them in the place of (1,1), as (table_no,hand):\n")
		query("(1,1)")
	}
	for i, hands := range sums.Behind {
		h := run.Hints[i]
		fmt.Fprintf(b, "\nHands behind line %d, %s", i+1, h.Text)
		if len(hands) > maxBehind {
			fmt.Fprintf(b, " (the %d that lost the most from there on, of %s)", maxBehind, thousands(len(hands)))
			hands = hands[:maxBehind]
		}
		b.WriteString(":\n")
		in := map[*inFile][]string{}
		for _, x := range hands {
			p := at[x.Table]
			in[p.file] = append(in[p.file], fmt.Sprintf("(%d,%d)", p.number, x.Number))
		}
		if len(files) == 1 {
			query(strings.Join(in[files[0]], ","))
			continue
		}
		b.WriteString("\n")
		for j, f := range files {
			if len(in[f]) > 0 {
				fmt.Fprintf(b, "- File %d: `%s`\n", j+1, strings.Join(in[f], ","))
			}
		}
	}
	fmt.Fprintf(b, "\nReplay one hand, every player's cards included")
	if len(files) > 1 {
		b.WriteString(" (this one is in file 1)")
	}
	fmt.Fprintf(b, ":\n\n```sql\nSELECT a.n, a.street, s.name, c.bot = 0 AS yours, s.cards, a.kind, a.\"to\", a.cost FROM actions a JOIN seats s USING (table_no, hand, chair) LEFT JOIN chairs c ON c.table_no = a.table_no AND c.chair = s.entry\nWHERE a.table_no = %d AND hand = 1 ORDER BY a.n;\n```\n", files[0].tables[0])
}

// cell is a label as text in Markdown: none of its characters ends a table's
// cell or is markup.
func cell(label string) string {
	return markup.Replace(botlabel.Show(label))
}

var markup = strings.NewReplacer(`\`, `\\`, "`", "\\`", "|", `\|`, "*", `\*`, "[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`, "~", `\~`)

// inCode is s in a code span that s can't end, on one line.
func inCode(s string) string {
	return "`" + strings.NewReplacer("`", `\x60`, "\n", `\n`, "\r", `\r`).Replace(s) + "`"
}
