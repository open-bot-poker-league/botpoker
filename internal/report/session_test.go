package report

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/scores"
)

// manyRuns is a league session as this botpoker reports it: tables 1 and 2
// finished, 3 under way and 4 sent from
// elsewhere.
func manyRuns(dir string) Results {
	r := sample(dir)
	r.Seed, r.Session, r.DBPath = 0, "s-1", ""
	bots := r.Tables[0].Bots
	r.Tables = []Table{
		{Table: 1, Hands: 9700, Bots: bots, Seed: 5, Uploaded: true, State: Sent, HandsPath: "/r/1/session.sqlite"},
		{Table: 2, Hands: 300, Bots: bots, Seed: 6, NotUploaded: "it was not sent yet", State: NotSent},
		{Table: 3, Bots: bots, Seed: 7, NotUploaded: "waits after hand 212 of 600: stopped by Ctrl-C", State: Waiting, Saved: 212, HandsPath: "/r/2/session.sqlite"},
		{Table: 4, Bots: bots, Seed: 8, Uploaded: true, State: Sent, NotScored: "its result isn't on this computer"},
	}
	one := &r.Scores.Tables[0]
	one.Hands, one.Chips = one.Hands-300, one.Chips-500
	r.Scores.Tables = append(r.Scores.Tables, scores.Table{Table: 2, Hands: 300, Chips: 500, Rank: 2}, scores.Table{Table: 3}, scores.Table{Table: 4})
	r.Scores.Rank = scores.Rank{Mean: 3, Of: 6, Tables: 2}
	return r
}

