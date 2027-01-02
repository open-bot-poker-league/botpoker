package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// named is a run of played's two tables, dealt from seed on day of a month.
func named(t *testing.T, name string, day int, seed uint64) Named {
	t.Helper()
	folder := name
	if runtime.GOOS == "windows" { // no name of a folder holds a '|' there
		folder = strings.ReplaceAll(name, "|", "_")
	}
	dir := filepath.Join(t.TempDir(), folder)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := played(t, dir)
	r.Seed, r.StartedAt = seed, time.Date(2026, 12, day, 1, 2, 3, 0, time.UTC)
	return Named{Name: name, Dir: dir, Results: r}
}

// several writes the report over runs, and returns it with the run its page is
// written from and its summary.
func several(t *testing.T, runs ...Named) (*Several, *spots.Run, string) {
	t.Helper()
	parts, err := Choose(runs)
	if err != nil {
		t.Fatal(err)
	}
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	var page spots.Run
	writeHTML = func(_ io.Writer, r *spots.Run) error { page = *r; return nil }
	s, err := WriteSeveral(context.Background(), parts, func() (string, error) { return t.TempDir(), nil })
	if err != nil {
		t.Fatal(err)
	}
	return s, &page, readFileString(t, s.Views.Summary)
}

func text(t *testing.T, s *Several) string {
	t.Helper()
	var b strings.Builder
	if err := s.Text(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*max(1, math.Abs(a), math.Abs(b)) }

// Three runs of the same hands but for their seeds: every number of the page
// and the summary is three times one run's, and each query finds its hands in
// the file it is for.
func TestSeveralRunsTogether(t *testing.T) {
	a, b, c := named(t, "a", 1, 5), named(t, "b", 2, 6), named(t, "c", 3, 7)
	b.Results.Kind = state.Table
	a.Results.Scores.Tables[1].Rank, b.Results.Scores.Tables[1].Rank, c.Results.Scores.Tables[1].Rank = 2, 1, 2
	b.Results.Seats[4].Label, b.Results.Seats[4].Version, b.Results.Seats[4].Fingerprint = "three", "2", fp('9') // another version of a name
	for i := range b.Results.Tables {
		bots := slices.Clone(b.Results.Tables[i].Bots)
		bots[slices.Index(bots, fp('4'))] = fp('9')
		b.Results.Tables[i].Bots = bots
	}
	_, two, _ := several(t, a, named(t, "x", 2, 6))
	s, page, summary := several(t, c, a, b)

	if got, want := len(page.Hands)*2, len(two.Hands)*3; got != want || page.Result.Hands != 1920 || s.Views.Hands != 1920 {
		t.Errorf("%d hands, not %d: %+v", got/2, want/2, page.Result)
	}
	for i, x := range page.Tables {
		if x.Table != i+1 || x.Run != i/2+1 || x.Number != i%2+1 || x.Points == nil {
			t.Errorf("table %d: %+v", i, x)
		}
	}
	count := map[int]int{}
	for _, h := range page.Hands {
		count[h.Table]++
	}
	if want := map[int]int{1: 360, 2: 280, 3: 360, 4: 280, 5: 360, 6: 280}; !reflect.DeepEqual(count, want) {
		t.Errorf("hands by table: %v", count)
	}
	if page.Kind != "" || page.Runs[0].Name != "a" || page.Runs[1].Kind != state.Table || page.Runs[2].Name != "c" || page.Runs[1].Tables != 2 || page.Runs[1].Result.Hands != 640 || len(page.Opponents) != 6 {
		t.Errorf("runs %+v, opponents %+v", page.Runs, page.Opponents)
	}
	if !slices.Equal(page.Notes, []string{"These runs are of different kinds: starter (runs 1 and 3), table (run 2)."}) {
		t.Errorf("notes %q", page.Notes)
	}
	firsts := 0
	for _, r := range page.Runs {
		firsts += r.Result.Firsts
		if !near(r.Result.BB100, page.Result.BB100) || !near(r.Result.Net*3, page.Result.Net) {
			t.Errorf("%+v in %+v", r.Result, page.Result)
		}
	}
	if firsts != 1 || page.Runs[1].Result.Firsts != 1 || page.Result.Firsts != 1 {
		t.Errorf("first at %d, not %d", firsts, page.Result.Firsts)
	}
	for _, want := range []string{"- 3 runs, listed below, each table counted once\n", "|2|b|table|2026-12-02T01:02:03Z|2|", "\n|2|1|", "|three 2|640|", "|two|1920|", "|four|1280|", "From 1,920 hands of 3 runs."} {
		if !strings.Contains(summary, want) {
			t.Errorf("no %q in\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "One session") || strings.Contains(summary, "- Seed 5") {
		t.Errorf("one run's words in\n%s", summary)
	}

	queries := queriesOf(summary, "")
	if len(queries) < 1+len(page.Hints) || len(page.Hints) == 0 {
		t.Fatalf("%d queries, %d hints", len(queries), len(page.Hints))
	}
	found, files := 0, map[string]bool{}
	for _, q := range queries {
		files[q[0]] = true
		rows, err := openDB(t, q[0], "mode=ro").Query(q[1])
		if err != nil {
			t.Fatalf("%v: %s", err, q[1])
		}
		n := 0
		for rows.Next() {
			n++
		}
		rows.Close()
		if want := strings.Count(q[1], "),(") + 1; strings.Contains(q[1], "VALUES") {
			found += n
			if n != want {
				t.Errorf("%d hands, not %d: %s", n, want, q[1])
			}
		} else if n == 0 {
			t.Errorf("nothing to replay: %s", q[1])
		}
	}
	want := 0
	for _, h := range page.Hints {
		want += min(h.Hands, maxBehind)
	}
	if found != want || len(files) < 2 {
		t.Errorf("%d hands behind the hints, not %d, in %d files", found, want, len(files))
	}

	got := text(t, s)
	for _, want := range []string{"yours over 3 runs\nAll: ", " over 1,920 hands, first at ", " of 6 tables", "\n   2. b: ", "From 1,920 hands of 3 runs.", "Summary (for agents, ", "Drillable HTML (for humans"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "SQLite") || strings.Contains(got, "One session") {
		t.Errorf("text\n%s", got)
	}
	var printed bytes.Buffer
	var o struct {
		Runs    []spots.Part
		Result  spots.Result
		Summary string `json:"summary_path"`
		HTML    string `json:"html_path"`
		Dir     string `json:"run_dir"`
	}
	if err := errors.Join(s.JSON(&printed), json.Unmarshal(printed.Bytes(), &o)); err != nil || len(o.Runs) != 3 || o.Result.Hands != 1920 || o.Summary != s.Views.Summary || o.HTML == "" || o.Dir != filepath.Dir(o.Summary) {
		t.Errorf("%v, %s", err, printed.String())
	}
}

// For a script the result has all hands, and beside it is how many of them the
// hints are from.
func TestHowManyHandsTheHintsAreFrom(t *testing.T) {
	a, b := named(t, "a", 1, 5), named(t, "b", 2, 6)
	for _, want := range []int{1280, 640} {
		s, _, _ := several(t, a, b)
		var printed bytes.Buffer
		var o struct {
			Result spots.Result
			Read   int `json:"hands_read"`
		}
		if err := errors.Join(s.JSON(&printed), json.Unmarshal(printed.Bytes(), &o)); err != nil || o.Result.Hands != 1280 || o.Read != want {
			t.Errorf("%v, not %d hands of 1280: %s", err, want, printed.String())
		}
		remove(t, b.Results.DBPath)
	}
}

// The ± over runs is that of all their hands, from the nets themselves.
func TestTheRateOverRuns(t *testing.T) {
	nets := [][]float64{{100, -300, 50}, {-20}, {}, {1000, -1000, 0, 40, 7}}
	var tables []spots.Source
	var n int
	var sum, squares float64
	for _, table := range nets {
		var s, q float64
		for _, x := range table {
			s, q = s+x, q+x*x
		}
		bb100, se := scores.Rate(len(table), s, q, 20)
		tables = append(tables, spots.Source{Score: scores.Table{Hands: len(table), Chips: int64(s), BB100: bb100, SE2: se}})
		n, sum, squares = n+len(table), sum+s, squares+q
	}
	bb100, se := scores.Rate(n, sum, squares, 20)
	if got := resultOf(tables, 20); got.Hands != n || !near(got.BB100, bb100) || !near(got.SE2, se) || !near(got.Net, sum/20) {
		t.Errorf("%+v, not %v ± %v over %d", got, bb100, se, n)
	}
}

// Of several runs, those that could draw only some of the opponents are named.
func TestSeveralSayWhoseDrawWasLimited(t *testing.T) {
	a, b := named(t, "a", 1, 5), named(t, "b", 2, 6)
	b.Results.HereOnly = true
	parts, err := Choose([]Named{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if got := parts.Notes(); !slices.Equal(got, []string{"Run 2: " + hereOnly}) {
		t.Errorf("%q", got)
	}
}

// What counts of the runs named: each table once.
func TestEachTableOnce(t *testing.T) {
	session := func(n Named) Named {
		n.Results.Kind, n.Results.Session, n.Results.Seed = state.League, "s-1", 0
		return n
	}
	t.Run("a run named twice", func(t *testing.T) {
		a := named(t, "a", 1, 5)
		copied := a
		copied.Name, copied.Results.ResultsPath = "a-copy", "/elsewhere/results.json"
		parts, err := Choose([]Named{a, copied, a})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := parts.One(); !ok || !strings.Contains(strings.Join(parts.Notes(), "\n"), "a was named more than once, and counts once.") {
			t.Errorf("%q", parts.Notes())
		}
	})
	t.Run("a copy without its hands", func(t *testing.T) {
		for name, spoil := range map[string]func(path string) error{
			"gone":    os.Remove,
			"damaged": func(path string) error { return os.Truncate(path, 100) },
		} {
			for _, kind := range []func(Named) Named{func(n Named) Named { return n }, session} {
				a, z := kind(named(t, "a", 1, 5)), kind(named(t, "z", 1, 5)) // z's name is the last, so it would be picked
				if err := spoil(z.Results.DBPath); err != nil {
					t.Fatal(err)
				}
				parts, err := Choose([]Named{a, z})
				if n, ok := parts.One(); err != nil || !ok || n.Name != "a" || !slices.Equal(parts.Notes(), []string{"z was named more than once, and counts once."}) {
					t.Errorf("%s: %s, %v, %q", name, n.Name, err, parts.Notes())
				}
				other := kind(named(t, "a", 1, 5))
				if parts, _ := Choose([]Named{other, kind(named(t, "z", 1, 5))}); parts[0].Name != "z" {
					t.Errorf("with both whole: %s", parts[0].Name)
				}
			}
		}
		// A session's newest run counts as it stands, whatever can be read.
		old, late := session(named(t, "old", 1, 0)), session(named(t, "late", 2, 0))
		remove(t, late.Results.DBPath)
		if parts, _ := Choose([]Named{old, late}); parts[0].Name != "late" {
			t.Errorf("not the newest run of a session: %s", parts[0].Name)
		}
	})
	t.Run("runs of one session", func(t *testing.T) {
		old, late, other := session(named(t, "old", 1, 0)), session(named(t, "late", 3, 0)), named(t, "other", 2, 9)
		// The newest leaves out table 2, which the league has another result for.
		late.Results.Tables[1].Hands, late.Results.Tables[1].State = 0, OtherResult
		late.Results.Scores.Tables[1] = scores.Table{Table: 2}
		late.Results.Tables[1].Bots = append(slices.Clone(late.Results.Tables[1].Bots[:5]), fp('8')) // at no table that counts
		late.Results.Seats = append(late.Results.Seats, Seat{Label: "eight", Fingerprint: fp('8')})
		_, page, summary := several(t, late, other, old)
		if len(page.Runs) != 2 || page.Runs[1].Name != "late" || page.Runs[1].Tables != 1 || !slices.Equal(page.Runs[1].NotCounted, []int{2}) || page.Result.Hands != 640+360 || len(page.Hands) != 1000 || len(page.Opponents) != 5 {
			t.Errorf("%+v, %+v, %+v", page.Runs, page.Result, page.Opponents)
		}
		for _, want := range []string{"- old is not counted by itself: it is of the same League Session as run 2, which is newer and covers the session up to then.\n", "- Run 2, with no hand of your bot's in a result here (yet), so not in any number: table 2\n"} {
			if !strings.Contains(summary, want) {
				t.Errorf("no %q in\n%s", want, summary)
			}
		}
	})
	t.Run("the same hands", func(t *testing.T) {
		a, again, c := named(t, "a", 1, 5), named(t, "again", 2, 5), named(t, "c", 3, 6)
		s, page, _ := several(t, a, again, c)
		if len(page.Runs) != 2 || len(page.Hands) != 1280 || page.Result.Hands != 1280 {
			t.Errorf("%+v, %+v", page.Runs, page.Result)
		}
		if got := text(t, s); !strings.Contains(got, "\na is not counted: the same hands, with the same seed, bots and chairs, are in run 1.\n") || strings.Contains(got, "too small") {
			t.Errorf("text\n%s", got)
		}
		if page.Runs[0].Name != "again" {
			t.Errorf("not the newest: %+v", page.Runs)
		}
		if err := os.Truncate(again.Results.DBPath, 100); err != nil { // the other's can be read
			t.Fatal(err)
		}
		if _, page, summary := several(t, a, again, c); page.Runs[0].Name != "a" || len(page.Hands) != 1280 ||
			!strings.Contains(summary, "- again is not counted: the same hands, with the same seed, bots and chairs, are in run 1, and only there can they be read.\n") {
			t.Errorf("with again's hands damaged: %+v, %d hands", page.Runs, len(page.Hands))
		}
	})
	t.Run("one table of the same hands", func(t *testing.T) {
		a, b := named(t, "a", 1, 5), named(t, "b", 2, 5)
		bots := b.Results.Tables[1].Bots
		b.Results.Tables[1].Bots = []string{bots[0], bots[2], bots[1], bots[3], bots[4], bots[5]} // two other chairs
		_, page, summary := several(t, a, b)
		if page.Result.Hands != 640+280 || page.Runs[0].Tables != 1 || page.Tables[0].Number != 2 {
			t.Errorf("%+v, %+v", page.Runs, page.Result)
		}
		for _, want := range []string{"- Seed 5 is the seed of runs 1 and 2, so the same cards were dealt in each: together they say less than as many new hands would, and the ± over all of them can be too small.\n", "- Table 1 of run 1 is not counted: the same hands, with the same seed, bots and chairs, are in run 2.\n"} {
			if !strings.Contains(summary, want) {
				t.Errorf("no %q in\n%s", want, summary)
			}
		}
	})
	t.Run("other tables of one seed", func(t *testing.T) {
		a, b := named(t, "a", 1, 5), named(t, "b", 2, 5)
		b.Results.Tables[1].Bots = b.Results.Tables[0].Bots // at a's table 1 and b's table 2: other cards
		a.Results.Tables, a.Results.Scores.Tables = a.Results.Tables[:1], a.Results.Scores.Tables[:1]
		b.Results.Tables, b.Results.Scores.Tables = b.Results.Tables[1:], b.Results.Scores.Tables[1:]
		parts, err := Choose([]Named{a, b})
		if _, one := parts.One(); err != nil || one || len(parts.Notes()) != 0 {
			t.Errorf("%v, %q", err, parts.Notes())
		}
	})
	t.Run("more hands of one seed", func(t *testing.T) {
		a, b := named(t, "a", 1, 5), named(t, "b", 2, 5)
		a.Results.Scores.Tables[0].Hands++ // a's table 1 went on for longer, and b's table 2
		b.Results.Scores.Tables[1].Hands++
		parts, err := Choose([]Named{a, b})
		want := []string{"Table 2 of run 1 is not counted: the same hands, with the same seed, bots and chairs, are in run 2, which played more of them.",
			"Table 1 of run 2 is not counted: the same hands, with the same seed, bots and chairs, are in run 1, which played more of them."}
		if err != nil || !slices.Equal(parts.Notes(), want) { // and no warning: table 1's cards aren't table 2's
			t.Errorf("%v, %q", err, parts.Notes())
		}

		a.Results.Scores.Tables[1].Hands += 2
		parts, _ = Choose([]Named{a, b})
		if n, ok := parts.One(); !ok || n.Name != "a" || !slices.Equal(parts.Notes(), []string{"b is not counted: the same hands, with the same seed, bots and chairs, are in a, which played more of them."}) {
			t.Errorf("%q", parts.Notes())
		}

		remove(t, a.Results.DBPath) // the longer one counts all the same
		if n, _ := parts.One(); n.Name != "a" {
			t.Errorf("%+v", n.Name)
		}
		b.Results.Scores.Tables[1].Hands = a.Results.Scores.Tables[1].Hands
		third := named(t, "third", 3, 5)
		parts, _ = Choose([]Named{a, b, third}) // of the third's tables one is in each
		if got := parts.Notes(); !slices.Contains(got, "Table 1 of third is not counted: the same hands, with the same seed, bots and chairs, are in run 1, which played more of them.") ||
			!slices.Contains(got, "Table 2 of third is not counted: the same hands, with the same seed, bots and chairs, are in run 2, which played more of them.") {
			t.Errorf("%q", got)
		}
	})
}

// A report that can't be written leaves no folder.
func TestAReportThatFails(t *testing.T) {
	defer func(f func(io.Writer, *spots.Run) error) { writeHTML = f }(writeHTML)
	writeHTML = func(io.Writer, *spots.Run) error { return errors.New("no room") }
	parts, err := Choose([]Named{named(t, "a", 1, 5), named(t, "b", 2, 6)})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "new")
	_, err = WriteSeveral(context.Background(), parts, func() (string, error) { return dir, os.Mkdir(dir, 0o700) })
	if err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is left: %v", err)
	}
}

func TestRunsThatAreNoReport(t *testing.T) {
	a, b := named(t, "a", 1, 5), named(t, "b", 2, 6)
	c := named(t, "c", 3, 7)
	b.Results.Challenger = fp('1')
	_, err := Choose([]Named{a, b, c})
	if !errors.Is(err, ErrRuns) || !strings.Contains(err.Error(), ": a, c\n") || !strings.HasSuffix(err.Error(), ": b") {
		t.Errorf("two versions: %v", err)
	}
	made := func() (string, error) { t.Error("a folder was made"); return t.TempDir(), nil }
	c.Results.Scores.BigBlind = 50
	parts, _ := Choose([]Named{a, c})
	if _, err := WriteSeveral(context.Background(), parts, made); !errors.Is(err, ErrRuns) || !strings.Contains(err.Error(), "big blinds") {
		t.Errorf("two big blinds: %v", err)
	}
	for _, r := range []*Results{&a.Results, &c.Results} {
		r.Scores.BigBlind = 0
		for i := range r.Scores.Tables {
			r.Scores.Tables[i] = scores.Table{Table: i + 1}
		}
	}
	parts, _ = Choose([]Named{a, c})
	if _, err := WriteSeveral(context.Background(), parts, made); !errors.Is(err, ErrRuns) {
		t.Errorf("no hands: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	parts, _ = Choose([]Named{named(t, "x", 1, 5), named(t, "y", 1, 6)})
	if _, err := WriteSeveral(ctx, parts, made); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Tables whose hands are gone are in the result and the lists alone, and too
// many hands for a page are too many over all the runs.
func TestSeveralRunsAtTheEdges(t *testing.T) {
	a, b := named(t, "a|b", 1, 5), named(t, "b", 2, 6)
	remove(t, b.Results.DBPath)
	s, page, summary := several(t, a, b)
	if page.Result.Hands != 1280 || len(page.Hands) != 640 || page.Tables[2].Missing == "" || page.Tables[0].Missing != "" {
		t.Errorf("%+v, %d hands", page.Tables, len(page.Hands))
	}
	for _, want := range []string{"- Run 2, tables 1 and 2 are only in the result and in the list of tables: `the file with its hands is gone: ", "covers 2 of 4 tables, 640 hands", `|1|a\|b|starter|`, "From 640 hands of 1 run."} {
		if !strings.Contains(summary, want) {
			t.Errorf("no %q in\n%s", want, summary)
		}
	}
	if got := text(t, s); !strings.Contains(got, "The hands of 2 of the 4 tables can't be shown") {
		t.Errorf("text\n%s", got)
	}
	defer func(n int) { maxHTMLHands = n }(maxHTMLHands)
	maxHTMLHands = 1279
	s, _, _ = several(t, a, b)
	if s.Views.HTML != "" || !strings.Contains(text(t, s), "Drillable HTML: not written, a page is written for up to 1,279 hands") {
		t.Errorf("%+v", s.Views)
	}
	maxHTMLHands = 1280
	if s, _, _ = several(t, a, b); s.Views.HTML == "" {
		t.Errorf("%+v", s.Views)
	}
	remove(t, a.Results.DBPath)
	if s, _, summary = several(t, a, b); s.Views.HTML != "" || s.Views.NoHTML == "" || strings.Contains(summary, "NaN") || strings.Contains(summary, "stands out") {
		t.Errorf("%+v\n%s", s.Views, summary)
	}
}

// A folder that was moved: the paths are where its files are now.
func TestResultsInAMovedFolder(t *testing.T) {
	r := played(t, t.TempDir())
	r.Tables[0].HandsPath, r.Tables[1].HandsPath = r.DBPath, "/another/session.sqlite"
	was := fmt.Sprint(r)
	if got := In(t.TempDir(), r); !reflect.DeepEqual(got, r) {
		t.Errorf("not there: %+v", got)
	}
	dir := t.TempDir()
	if err := os.Rename(r.DBPath, filepath.Join(dir, "session.sqlite")); err != nil {
		t.Fatal(err)
	}
	got := In(dir, r)
	if want := filepath.Join(dir, "session.sqlite"); got.DBPath != want || got.Tables[0].HandsPath != want || got.Tables[1].HandsPath != "/another/session.sqlite" || got.LogPath != r.LogPath {
		t.Errorf("%+v", got)
	}
	if fmt.Sprint(r) != was {
		t.Errorf("In changed what it was given: %+v", r)
	}
}
