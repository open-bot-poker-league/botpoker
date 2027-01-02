package report

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/runpage"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

func openDB(t *testing.T, path, query string) *sql.DB {
	t.Helper()
	uri, err := sqlitefile.URI(path, query)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// remove removes the file at path, if it is there.
func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// played is a starter run in dir with its session.sqlite: package spots' sample
// of two tables, each hand of it 40 times.
func played(t *testing.T, dir string) Results {
	t.Helper()
	sample, err := os.ReadFile(filepath.Join("..", "scores", "spots", "testdata", "hands.sql"))
	if err != nil {
		t.Fatal(err)
	}
	r := Results{Kind: state.Beginner, Challenger: fp('0'), Seed: 5, DBPath: filepath.Join(dir, "session.sqlite"), ResultsPath: filepath.Join(dir, "results.json"), LogPath: filepath.Join(dir, "run.log")}
	db := openDB(t, r.DBPath, "")
	more := "BEGIN;" + string(sample)
	for _, table := range []string{"hands", "seats", "actions"} {
		columns := map[string]string{"hands": "button, board, showdown, returned_chair, returned_amount",
			"seats":   "chair, entry, name, cards, start, stack, off, put, won, net, folded, all_in",
			"actions": `n, street, chair, kind, "to", cost, all_in`}[table]
		more += fmt.Sprintf("WITH RECURSIVE k(k) AS (SELECT 1 UNION ALL SELECT k+1 FROM k WHERE k < 39) INSERT INTO %s SELECT table_no, hand + 100*k, %s FROM %s, k;", table, columns, table)
	}
	if _, err := db.Exec(more + "COMMIT;"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil { // tests move and remove the file: on Windows, not while it is open
		t.Fatal(err)
	}
	r.Tables = []Table{{Table: 1, Hands: 360, Bots: []string{fp('0'), fp('1'), fp('2'), fp('3'), fp('4'), fp('5')}},
		{Table: 2, Hands: 280, Bots: []string{fp('0'), fp('5'), fp('4'), fp('3'), fp('2'), fp('1')}}}
	score(t, &r)
	return r
}

// score gives r the scores of its hands.
func score(t *testing.T, r *Results) {
	t.Helper()
	var bots [][]string
	for _, x := range r.Tables {
		bots = append(bots, x.Bots)
	}
	var err error
	if r.Scores, err = tally.Read(r.DBPath, bots); err != nil {
		t.Fatal(err)
	}
	r.Hands = r.Scores.Hands
	r.Seats = nil
	for i, name := range []string{"yours", "one", "two", "three", "four", "five"} {
		r.Seats = append(r.Seats, Seat{Label: name, Fingerprint: fp(byte('0' + i))})
	}
	r.Seats[0].Hands = r.Hands
}

func views(t *testing.T, r Results, again bool) *Views {
	t.Helper()
	v, err := WriteViews(context.Background(), r, filepath.Dir(r.ResultsPath), again)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// queriesOf are the queries in a summary, each with the database it is for:
// only's if the summary names no other.
func queriesOf(summary, only string) (out [][2]string) {
	files, one := []string{only}, ""
	if named := regexp.MustCompile("(?m)^- File \\d+: `([^`(]+)`:").FindAllStringSubmatch(summary, -1); named != nil {
		files = nil
		for _, m := range named {
			files = append(files, m[1])
		}
	}
	for _, m := range regexp.MustCompile("(?s)- File (\\d+): `(\\([^`]+)`|```sql\n(.*?)```").FindAllStringSubmatch(summary, -1) {
		switch file, _ := strconv.Atoi(m[1]); {
		case file > 0:
			out = append(out, [2]string{files[file-1], strings.Replace(one, "(1,1)", m[2], 1)})
		case strings.Contains(m[3], "VALUES (1,1))"):
			one = m[3]
		default:
			out = append(out, [2]string{files[0], m[3]})
		}
	}
	return out
}

// Every query in the summary runs, and lists what it says.
func TestTheSummarysQueries(t *testing.T) {
	r := played(t, t.TempDir())
	v := views(t, r, false)
	summary := readFileString(t, v.Summary)
	if len(v.Hints) == 0 {
		t.Fatalf("hints %+v", v.Hints)
	}
	for _, row := range []string{"|Folded the best hand|40|9584 given up|", "|Folded and was beaten|40|518 saved|"} {
		if !strings.Contains(summary, row) {
			t.Errorf("no %q:\n%s", row, summary)
		}
	}
	if !strings.Contains(summary, "|Won before the flop|40|2|1.50 unclear|60|") {
		t.Errorf("40 hands aren't unclear:\n%s", summary)
	}
	if !strings.Contains(summary, "for one line only; the page shows every hand of that kind for a line, so it can have more.\n") {
		t.Errorf("not said that the page can show more hands for a line:\n%s", summary)
	}
	queries := queriesOf(summary, r.DBPath)
	if len(queries) != len(v.Hints)+1 {
		t.Fatalf("%d queries for %d hints:\n%s", len(queries), len(v.Hints), summary)
	}
	db := openDB(t, r.DBPath, "mode=ro")
	for i, q := range queries {
		rows, err := db.Query(q[1])
		if err != nil {
			t.Fatalf("%v:\n%s", err, q[1])
		}
		n := 0
		for rows.Next() {
			n++
		}
		rows.Close()
		want := 0
		if i < len(v.Hints) {
			want = min(v.Hints[i].Hands, maxBehind)
		}
		if err := rows.Err(); err != nil || n == 0 || want > 0 && n != want {
			t.Errorf("%v, %d rows, not %d:\n%s", err, n, want, q[1])
		}
	}
}

// Positions and opponents are marked by the rule of the streets' tables.
func TestUnclearByPositionAndOpponent(t *testing.T) {
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	var run spots.Run
	writeHTML = func(_ io.Writer, r *spots.Run) error { run = *r; return nil }
	r := played(t, t.TempDir())
	summary := readFileString(t, views(t, r, false).Summary)

	cell := func(nets []float64) string {
		n, sum, squares := float64(len(nets)), 0., 0.
		for _, x := range nets {
			sum += math.Round(1e8*x) / 1e6 // chips, without what dividing them left
		}
		sum /= 100
		for _, x := range nets {
			squares += (x - sum/n) * (x - sum/n)
		}
		out := signed(100 * (sum / n))
		if n < 200 || math.Abs(sum/n) < 2*math.Sqrt(squares/(n-1)/n) {
			out += " unclear"
		}
		return out
	}
	var all []float64
	seat, from, own := map[int][]float64{}, map[int][]float64{}, map[int][]float64{}
	for _, h := range run.Hands {
		all = append(all, h.Net)
		seat[h.Position] = append(seat[h.Position], h.Net)
		for _, a := range h.Against {
			from[a.Opponent] = append(from[a.Opponent], a.From)
			own[a.Opponent] = append(own[a.Opponent], a.Net)
		}
	}
	ends := map[string]string{"You": "|||" + cell(all) + "|"}
	for i, nets := range seat {
		ends[run.Names.Positions[i]] = "|" + cell(nets) + "|"
	}
	for i := range from {
		ends[run.Opponents[i].Label] = "|" + cell(from[i]) + "|" + cell(own[i]) + "|"
	}
	clear, unclear := 0, 0
	for name, end := range ends {
		if !regexp.MustCompile("(?m)^\\|" + name + "\\|.*" + regexp.QuoteMeta(end) + "$").MatchString(summary) {
			t.Errorf("no %s that ends in %s", name, end)
		}
		n := strings.Count(end, "unclear")
		unclear += n
		clear += strings.Count(strings.TrimLeft(end, "|"), "|") - n
	}
	if len(ends) != 12 || clear == 0 || unclear == 0 {
		t.Errorf("%d rows, %d clear, %d unclear", len(ends), clear, unclear)
	}
	// Over all the hands a bot's own number is a result that the report shows, so
	// it goes by that one's ±, wherever that is from.
	mean := func(nets []float64) (out float64) {
		for _, x := range nets {
			out += math.Round(100 * x)
		}
		return 100 * (out / 100 / float64(len(nets)))
	}
	for se2, mark := range map[float64]string{0: "", 1e6: " unclear"} {
		by := r
		by.Seats, by.Scores.Opponents = slices.Clone(r.Seats), slices.Clone(r.Scores.Opponents)
		by.Seats[0].BB100, by.Seats[0].SE2 = mean(all), se2
		for i := range by.Scores.Opponents {
			by.Scores.Opponents[i].Own.SE2 = se2
		}
		again := map[string]string{"You": "|||" + signed(mean(all)) + mark + "|"}
		for i := range from {
			again[run.Opponents[i].Label] = "|" + cell(from[i]) + "|" + signed(mean(own[i])) + mark + "|"
		}
		summary := readFileString(t, views(t, by, true).Summary)
		for name, end := range again {
			if !regexp.MustCompile("(?m)^\\|" + name + "\\|.*" + regexp.QuoteMeta(end) + "$").MatchString(summary) {
				t.Errorf("with ± %.1f no %s that ends in %s:\n%s", se2, name, end, summary)
			}
		}
	}
	if t.Failed() {
		t.Log(summary)
	}
}

// A session.sqlite that is gone is not named as one to open.
func TestTheLineOfAFileThatIsGone(t *testing.T) {
	r := played(t, t.TempDir())
	r.Tables[0].HandsPath, r.Tables[1].HandsPath = r.DBPath, r.DBPath+"x"
	var b strings.Builder
	hands(&b, r)
	if want := "SQLite, table 1 (for scripts" + size(r.DBPath) + "): " + r.DBPath + "\nSQLite, table 2: gone, it was at " + r.DBPath + "x\n"; b.String() != want {
		t.Errorf("got %q, not %q", b.String(), want)
	}
}

// A league session's tables come from the runs that finished them. What
// another run has of a table, and a table whose hands are gone, change nothing
// in the rest.
func TestAViewOfASessionOfManyRuns(t *testing.T) {
	whole := played(t, t.TempDir())
	r := played(t, t.TempDir())
	r.Kind, r.Session = state.League, "s-1"
	earlier := played(t, t.TempDir()).DBPath
	if _, err := openDB(t, r.DBPath, "").Exec("DELETE FROM hands WHERE table_no=1 AND hand>5; DELETE FROM seats WHERE table_no=1 AND hand>5; DELETE FROM actions WHERE table_no=1 AND hand>5"); err != nil {
		t.Fatal(err)
	}
	r.Tables[0].State, r.Tables[0].HandsPath = Sent, earlier
	r.Tables[1].State, r.Tables[1].HandsPath = Sent, r.DBPath
	r.Tables = append(r.Tables, Table{Table: 3, Bots: r.Tables[0].Bots, State: Waiting, Saved: 9, HandsPath: earlier})
	r.Scores.Tables = append(r.Scores.Tables, scores.Table{Table: 3})
	panels := func(s string) string {
		_, s, _ = strings.Cut(s, "\n## What you were dealt\n")
		s, _, _ = strings.Cut(s, "\n## Every hand, in SQLite\n")
		return s
	}
	want := readFileString(t, views(t, whole, false).Summary)
	got := readFileString(t, views(t, r, false).Summary)
	if panels(got) != panels(want) || len(panels(want)) < 2000 {
		t.Errorf("got\n%s\nnot\n%s", panels(got), panels(want))
	}
	if !strings.Contains(got, "not in any number: table 3\n") || strings.Contains(got, "only in the result") {
		t.Errorf("got\n%s", got)
	}
	queries := queriesOf(got, earlier)
	if len(queries) < 4 {
		t.Errorf("%d queries", len(queries))
	}
	for _, q := range queries {
		table := map[string]string{earlier: "1", r.DBPath: "2"}[q[0]]
		for _, m := range regexp.MustCompile(`\((\d+),\d+\)`).FindAllStringSubmatch(q[1], -1) {
			if m[1] != table {
				t.Errorf("table %s's hands in %s, which has table %s's", m[1], q[0], table)
			}
		}
		if _, err := openDB(t, q[0], "mode=ro").Exec(q[1]); err != nil {
			t.Errorf("%v: %q", err, q)
		}
	}

	for gone, why := range map[string]string{
		"":            "`the run that played it was cut off before its hands were saved, or its folder is gone`",
		earlier + "x": "`the file with its hands is gone: " + earlier + "x`",
		r.DBPath:      "`its hands can't be read from " + r.DBPath + ": ", // it has five of them
	} {
		r.Tables[0].HandsPath = gone
		got = readFileString(t, views(t, r, false).Summary)
		if !strings.Contains(got, why) || !strings.Contains(got, "- Table 1 is only in the result") || !strings.Contains(got, "covers 1 of 2 tables, 280 hands") || !strings.Contains(got, "|1|") {
			t.Errorf("table 1 in %q:\n%s", gone, got)
		}
	}
}

// One table has no list of tables and no first places.
func TestAViewOfOneTable(t *testing.T) {
	r := played(t, t.TempDir())
	if _, err := openDB(t, r.DBPath, "").Exec("DELETE FROM hands WHERE table_no=2 OR hand>1; DELETE FROM seats WHERE table_no=2 OR hand>1; DELETE FROM actions WHERE table_no=2 OR hand>1; DELETE FROM chairs WHERE table_no=2"); err != nil {
		t.Fatal(err)
	}
	r.Kind, r.Tables = state.Table, r.Tables[:1]
	r.Tables[0].Hands = 1
	score(t, &r)
	s := readFileString(t, views(t, r, false).Summary)
	if !strings.Contains(s, "\nToo few hands to tell where folding would have been better: no kind of bet, call or check came up 30 times.\n") || strings.Contains(s, "stands out") {
		t.Errorf("a hint after one hand?\n%s", s)
	}
	if !strings.Contains(s, " over 1 hand, ") {
		t.Errorf("one hand isn't one:\n%s", s)
	}
	_, rows, _ := strings.Cut(s, "\n## Opponents\n")
	rows, _, _ = strings.Cut(rows, "\n## ")
	if n := len(regexp.MustCompile(`(?m)\|[+-]?[\d.,]+ unclear\|[+-]?[\d.,]+ unclear\|$`).FindAllString(rows, -1)); n != 5 {
		t.Errorf("%d opponents, not 5, with both rates unclear after one hand:\n%s", n, rows)
	}
	var b strings.Builder
	r.Views = views(t, r, true)
	ending(&b, r)
	if !strings.HasPrefix(b.String(), "Too few hands to tell where folding would have been better: no kind of bet, call or check came up 30 times.\nSummary") {
		t.Errorf("got\n%s", b.String())
	}
	if strings.Contains(s, "## Tables") || strings.Contains(s, "first at") || !strings.Contains(s, "- One table: place ") || strings.Contains(s, "NaN") || strings.Contains(s, "Inf") {
		t.Errorf("got\n%s", s)
	}
}

// Whatever a bot is called, each table keeps its cells.
func TestAViewOfHostileNames(t *testing.T) {
	r := played(t, t.TempDir())
	for i, name := range []string{"</script>|`x`|", "a|b\n|c|", "`|`", `\|\`, "same", "same"} {
		r.Seats[i].Label = name
	}
	s := readFileString(t, views(t, r, false).Summary)
	columns := 0
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(line, "|") {
			columns = 0
			continue
		}
		cells := 0
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '\\':
				i++
			case '|':
				cells++
			}
		}
		if columns == 0 {
			columns = cells
		}
		if cells != columns {
			t.Errorf("%d cells, not %d: %s", cells, columns, line)
		}
	}
	if !strings.Contains(s, "\n|same ("+short(fp('4'))+")|") {
		t.Errorf("two of one name aren't told apart:\n%s", s)
	}
}

// Nothing that goes wrong leaves a part of a file, or takes one that was there.
func TestAViewThatFails(t *testing.T) {
	defer func() { writeHTML, maxHTMLHands = runpage.Write, 200_000 }()
	r := played(t, t.TempDir())
	dir := filepath.Dir(r.ResultsPath)
	page := filepath.Join(dir, "report.html")
	writeHTML = func(w io.Writer, run *spots.Run) error {
		_, err := fmt.Fprintf(w, "%d hands", len(run.Hands))
		return err
	}
	v := views(t, r, false)
	if v.HTML != page || readFileString(t, page) != "640 hands" {
		t.Fatalf("%+v", v)
	}
	left := func(what string) {
		t.Helper()
		if got := readFileString(t, page); got != "640 hands" {
			t.Errorf("%s: the page is %q", what, got)
		}
		all, err := os.ReadDir(dir)
		if err != nil || len(all) != 3 {
			t.Errorf("%s: %v, %v", what, all, err)
		}
	}
	for what, f := range map[string]func() error{
		"an error": func() error { return errors.New("no room") },
		"a panic":  func() error { panic("no room") },
	} {
		var file io.Writer
		writeHTML = func(w io.Writer, _ *spots.Run) error {
			file = w
			io.WriteString(w, "half")
			return f()
		}
		v, err := WriteViews(context.Background(), r, dir, false)
		if err == nil || !strings.HasPrefix(err.Error(), "the run's report.html could not be written: ") || !strings.Contains(err.Error(), "no room") || strings.Contains(err.Error(), "summary.md") || v == nil || v.HTML != "" || v.Summary == "" {
			t.Errorf("%s: %+v, %v", what, v, err)
		}
		left(what)
		// Left open, the file would stay in the folder on Windows.
		if _, err := io.WriteString(file, "more"); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s: the file it was writing is still open: %v", what, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	writeHTML = func(w io.Writer, _ *spots.Run) error {
		cancel() // Ctrl-C as it is written
		_, err := io.WriteString(w, "half")
		return err
	}
	if _, err := WriteViews(ctx, r, dir, false); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	left("Ctrl-C")
	if _, err := WriteViews(context.Background(), r, filepath.Join(dir, "gone"), false); err == nil || !strings.Contains(err.Error(), "summary.md could not be written: ") || !strings.Contains(err.Error(), "; report.html could not be written: ") {
		t.Errorf("a folder that isn't there: %v", err)
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "summary.md", "x"), 0o700); err != nil { // no file can take its place
		t.Fatal(err)
	}
	writeHTML = func(w io.Writer, _ *spots.Run) error { return nil }
	if v, err := WriteViews(context.Background(), r, other, false); err == nil || strings.Contains(err.Error(), "report.html") || v == nil || v.Summary != "" || v.HTML == "" {
		t.Errorf("only the summary fails: %+v, %v", v, err)
	}

	maxHTMLHands = 639
	v = views(t, r, false)
	var b strings.Builder
	r.Views = v
	ending(&b, r)
	if v.HTML != "" || !strings.Contains(b.String(), "\nDrillable HTML: not written, a page is written for up to 639 hands\n") {
		t.Errorf("%+v:\n%s", v, b.String())
	}
}

// Written again, the files are new ones unless those that are there cover more
// hands. Then they stay as they were.
func TestAViewWrittenAgain(t *testing.T) {
	r := played(t, t.TempDir())
	first := readFileString(t, views(t, r, false).Summary)

	moved := filepath.Join(t.TempDir(), "elsewhere") // the folder's paths in the results are the old ones
	if err := os.Rename(filepath.Dir(r.ResultsPath), moved); err != nil {
		t.Fatal(err)
	}
	again := func() (*Views, string, error) {
		t.Helper()
		v, err := WriteViews(context.Background(), In(moved, r), moved, true)
		var b strings.Builder
		now := In(moved, r)
		now.Views = v
		ending(&b, now)
		return v, b.String(), err
	}
	if v, _, err := again(); err != nil || v == nil || v.Kept != "" || len(v.Hints) == 0 {
		t.Errorf("moved: %+v, %v", v, err)
	}

	path := filepath.Join(moved, "session.sqlite")
	summary, page := filepath.Join(moved, "summary.md"), filepath.Join(moved, "report.html")
	db := openDB(t, path, "")
	if _, err := db.Exec("DELETE FROM hands WHERE table_no=2; DELETE FROM seats WHERE table_no=2; DELETE FROM actions WHERE table_no=2"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stays := func(what, kept, why string) {
		t.Helper()
		had := readFileString(t, page)
		v, text, err := again()
		if v == nil || v.Kept != kept || v.Summary != summary || v.HTML != page || err == nil || !strings.HasPrefix(err.Error(), "not all of your bot's hands can be read. "+why) {
			t.Errorf("%s: %+v, %v", what, v, err)
		}
		if !strings.Contains(text, kept+"\nSummary (for agents") || !strings.Contains(text, "\nDrillable HTML (for humans") || strings.Contains(text, "stands out") || strings.Contains(text, "would have been better") {
			t.Errorf("%s:\n%s", what, text)
		}
		if got := readFileString(t, summary); strings.ReplaceAll(got, moved, filepath.Dir(r.ResultsPath)) != first || readFileString(t, page) != had {
			t.Errorf("%s: the summary is now\n%s", what, got)
		}
	}
	stays("a table fewer", "The files below are left as they were: the summary covers 640 hands, and only 360 can be read now.", "table 2: its hands can't be read from "+path+": ")

	// Of a summary that doesn't say how many it covers, only that is known.
	unsaid := func(s string) string { return s[:strings.LastIndex(s, "\n<!-- ")] }
	said, saidFirst := readFileString(t, summary), first
	first = unsaid(first)
	if err := os.WriteFile(summary, []byte(unsaid(said)), 0o600); err != nil {
		t.Fatal(err)
	}
	stays("a summary that doesn't say", "The files below are left as they were: the hands of 1 of the 2 tables can't be read now.", "table 2: ")

	// With none left, no tables are counted.
	if err := os.Rename(path, path+"x"); err != nil {
		t.Fatal(err)
	}
	stays("a summary that doesn't say, and no hands", "The files below are left as they were: none of your bot's hands can be read now.", "tables 1 and 2: ")
	if err := os.Rename(path+"x", path); err != nil {
		t.Fatal(err)
	}
	first = saidFirst

	// A table that was never there is no reason to keep them, nor is one more.
	for _, hands := range []int{360, 359} {
		if err := os.WriteFile(summary, []byte(fmt.Sprintf("old\n<!-- hands covered: %d -->\n", hands)), 0o600); err != nil {
			t.Fatal(err)
		}
		v, text, err := again()
		if err != nil || v == nil || v.Kept != "" || !strings.Contains(text, "One session can still be luck.") {
			t.Errorf("%d hands before: %+v, %v", hands, v, err)
		}
		if got := readFileString(t, summary); !strings.Contains(got, "covers 1 of 2 tables, 360 hands") || !strings.HasSuffix(got, "\n<!-- hands covered: 360 -->\n") {
			t.Errorf("%d hands before: the summary is\n%s", hands, got)
		}
	}
	remove(t, summary)
	if v, _, err := again(); err != nil || v == nil || v.Kept != "" || v.Summary == "" {
		t.Errorf("with no summary there: %+v, %v", v, err)
	}

	// With no hands left it says so, and which file it is.
	if err := os.WriteFile(summary, []byte(said), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("SQLite format 3"), 0o600); err != nil {
		t.Fatal(err)
	}
	none := "The files below are left as they were: the summary covers 640 hands, and none of them can be read now."
	stays("a damaged file", none, "tables 1 and 2: its hands can't be read from "+path+": ")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stays("no file", none, "tables 1 and 2: the file with its hands is gone: "+r.DBPath)
	remove(t, summary)
	if v, text, err := again(); v == nil || v.Summary != "" || v.HTML != page || err == nil || !strings.Contains(text, "The page is left as it was: none of your bot's hands can be read now.\n") {
		t.Errorf("only the page: %+v, %v\n%s", v, err, text)
	}
	remove(t, page)
	if v, _, err := again(); v != nil || err == nil || !strings.Contains(err.Error(), "is gone: "+r.DBPath) {
		t.Errorf("no files: %+v, %v", v, err)
	}

	// The first time, there is a summary even so: of the result and the tables.
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	writeHTML = func(io.Writer, *spots.Run) error { return errors.New("a page of no hands") }
	v, err := WriteViews(context.Background(), r, moved, false)
	if err != nil || v == nil || v.HTML != "" || v.NoHTML == "" {
		t.Fatalf("%+v, %v", v, err)
	}
	s := readFileString(t, v.Summary)
	if !strings.Contains(s, "covers 0 of 2 tables") || !strings.Contains(s, "\n## Tables\n") || strings.Contains(s, "NaN") || strings.Contains(s, "stands out") || strings.Contains(s, "```sql") {
		t.Errorf("got\n%s", s)
	}
	var b strings.Builder
	r.Views = v
	ending(&b, r)
	if strings.Contains(b.String(), "stands out") || !strings.Contains(b.String(), "Summary (for agents") {
		t.Errorf("got\n%s", b.String())
	}
}

// A bot that played no hand, though its stand-ins played whole tables.
func TestAViewOfABotThatPlayedNoHand(t *testing.T) {
	r := played(t, t.TempDir())
	if _, err := openDB(t, r.DBPath, "").Exec("UPDATE seats SET entry = 6 WHERE entry = 0"); err != nil {
		t.Fatal(err)
	}
	score(t, &r)
	r.Hands = 640
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	writeHTML = func(io.Writer, *spots.Run) error { return errors.New("a page of no hands") }
	v := views(t, r, false)
	s := readFileString(t, v.Summary)
	if v.HTML != "" || v.NoHTML == "" || !strings.Contains(s, "not in any number: table 1, 2\n") || strings.Contains(s, "NaN") || strings.Contains(s, "stands out") {
		t.Errorf("%+v:\n%s", v, s)
	}
}

func TestEarlierSummaryRefusesNonregularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, summaryFile)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := earlier(dir, &spots.Run{}, &spots.Sums{}); err == nil || !strings.Contains(err.Error(), "summary.md is not a file") {
		t.Fatalf("summary directory: %v", err)
	}
}