func TestASessionOfManyRuns(t *testing.T) {
	r := manyRuns(t.TempDir())
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	r, err := Read(r.ResultsPath)
	if err != nil {
		t.Fatal(err)
	}
	stands := []string{
		"4 tables: 2 sent; 1 finished but not sent; 1 still to finish.\n",
		"The numbers cover the 2 tables finished here, 10,000 hands. The leaderboards count the 2 sent, once the session is over.\n",
		"10,000 hands, 2 tables\n",
		"SQLite, table 1: gone, it was at /r/1/session.sqlite\nSQLite, table 3: gone, it was at /r/2/session.sqlite\n",
	}
	for name, show := range map[string]func(b *bytes.Buffer) error{
		"full":    func(b *bytes.Buffer) error { return Full(b, r) },
		"summary": func(b *bytes.Buffer) error { return Summary(b, r) },
	} {
		var out bytes.Buffer
		if err := show(&out); err != nil {
			t.Fatal(err)
		}
		for _, want := range stands {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s lacks %q:\n%s", name, want, out.String())
			}
		}
		// Each table that isn't in the numbers has one line, with the reason.
		for _, why := range []string{"waits after hand 212 of 600: stopped by Ctrl-C", "its result isn't on this computer"} {
			if n := strings.Count(out.String(), why); n != 1 {
				t.Errorf("%s says %q %d times:\n%s", name, why, n, out.String())
			}
		}
		if strings.Contains(out.String(), "SQLite: gone, it was at \n") {
			t.Errorf("%s:\n%s", name, out.String())
		}
	}
	// One file is named for the whole session only if it has every finished table.
	path, err := filepath.Abs("/r/1/session.sqlite") // with a drive, on Windows
	if err != nil {
		t.Fatal(err)
	}
	r.DBPath, r.Tables[0].HandsPath, r.Tables[2].HandsPath = path, path, ""
	for _, want := range []string{"\nSQLite, table 1: gone, it was at " + path + "\n", "\nSQLite: gone, it was at " + path + "\n"} {
		var out bytes.Buffer
		if err := Summary(&out, r); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%v: lacks %q:\n%s", err, want, out.String())
		}
		r.Tables[1].HandsPath = r.DBPath
	}
	for name, spoil := range map[string]func(r *Results){
		"no state at one":              func(r *Results) { r.Tables[1].State = "" },
		"an unknown state":             func(r *Results) { r.Tables[1].State = "gone" },
		"sent, not uploaded":           func(r *Results) { r.Tables[1].State = Sent },
		"uploaded, not sent":           func(r *Results) { r.Tables[0].State = NotSent },
		"waiting, and counted":         func(r *Results) { r.Tables[1].State = Waiting },
		"set aside, and counted":       func(r *Results) { r.Tables[1].State = SetAside },
		"waiting, and over":            func(r *Results) { r.Over = true },
		"sent, uncounted, no word":     func(r *Results) { r.Tables[3].NotScored = "" },
		"counted, and said not to be":  func(r *Results) { r.Tables[0].NotScored = "x" },
		"counted, with hands saved":    func(r *Results) { r.Tables[0].Saved = 5 },
		"a relative path of the hands": func(r *Results) { r.DBPath = "x" },
		"no path of the run's log":     func(r *Results) { r.LogPath = "" },
	} {
		x := manyRuns(t.TempDir())
		x.Tables = slices.Clone(x.Tables)
		spoil(&x)
		if err := x.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A session with no table finished yet has no numbers, and says so.
func TestASessionWithNoTableFinished(t *testing.T) {
	r := manyRuns(t.TempDir())
	r.Tables = r.Tables[2:3]
	r.Tables[0].Table, r.Hands, r.Scores = 1, 0, scores.Scores{Tables: []scores.Table{{Table: 1}}}
	for i := range r.Seats {
		r.Seats[i].Hands, r.Seats[i].Chips, r.Seats[i].BB100, r.Seats[i].SE2 = 0, 0, 0, 0
	}
	for _, show := range []func(b *bytes.Buffer) error{func(b *bytes.Buffer) error { return Full(b, r) }, func(b *bytes.Buffer) error { return Summary(b, r) }} {
		var out bytes.Buffer
		if err := show(&out); err != nil || !strings.Contains(out.String(), "1 table: 1 still to finish.\n") || strings.Count(out.String(), "waits after hand 212") != 1 ||
			!strings.Contains(out.String(), "No table is finished here yet") || strings.Contains(out.String(), "NaN") {
			t.Errorf("%v\n%s", err, out.String())
		}
	}
}

// What the leaderboards count is what the league has: another result for a
// table counts there too, and so does a table that is missing.
func TestWhatTheLeaderboardsCount(t *testing.T) {
	const none = " A table that the league doesn't have counts there as missing."
	for _, c := range []struct {
		name string
		set  func(r *Results)
		want string
	}{
		{"under way", func(r *Results) {}, "count the 2 sent, once the session is over.\n"},
		{"another result", func(r *Results) { r.Tables[1].State = OtherResult }, "count the 2 sent, and the league's other result for 1 more, once the session is over.\n"},
		{"missing", func(r *Results) { r.Tables[1].State = Missing }, "count the 2 sent, once the session is over." + none + "\n"},
		{"over, one set aside", func(r *Results) { r.Over, r.Tables[2].State = true, SetAside }, "count at least the 2 sent." + none + "\n"},
		{"over, one missing", func(r *Results) { r.Over, r.Tables[2].State = true, Missing }, "count the 2 sent." + none + "\n"},
		{"over, all there", func(r *Results) {
			r.Over, r.Tables[1].State = true, OtherResult
			r.Tables[2] = Table{Table: 3, Bots: r.Tables[2].Bots, Seed: 7, Uploaded: true, State: Sent, NotScored: "its result isn't on this computer"}
		}, "count the 3 sent, and the league's other result for 1 more.\n"},
	} {
		r := manyRuns(t.TempDir())
		c.set(&r)
		if err := Write(r); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var out bytes.Buffer
		if err := Summary(&out, r); err != nil || !strings.Contains(out.String(), "The leaderboards "+c.want) {
			t.Errorf("%s: %v: lacks %q:\n%s", c.name, err, c.want, out.String())
		}
	}
}

func TestReportEscapesSavedText(t *testing.T) {
	r := manyRuns(t.TempDir())
	const mark = "\u202e"
	r.Session += mark
	r.Stopped = "stopped" + mark
	r.Seats[0].Fault = "fault" + mark
	r.Tables[2].NotUploaded = "unsent" + mark
	r.Tables[3].NotScored = "unscored" + mark
	r.Tables[0].HandsPath += mark
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	r, err := Read(r.ResultsPath)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Full(&out, r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), mark) {
		t.Fatalf("unescaped text: %q", out.String())
	}
	for _, field := range []string{"s-1", "stopped", "fault", "unsent", "unscored", "session.sqlite"} {
		if !strings.Contains(out.String(), field+`\u202e`) {
			t.Errorf("missing escaped %s", field)
		}
	}
}

// A table under way names the hands that are saved, and tables that wait alike
// with none saved share a line.
func TestTablesStillToPlay(t *testing.T) {
	r := manyRuns(t.TempDir())
	bots := r.Tables[0].Bots
	wait := func(n, saved int, why string) Table {
		return Table{Table: n, Bots: bots, Seed: 9, NotUploaded: why, State: Waiting, Saved: saved}
	}
	r.Tables = append(r.Tables[:2:2], wait(3, 412, "188 still to play"), wait(4, 1, "599 still to play"), wait(5, 0, "still to play"),
		wait(6, 0, "still to play"), wait(7, 0, "its bot stopped"), wait(8, 0, "still to play"), wait(9, 2, "598 still to play"),
		wait(10, 0, "still to play"), wait(11, 0, "still to play"), wait(12, 0, "still to play"),
		wait(13, 5, "its bot stopped"), wait(14, 0, "its bot stopped"), wait(15, 6, "its bot stopped"))
	r.Scores.Tables = r.Scores.Tables[:2:2]
	for n := 3; n <= 15; n++ {
		r.Scores.Tables = append(r.Scores.Tables, scores.Table{Table: n})
	}
	lines := func(s string) (out []string) {
		for l := range strings.Lines(s) {
			if strings.HasPrefix(l, "Table") && !strings.HasPrefix(l, "Tables uploaded") {
				l, _, _ = strings.Cut(strings.TrimSpace(l), ": bot a, ")
				out = append(out, l)
			}
		}
		return out
	}
	var summary, full bytes.Buffer
	if err := errors.Join(Summary(&summary, r), Full(&full, r)); err != nil {
		t.Fatal(err)
	}
	if got, want := lines(summary.String()), []string{
		"Table 1, 9,700 hands, uploaded",
		"Table 2, 300 hands, not uploaded (it was not sent yet)",
		"Table 3, 412 hands saved, not uploaded (188 still to play)",
		"Table 4, 1 hand saved, not uploaded (599 still to play)",
		"Tables 5 to 6, no hands saved yet, not uploaded (still to play)",
		"Table 7, no hands saved yet, not uploaded (its bot stopped)",
		"Table 8, no hands saved yet, not uploaded (still to play)",
		"Table 9, 2 hands saved, not uploaded (598 still to play)",
		"Tables 10 to 12, no hands saved yet, not uploaded (still to play)",
		"Table 13, 5 hands saved, not uploaded (its bot stopped)",
		"Table 14, no hands saved yet, not uploaded (its bot stopped)",
		"Table 15, 6 hands saved, not uploaded (its bot stopped)",
	}; !slices.Equal(got, want) {
		t.Errorf("summary:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got, want := lines(full.String()), []string{
		"Table 3, 412 hands saved: 188 still to play.",
		"Table 4, 1 hand saved: 599 still to play.",
		"Tables 5 to 6, no hands saved yet: still to play.",
		"Table 7, no hands saved yet: its bot stopped.",
		"Table 8, no hands saved yet: still to play.",
		"Table 9, 2 hands saved: 598 still to play.",
		"Tables 10 to 12, no hands saved yet: still to play.",
		"Table 13, 5 hands saved: its bot stopped.",
		"Table 14, no hands saved yet: its bot stopped.",
		"Table 15, 6 hands saved: its bot stopped.",
	}; !slices.Equal(got, want) {
		t.Errorf("full report:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
