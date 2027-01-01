package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

func fp(c byte) string { return strings.Repeat(string(c), 64) }

func sample(dir string) Results {
	r := Results{
		Kind:        state.League,
		StartedAt:   time.Date(2026, 12, 19, 7, 16, 0, 0, time.UTC),
		Challenger:  fp('a'),
		Wasm:        "/home/c/mybot.wasm",
		Elapsed:     42.5,
		Seed:        18446744073709551557, // above 2^53: a double would round it
		Hands:       10000,
		DBPath:      filepath.Join(dir, "session.sqlite"),
		ResultsPath: filepath.Join(dir, "results.json"),
		LogPath:     filepath.Join(dir, "run.log"),
	}
	for i, c := range []byte("abcdef") {
		r.Seats = append(r.Seats, Seat{Label: "bot " + string(c), Fingerprint: fp(c), Hands: 10000, Chips: int64(i-2) * 1000, BB100: float64(i-2) * 1.25, SE2: 3})
		if c != 'a' {
			r.Defenders = append(r.Defenders, fp(c))
		}
	}
	r.Tables = []Table{{Table: 1, Hands: 10000, Bots: []string{fp('a'), fp('b'), fp('c'), fp('d'), fp('e'), fp('f')}}}
	r.Scores = scores.Scores{Hands: 10000, BigBlind: 100, Split: split(),
		Tables:    []scores.Table{{Table: 1, Hands: 10000, Chips: -2000, BB100: -0.2, SE2: 3, Rank: 4}},
		Rank:      scores.Rank{Mean: 4, Of: 6, Tables: 1},
		Endings:   endings(),
		Positions: positions(),
		Style:     scores.Style{VPIP: scores.Count{N: 2600, Of: 10000}, PFR: scores.Count{N: 2000, Of: 10000}, CBet: scores.Count{N: 200, Of: 400}, FoldToCBet: scores.Count{N: 100, Of: 250}},
		Opponents: opponents(r.Defenders, 10000),
	}
	return r
}

// endings are the challenger's -2,000 chips over 10,000 hands by how they ended.
func endings() scores.Endings {
	return scores.Endings{
		FoldPreflop: scores.Part{Hands: 6000, Chips: -50000, BB100: -5, SE2: 0.25},
		FoldFlop:    scores.Part{Hands: 500, Chips: -30000, BB100: -3, SE2: 0.5},
		FoldTurn:    scores.Part{Hands: 100, Chips: -10000, BB100: -1, SE2: 0.3},
		FoldRiver:   scores.Part{Hands: 50, Chips: -10000, BB100: -1, SE2: 0.4},
		Uncontested: scores.Part{Hands: 2000, Chips: 150000, BB100: 15, SE2: 0.5},
		Showdown:    scores.Part{Hands: 1350, Chips: -52000, BB100: -5.2, SE2: 3.5},
	}
}

// positions are the same by position.
func positions() scores.Positions {
	return scores.Positions{
		BTN: scores.Net{Hands: 1667, Chips: 3000, BB100: 1.8, SE2: 7},
		SB:  scores.Net{Hands: 1667, Chips: -1000, BB100: -0.6, SE2: 6},
		BB:  scores.Net{Hands: 1667, Chips: -6000, BB100: -3.6, SE2: 6},
		UTG: scores.Net{Hands: 1667, Chips: 1000, BB100: 0.6, SE2: 8},
		HJ:  scores.Net{Hands: 1666, Chips: 500, BB100: 0.3, SE2: 7},
		CO:  scores.Net{Hands: 1666, Chips: 500, BB100: 0.3, SE2: 7},
	}
}

// opponents are one per defender, each of hands hands with the challenger.
func opponents(defenders []string, hands int) []scores.Opponent {
	var os []scores.Opponent
	for i, d := range defenders {
		os = append(os, scores.Opponent{Fingerprint: d, Own: scores.Net{Hands: hands, Chips: int64(i) * 100, BB100: float64(i) / 10, SE2: 4},
			Style: scores.Style{VPIP: scores.Count{N: hands / 4, Of: hands}, PFR: scores.Count{N: hands / 5, Of: hands}, CBet: scores.Count{N: 30, Of: 40}},
			You:   scores.Versus{Chips: float64(-i) * 100, BB100: float64(-i) / 10, SE2: 2}})
	}
	return os
}

// split is the challenger's -2,000 chips over 10,000 hands, four ways.
func split() scores.Split {
	return scores.Split{
		WonWithout:  scores.Part{Hands: 2000, Chips: 150000, BB100: 15, SE2: 0.5},
		LostWithout: scores.Part{Hands: 7000, Chips: -100000, BB100: -10, SE2: 0.25},
		WonAt:       scores.Part{Hands: 500, Chips: 400000, BB100: 40, SE2: 2.5},
		LostAt:      scores.Part{Hands: 500, Chips: -452000, BB100: -45.2, SE2: 2.75},
	}
}

// starterSample is a starter run: the challenger and six bots at six
// tables, each table leaving one of the six out.
func starterSample(dir string) Results {
	r := sample(dir)
	r.Kind = state.Beginner
	r.Seats = append(r.Seats, Seat{Label: "bot g", Fingerprint: fp('g'), Hands: 8334})
	r.Defenders = append(r.Defenders, fp('g'))
	r.Tables = nil
	for n := range 6 {
		t := Table{Table: n + 1, Hands: 1667, Bots: []string{fp('a')}}
		if n >= 4 {
			t.Hands = 1666
		}
		for k, d := range r.Defenders {
			if k != n {
				t.Bots = append(t.Bots, d)
			}
		}
		r.Tables = append(r.Tables, t)
		chips := []int64{-1000, 500, -1500, 0, 2000, -2000}[n]
		r.Scores.Tables = append(r.Scores.Tables[:n], scores.Table{Table: n + 1, Hands: t.Hands, Chips: chips,
			BB100: float64(chips) / float64(t.Hands), SE2: 9.5, Rank: []int{6, 3, 5, 4, 1, 6}[n]})
	}
	r.Scores.Rank = scores.Rank{Mean: 25.0 / 6, SE2: 0.79, Of: 6, Tables: 6}
	r.Scores.Opponents = opponents(r.Defenders, 8333)
	return r
}

func TestAStarterRunOfSixTables(t *testing.T) {
	r := starterSample(t.TempDir())
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Table 6, 1,666 hands: bot a, bot b, bot c, bot d, bot e, bot f\n") {
		t.Fatalf("summary:\n%s", out.String())
	}
}

func TestStarterOpponentsFromResults(t *testing.T) {
	// These fields already exist in results.json, including the old
	// one-table run. A stopped five-bot run still lists its six tables.
	for _, c := range []struct {
		name string
		json string
		want string
	}{
		{"six", `{"defenders":["a","b","c","d","e","f"],"tables":[{},{},{},{},{},{}]}`, "the six Starter Bots"},
		{"old twin", `{"defenders":["a","b","c","d","e"],"tables":[{}]}`, "the other five Starter Bots"},
		{"five", `{"defenders":["a","b","c","d","e"],"tables":[{},{},{},{},{},{}]}`, "the five Starter Bots"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := Results{Kind: state.Beginner}
			if err := json.Unmarshal([]byte(c.json), &r); err != nil {
				t.Fatal(err)
			}
			if got := against(r); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestWriteIsTheJSONObject(t *testing.T) {
	dir := t.TempDir()
	r := sample(dir)
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(r.ResultsPath)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := JSON(&out, r); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(file, out.Bytes()) {
		t.Fatal("results.json and the --json object differ")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".results-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	var m map[string]any
	if err := json.Unmarshal(file, &m); err != nil {
		t.Fatal(err)
	}
	if m["hands"] != float64(10000) || m["db_path"] != r.DBPath {
		t.Fatalf("hands %v, db_path %v", m["hands"], m["db_path"])
	}
	if m["run_dir"] != dir || m["hands_path"] != r.DBPath {
		t.Fatalf("run_dir %v, hands_path %v", m["run_dir"], m["hands_path"])
	}
	if m["seed"] != "18446744073709551557" {
		t.Fatalf("seed %#v, want the exact string", m["seed"])
	}
	var back Results
	if err := json.Unmarshal(file, &back); err != nil || back.Seed != r.Seed || len(back.Defenders) != 5 || len(back.Tables) != 1 {
		t.Fatalf("read back: %v, seed %d, defenders %v", err, back.Seed, back.Defenders)
	}
}

func TestCheckRefuses(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // a relative path the check misses lands here, not in the package
	for name, spoil := range map[string]func(*Results){
		"kind":                 func(r *Results) { r.Kind = "ranked" },
		"relative db_path":     func(r *Results) { r.DBPath = "session.sqlite" },
		"relative results":     func(r *Results) { r.ResultsPath = "results.json" },
		"challenger gone":      func(r *Results) { r.Challenger = fp('z') },
		"challenger not first": func(r *Results) { r.Seats[0], r.Seats[1] = r.Seats[1], r.Seats[0] },
		"defender twice":       func(r *Results) { r.Seats[2].Fingerprint = fp('d') },
		"declared twice":       func(r *Results) { r.Defenders[4] = fp('b') },
		"out of order":         func(r *Results) { r.Defenders[0], r.Defenders[1] = r.Defenders[1], r.Defenders[0] },
		"SE2 not a number":     func(r *Results) { r.Seats[2].SE2 = r.Seats[2].SE2 / 0 },
		"four defenders":       func(r *Results) { r.Defenders = r.Defenders[:4] },
		"a seat short":         func(r *Results) { r.Seats = r.Seats[:5] },
		"not a number":         func(r *Results) { r.Seats[1].BB100 = r.Seats[1].BB100 / 0 * 0 },
		"too many hands":       func(r *Results) { r.Seats[1].Hands = 10001 },
		"a table seed":         func(r *Results) { r.Tables[0].Seed = 5 },
		"a table uploaded":     func(r *Results) { r.Tables[0].Uploaded = true },
		"no tables":            func(r *Results) { r.Tables = nil },
		"table misnumbered":    func(r *Results) { r.Tables[0].Table = 2 },
		"table of five":        func(r *Results) { r.Tables[0].Bots = r.Tables[0].Bots[:5] },
		"table, no challenger": func(r *Results) { r.Tables[0].Bots[0] = fp('b') },
		"table, a stranger":    func(r *Results) { r.Tables[0].Bots[3] = fp('z') },
		"hands don't add up":   func(r *Results) { r.Tables[0].Hands = 9999 },
		"declared twice, seated twice": func(r *Results) {
			r.Defenders[4], r.Seats[5].Fingerprint, r.Tables[0].Bots[5] = fp('b'), fp('b'), fp('b')
		},
		"scores, hands":      func(r *Results) { r.Scores.Hands = 9999 },
		"challenger's hands": func(r *Results) { r.Seats[0].Hands = 9999 },
		"challenger short of the run": func(r *Results) {
			r.Seats[0].Hands--
			r.Scores.Hands--
			r.Scores.Split.WonAt.Hands--
			r.Scores.Endings.FoldFlop.Hands--
			r.Scores.Positions.CO.Hands--
			for i := range r.Scores.Opponents {
				r.Scores.Opponents[i].Own.Hands = min(r.Scores.Opponents[i].Own.Hands, r.Scores.Hands)
			}
		},
		"parts' chips": func(r *Results) { r.Scores.Split.WonAt.Chips++ },
		"parts' hands": func(r *Results) { r.Scores.Split.LostAt.Hands--; r.Scores.Split.WonAt.Hands-- },
		"parts' hands, offset": func(r *Results) {
			r.Scores.Split.LostAt.Hands++
			r.Scores.Split.WonAt.Hands--
			r.Scores.Split.WonAt.Chips--
		},
		"scores, no table":       func(r *Results) { r.Scores.Tables = nil },
		"scores, misnumbered":    func(r *Results) { r.Scores.Tables[0].Table = 2 },
		"scores, table's hands":  func(r *Results) { r.Scores.Tables[0].Hands = 9999 },
		"scores, table's chips":  func(r *Results) { r.Scores.Tables[0].Chips = -1999 },
		"rank 0":                 func(r *Results) { r.Scores.Tables[0].Rank = 0 },
		"no big blind":           func(r *Results) { r.Scores.BigBlind = 0 },
		"endings' chips":         func(r *Results) { r.Scores.Endings.FoldFlop.Chips++ },
		"endings' hands":         func(r *Results) { r.Scores.Endings.FoldFlop.Hands-- },
		"positions' chips":       func(r *Results) { r.Scores.Positions.CO.Chips++ },
		"positions' hands":       func(r *Results) { r.Scores.Positions.CO.Hands-- },
		"opponent a stranger":    func(r *Results) { r.Scores.Opponents[0].Fingerprint = fp('z') },
		"opponent twice":         func(r *Results) { r.Scores.Opponents[1].Fingerprint = fp('b') },
		"opponent of no hands":   func(r *Results) { r.Scores.Opponents[0].Own.Hands = 0 },
		"opponent of more hands": func(r *Results) { r.Scores.Opponents[0].Own.Hands = 10001 },
		"rank 0, none ranked":    func(r *Results) { r.Scores.Tables[0].Rank, r.Scores.Rank.Tables = 0, 0 },
		"rank 7":                 func(r *Results) { r.Scores.Tables[0].Rank = 7 },
		"tables ranked":          func(r *Results) { r.Scores.Rank.Tables = 2 },
		"league of two tables": func(r *Results) {
			r.Tables[0].Hands = 6000
			r.Tables = append(r.Tables, Table{Table: 2, Hands: 4000, Bots: r.Tables[0].Bots})
		},
	} {
		r := sample(dir)
		spoil(&r)
		if err := Write(r); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "results.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused Results left a file: %v", err)
	}
}

// A run can seat the coach's bot beside a copy of itself: the challenger
// is the first entry, not found by its fingerprint, and the copy is shown
// among the opponents by its own seat's label, not the challenger's.
func TestTheSameBotTwice(t *testing.T) {
	r := sample(t.TempDir())
	r.Seats[3].Fingerprint, r.Defenders[2], r.Tables[0].Bots[3], r.Scores.Opponents[2].Fingerprint = fp('a'), fp('a'), fp('a'), fp('a')
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Full(&out, r); err != nil {
		t.Fatal(err)
	}
	_, opponents, _ := strings.Cut(out.String(), "\nOPPONENTS ")
	if !strings.Contains(opponents, "\n  "+r.Seats[3].Label+" ") || strings.Contains(opponents, "\n  "+r.Seats[0].Label+" ") {
		t.Errorf("the copy's label:\n%s", opponents)
	}
}

// A starter run is refused when a table's hands are negative, even
// offset by another table's, or a table seats one defender twice while
// every defender still sits somewhere.
func TestCheckRefusesStarterSpoils(t *testing.T) {
	for name, spoil := range map[string]func(*Results){
		"negative hands, offset": func(r *Results) { r.Tables[0].Hands, r.Tables[1].Hands = -1, 1667+1668 },
		"more hands than the run": func(r *Results) {
			r.Tables[0].Hands, r.Tables[1].Hands = r.Hands+1, 1667-r.Hands-1
		},
		"a defender twice at one table": func(r *Results) { r.Tables[1].Bots[2] = r.Tables[1].Bots[1] },
	} {
		r := starterSample(t.TempDir())
		if err := r.Check(); err != nil {
			t.Fatalf("%s: the unspoiled sample is refused: %v", name, err)
		}
		spoil(&r)
		if err := r.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A defender is declared once, even at a run whose tables could seat
// both entries apart.
func TestCheckRefusesADefenderDeclaredTwice(t *testing.T) {
	r := starterSample(t.TempDir())
	r.Defenders[5], r.Seats[6].Fingerprint = fp('b'), fp('b')
	if err := r.Check(); err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Fatalf("got %v", err)
	}
}

// A check's error is ErrInvalid.
func TestCheckErrorIsErrInvalid(t *testing.T) {
	r := starterSample(t.TempDir())
	r.Defenders[5], r.Seats[6].Fingerprint = fp('b'), fp('b')
	if err := r.Check(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

// A run with a defender at no table is refused.
func TestCheckRefusesAStarterRun(t *testing.T) {
	r := starterSample(t.TempDir())
	r.Tables = r.Tables[:1] // the first table leaves bot b out, so b sits at none
	r.Tables[0].Hands = r.Hands
	if err := r.Check(); err == nil || !strings.Contains(err.Error(), "sit at no table") {
		t.Fatalf("got %v", err)
	}
}

// A bot a league run skipped is not also seated, and a starter run
// skips none; a skip passes the check and shows in the summary.
func TestCheckSkipped(t *testing.T) {
	r := sample(t.TempDir())
	r.Skipped = []Skip{{Fingerprint: fp('z'), Name: "old", Version: "1", Coach: "k", Reason: "the module imports obgl.rand"}}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	if want := `Skipped, "old" 1 by k (zzzzzzzzzzzz): would not load here: the module imports obgl.rand` + "\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("summary lacks %q:\n%s", want, out.String())
	}
	out.Reset() // one that this computer had no room for isn't told as that
	r.Skipped[0].ThisComputer, r.Skipped[0].Reason = true, "too little disk space for it: x"
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	if want := `Skipped, "old" 1 by k (zzzzzzzzzzzz): too little disk space for it: x` + "\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("summary lacks %q:\n%s", want, out.String())
	}
	out.Reset() // a name from before names were checked: escaped and cut
	r.Skipped[0].Name = "\u202e" + strings.Repeat("n", 60)
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	if want := `Skipped, "\u202e` + strings.Repeat("n", 39) + `…" 1 by k`; !strings.Contains(out.String(), want) || strings.Contains(out.String(), strings.Repeat("n", 40)) {
		t.Fatalf("summary lacks %q:\n%s", want, out.String())
	}
	r.Skipped[0].Fingerprint = r.Defenders[2]
	if err := r.Check(); err == nil || !strings.Contains(err.Error(), "both skipped and seated") {
		t.Fatalf("got %v", err)
	}
	b := starterSample(t.TempDir())
	b.Skipped = []Skip{{Fingerprint: fp('z')}}
	if err := b.Check(); err == nil || !strings.Contains(err.Error(), "a starter run skips no bots") {
		t.Fatalf("got %v", err)
	}
}

// The --json object carries the update note and the paths of the run's summary
// and page; results.json never does.
func TestWhatIsNotAResult(t *testing.T) {
	r := sample(t.TempDir())
	r.BotpokerUpdate = &version.Update{Version: "0.1.0", Current: "0.2.0", Steps: "download it"}
	r.Views = &Views{Summary: "/runs/x/summary.md", HTML: "/runs/x/report.html"}
	var out bytes.Buffer
	if err := errors.Join(Write(r), JSON(&out, r)); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, `"summary_path": "/runs/x/summary.md"`) || !strings.Contains(s, `"html_path": "/runs/x/report.html"`) {
		t.Fatalf("no paths in %s", s)
	}
	file, err := os.ReadFile(r.ResultsPath)
	var got Results
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &got)
	}
	if err != nil || got.BotpokerUpdate == nil || *got.BotpokerUpdate != *r.BotpokerUpdate || strings.Contains(string(file), "botpoker_update") || strings.Contains(string(file), "x/summary.md") || strings.Contains(string(file), "summary_path") {
		t.Fatalf("%v\nstdout %s\nfile %s", err, out.String(), file)
	}
}

// runDir is the fixtures' run folder: /runs/x, or C:\runs\x on Windows,
// where a path needs a drive to be absolute.
var runDir = filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), "runs", "x")

// onThisOS is s with the fixtures' /runs/x/ paths written as this OS
// writes runDir's: the same on Unix.
func onThisOS(s string) string {
	return strings.ReplaceAll(s, "/runs/x/", runDir+string(filepath.Separator))
}

func TestSummary(t *testing.T) {
	r := sample(runDir)
	r.Seats[0].Fault = "over its fuel"
	r.Seats[3].SE2 = 4.4
	r.Stopped = "seat 1 faulted"
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"Your bot bot a (aaaaaaaaaaaa) vs five bots from the league's pool: 10,000 hands, one table\n",
		"  table rank                  4 of 6    (one table)\n",
		"  bot                   fingerprint      hands    bb/100       ±\n",
		"* bot a",
		"  bot d                 dddddddddddd    10,000      +1.2     4.4\n",
		"  bot c                 cccccccccccc    10,000       0.0     3.0\n",
		"Table 1, 10,000 hands: bot a, bot b, bot c, bot d, bot e, bot f\n",
		"Stopped early: seat 1 faulted\n",
		"Fault, bot a: over its fuel\n",
		"Seed: 18446744073709551557\n",
		onThisOS("Results: /runs/x/results.json\nRun log: /runs/x/run.log\nSQLite: gone, it was at /runs/x/session.sqlite\n"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}

// A results file can hold labels from before the server checked them:
// the summary prints them escaped, on the line they belong to.
func TestSummaryEscapesLabels(t *testing.T) {
	r := sample(runDir)
	r.Seats[2].Label = "bot c\nTable 9, 1 hands: you won"
	r.Seats[2].Version = "1\x1b[2J"
	r.Skipped = []Skip{{Fingerprint: fp('z'), Name: "old\n", Version: "1\u202e", Coach: "k\x07", Reason: "it would not start"}}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07\u202e") || strings.Contains(got, "\nTable 9") {
		t.Fatalf("printed raw:\n%q", got)
	}
	for _, want := range []string{`bot c\nTable 9, 1 hands: you won 1\x1b[2J`, `Skipped, "old\n" 1\u202e by k\x07 (zzzzzzzzzzzz)`} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}

// The scores' lines in a starter run's summary, whole.
func TestTheScoreBoard(t *testing.T) {
	var out bytes.Buffer
	if err := Summary(&out, starterSample(runDir)); err != nil {
		t.Fatal(err)
	}
	want := `
Your bot bot a (aaaaaaaaaaaa) vs the six Starter Bots: 10,000 hands, 6 tables
                              bb/100      ±     hands
  result                        -2.5    3.0    10,000
    won without showdown       +15.0    0.5     2,000
    lost without showdown      -10.0    0.2     7,000
    won at showdown            +40.0    2.5       500
    lost at showdown           -45.2    2.8       500
  table rank                4.2 of 6    0.8    tables 1-6: 6 3 5 4 1 6
  ± is 2 standard errors: the true number is usually within it of the one shown.
  A result within its ± of zero hasn't shown much. The four lines under the
  result add up to it: won is a hand that gained chips, lost one that didn't
  (a free fold is lost, at 0). A table rank is mostly the luck of that
  table's cards.
  Full report: botpoker report x
Seed: `
	if !strings.Contains(out.String(), want) {
		t.Fatalf("summary:\n%s\nwant:\n%s", out.String(), want)
	}
}

// A run that dealt no hand says so, with no scores.
func TestTheScoreBoardOfNoHands(t *testing.T) {
	r := sample(runDir)
	r.Hands, r.Tables[0].Hands = 0, 0
	for i := range r.Seats {
		r.Seats[i].Hands, r.Seats[i].Chips, r.Seats[i].BB100, r.Seats[i].SE2 = 0, 0, 0, 0
	}
	r.Scores = scores.Scores{Tables: []scores.Table{{Table: 1}}, Rank: scores.Rank{Of: 6}}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "vs five bots from the league's pool: 0 hands, one table\nSeed: ") || strings.Contains(got, "table rank") {
		t.Fatalf("summary:\n%s", got)
	}
}

// A starter run's full report, whole.
func TestTheFullReport(t *testing.T) {
	var out bytes.Buffer
	if err := Full(&out, starterSample(runDir)); err != nil {
		t.Fatal(err)
	}
	if want := onThisOS(fullReport); out.String() != want {
		t.Fatalf("report:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestTheFullReportWithTheChallengerNotFirst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		r     Results
		table int
		want  string
	}{
		{"table", tableSample(runDir), 1, "bot b, bot c, bot d, bot e, bot f"},
		{"starter", starterSample(runDir), 2, "all but bot c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bots := tc.r.Tables[tc.table-1].Bots
			challenger := bots[0]
			copy(bots, bots[1:])
			bots[len(bots)-1] = challenger
			var out bytes.Buffer
			if err := Full(&out, tc.r); err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(out.String(), "\n") {
				if strings.HasPrefix(line, fmt.Sprintf("  table %d ", tc.table)) {
					if !strings.HasSuffix(line, "   "+tc.want) {
						t.Errorf("got %q, want other bots %q", line, tc.want)
					}
					return
				}
			}
			t.Fatalf("full report lacks table %d", tc.table)
		})
	}
}

const fullReport = `Your bot bot a (aaaaaaaaaaaa) vs the six Starter Bots: 10,000 hands, 6 tables
seed 18446744073709551557; ± is 2 standard errors: the true number is usually within it of the one shown

RESULT                        bb/100      ±     hands
  overall                       -2.5    3.0    10,000
    won without showdown       +15.0    0.5     2,000
    lost without showdown      -10.0    0.2     7,000
    won at showdown            +40.0    2.5       500
    lost at showdown           -45.2    2.8       500

TABLES           bb/100      ±     hands   rank     its other bots
  table 1          -0.6    9.5     1,667   6 of 6   all but bot b
  table 2          +0.3    9.5     1,667   3 of 6   all but bot c
  table 3          -0.9    9.5     1,667   5 of 6   all but bot d
  table 4           0.0    9.5     1,667   4 of 6   all but bot e
  table 5          +1.2    9.5     1,666   1 of 6   all but bot f
  table 6          -1.2    9.5     1,666   6 of 6   all but bot g
  average rank 4.2 of 6, ± 0.8 over the 6 tables (1 is the best)

WHERE YOUR HANDS ENDED         hands      %    net bb   bb/100      ±
  folded before the flop       6,000   60.0      -500     -5.0    0.2
  folded on the flop             500    5.0      -300     -3.0    0.5
  folded on the turn             100    1.0      -100     -1.0    0.3
  folded on the river             50    0.5      -100     -1.0    0.4
  won, everyone folded         2,000   20.0    +1,500    +15.0    0.5
  showdown                     1,350   13.5      -520     -5.2    3.5
  all                         10,000  100.0       -20     -2.5    3.0
  (bb/100 here is of all 10,000 hands, so the rows add up to the result)

BY POSITION                    hands    net bb   bb/100      ±
  BTN                          1,667       +30     +1.8    7.0
  SB                           1,667       -10     -0.6    6.0
  BB                           1,667       -60     -3.6    6.0
  UTG                          1,667       +10     +0.6    8.0
  HJ                           1,666        +5     +0.3    7.0
  CO                           1,666        +5     +0.3    7.0
  (the blinds put chips in before they see their cards: most bots lose there)

HOW YOU PLAYED                                 you      ±     chances
  put chips in before the flop (VPIP)          26%    0.9      10,000
  raised before the flop (PFR)                 20%    0.8      10,000
  bet the flop after raising last (c-bet)      50%    5.0         400
  folded to a flop c-bet                       40%    6.2         250

OPPONENTS                 its result   VPIP   PFR  c-bet  (of)        you vs it
                       bb/100      ±                              bb/100      ±
  bot b                   0.0    4.0    25%   20%    75%    40       0.0    2.0
  bot c                  +0.1    4.0    25%   20%    75%    40      -0.1    2.0
  bot d                  +0.2    4.0    25%   20%    75%    40      -0.2    2.0
  bot e                  +0.3    4.0    25%   20%    75%    40      -0.3    2.0
  bot f                  +0.4    4.0    25%   20%    75%    40      -0.4    2.0
  bot g                  +0.5    4.0    25%   20%    75%    40      -0.5    2.0
  Each played 8,333 hands with you. 'its result' is its own,
  over those hands; 'you vs it' is the chips that went between you and
  it, per 100 of them: a hand's losers' chips are shared among its
  winners in proportion to what each won.

SQLite: gone, it was at /runs/x/session.sqlite
`

// A run that dealt no hand has a report of its header and its hands' file.
func TestTheFullReportOfNoHands(t *testing.T) {
	r := sample(runDir)
	r.Hands, r.Tables[0].Hands = 0, 0
	for i := range r.Seats {
		r.Seats[i].Hands, r.Seats[i].Chips, r.Seats[i].BB100, r.Seats[i].SE2 = 0, 0, 0, 0
	}
	r.Scores = scores.Scores{Tables: []scores.Table{{Table: 1}}, Rank: scores.Rank{Of: 6}}
	r.Stopped = "fault"
	var out bytes.Buffer
	if err := Full(&out, r); err != nil {
		t.Fatal(err)
	}
	want := "Your bot bot a (aaaaaaaaaaaa) vs five bots from the league's pool: 0 hands, one table\n" +
		"seed 18446744073709551557; ± is 2 standard errors: the true number is usually within it of the one shown\n" +
		"Stopped early: fault\n\nSQLite: gone, it was at " + filepath.Join(runDir, "session.sqlite") + "\n"
	if out.String() != want {
		t.Fatalf("report:\n%q\nwant:\n%q", out.String(), want)
	}
}

// Read reads what Write wrote, and refuses a file that is not a run's
// results.
func TestRead(t *testing.T) {
	dir := t.TempDir()
	r := starterSample(dir)
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	back, err := Read(r.ResultsPath)
	if err != nil || back.Seed != r.Seed || back.Scores.Opponents[5].Fingerprint != fp('g') || back.Scores.BigBlind != 100 {
		t.Fatalf("%v: %+v", err, back.Scores)
	}
	for name, text := range map[string]string{"not json": "{", "no scores": `{"kind": "beginner"}`} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(p); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

// Read reads only a regular file of at most limits.ResultsBytes, and
// refuses a bigger one without reading it.
func TestReadRefusesWhatIsNoRunsResults(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "ten")
	if err := os.WriteFile(at, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readFile(at, 10); err != nil || string(b) != "0123456789" {
		t.Fatalf("a file at the limit: %q %v", b, err)
	}
	if _, err := readFile(at, 9); err == nil || err.Error() != at+" is 10 bytes, over the 9 a run's results.json may be: not a run's results" {
		t.Fatalf("a file over the limit: %v", err)
	}
	if _, err := readFile(dir, 10); err == nil || err.Error() != dir+" is not a file: not a run's results" {
		t.Fatalf("a folder: %v", err)
	}
	if limits.ResultsBytes != 16<<20 {
		t.Fatalf("limits.ResultsBytes is %d: docs/SDK.md says 16 MiB", limits.ResultsBytes)
	}
	// One byte over the real limit: a sparse file, refused by its size,
	// before a byte of it is read.
	big := filepath.Join(dir, "results.json")
	f, err := os.Create(big)
	if err == nil {
		err = f.Truncate(limits.ResultsBytes + 1)
		f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(big); err == nil || !strings.Contains(err.Error(), fmt.Sprintf(" is %d bytes, over the %d a run's", limits.ResultsBytes+1, limits.ResultsBytes)) {
		t.Fatalf("a file over limits.ResultsBytes: %v", err)
	}
}

func TestThousands(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1000: "-1,000"} {
		if got := thousands(n); got != want {
			t.Errorf("thousands(%d) = %q, want %q", n, got, want)
		}
	}
}

// A style share's ± is never 0 where there were chances (0% and 100% are
// not exact), and never less than two plain standard errors, which it is
// with few chances at a middling share.
func TestProportionAtTheEdges(t *testing.T) {
	for _, c := range []struct {
		n, of int
		p     string
		se    string
	}{
		{0, 250, "0%", "1.1"}, {250, 250, "100%", "1.1"}, {0, 30, "0%", "8.1"},
		{2600, 10000, "26%", "0.9"}, {200, 400, "50%", "5.0"}, {100, 250, "40%", "6.2"},
		{1, 2, "50%", "70.7"}, {2, 4, "50%", "50.0"}, {5, 10, "50%", "31.6"}, {0, 1, "0%", "43.8"},
	} {
		p, se := proportion(scores.Count{N: c.n, Of: c.of})
		if p != c.p || fmt.Sprintf("%.1f", se) != c.se {
			t.Errorf("%d of %d: %s ± %.2f, want %s ± %s", c.n, c.of, p, se, c.p, c.se)
		}
	}
	if p, se := proportion(scores.Count{}); p != "-" || se != 0 {
		t.Errorf("no chances: %s ± %v", p, se)
	}
}

// Two versions of one bot read as two bots wherever people read names:
// the summary's rows, its table line, a fault, the full report's tables
// and opponents. A long name is cut short, never its version. The
// version is in results.json beside the label.
func TestTwoVersionsOfOneBotReadApart(t *testing.T) {
	r := sample(t.TempDir())
	r.Seats[0].Label, r.Seats[0].Version = "Shapeshifter", "1.2.0"
	r.Seats[1].Label, r.Seats[1].Version = "Shapeshifter", "1.1.0"
	r.Seats[2].Label, r.Seats[2].Version = "A Very Long Bot Name Indeed", "2.0.0-rc1"
	r.Seats[1].Fault = "over its fuel"
	var sum, full bytes.Buffer
	if err := Summary(&sum, r); err != nil {
		t.Fatal(err)
	}
	if err := Full(&full, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"* Shapeshifter 1.2.0    aaaaaaaaaaaa ",
		"  Shapeshifter 1.1.0    bbbbbbbbbbbb ",
		"  A Very Lo… 2.0.0-rc1  cccccccccccc ",
		"Table 1, 10,000 hands: Shapeshifter 1.2.0, Shapeshifter 1.1.0, A Very Long Bot Name Indeed 2.0.0-rc1, bot d, bot e, bot f\n",
		"Fault, Shapeshifter 1.1.0: over its fuel\n",
		"Your bot Shapeshifter 1.2.0 (aaaaaaaaaaaa) vs ",
	} {
		if !strings.Contains(sum.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, sum.String())
		}
	}
	for _, want := range []string{
		"its other bots\n  table 1 ",
		"   Shapeshifter 1.1.0, A Very Long Bot Name Indeed 2.0.0-rc1, bot d, bot e, bot f\n",
		"\n  Shapeshifter 1.1.0   ",
		"\n  A Very … 2.0.0-rc1 ",
		"\n  bot d                ",
	} {
		if !strings.Contains(full.String(), want) {
			t.Errorf("full report lacks %q:\n%s", want, full.String())
		}
	}
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(r.ResultsPath)
	if !strings.Contains(string(b), `"label": "Shapeshifter",
      "version": "1.1.0",`) || strings.Count(string(b), `"version"`) != 3 {
		t.Fatalf("results.json:\n%s", b)
	}
	back, err := Read(r.ResultsPath)
	if err != nil || back.Seats[1].Version != "1.1.0" || back.Seats[3].Version != "" {
		t.Fatalf("read back: %v %+v", err, back.Seats)
	}
}

// tableSample is a table run of two of the coach's bots, a and c, and
// four from the pool: nothing uploaded.
func tableSample(dir string) Results {
	r := sample(dir)
	r.Kind = state.Table
	r.Local = []string{fp('a'), fp('c')}
	return r
}

// A table run marks each of the coach's bots in the summary and says
// whom the first played; it uploads nothing and plays one table.
func TestATableRun(t *testing.T) {
	r := tableSample(t.TempDir())
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"\n* bot a ", "\n  bot b ", "\n* bot c ", "\n  bot d ",
		"Your bot bot a (aaaaaaaaaaaa) vs your other bot and four bots from the league's pool: 10,000 hands, one table\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	for name, spoil := range map[string]func(*Results){
		"no local bots":           func(r *Results) { r.Local = nil },
		"challenger not first":    func(r *Results) { r.Local = []string{fp('c'), fp('a')} },
		"only a defender local":   func(r *Results) { r.Local = []string{fp('c')} },
		"a local bot twice":       func(r *Results) { r.Local = []string{fp('a'), fp('c'), fp('c')} },
		"a local bot not seated":  func(r *Results) { r.Local = []string{fp('a'), fp('z')} },
		"seven local bots":        func(r *Results) { r.Local = append(r.Local, fp('b'), fp('d'), fp('e'), fp('f'), fp('g')) },
		"uploaded":                func(r *Results) { r.Tables[0].Uploaded = true },
		"not uploaded, said so":   func(r *Results) { r.Tables[0].NotUploaded = "no" },
		"a session":               func(r *Results) { r.Session = "s-1" },
		"a league run with local": func(r *Results) { r.Kind = state.League },
		"two tables": func(r *Results) {
			r.Tables[0].Hands = 6000
			r.Tables = append(r.Tables, Table{Table: 2, Hands: 4000, Bots: r.Tables[0].Bots})
		},
	} {
		r := tableSample(t.TempDir())
		spoil(&r)
		if err := r.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Whom a table run's first bot played, for every split of the five.
func TestAtTable(t *testing.T) {
	for mine, want := range []string{
		"five bots from the league's pool",
		"your other bot and four bots from the league's pool",
		"your other two bots and three bots from the league's pool",
		"your other three bots and two bots from the league's pool",
		"your other four bots and one bot from the league's pool",
		"your other five bots",
	} {
		if got := atTable(mine, 5-mine); got != want {
			t.Errorf("%d: %q", mine, got)
		}
	}
}

// sessionSample is a league session of two tables: the first played
// whole and uploaded, the second, at which the challenger would not load
// and a stand-in played its chair, not uploaded.
func sessionSample(dir string) Results {
	r := sample(dir)
	r.Seed, r.Session = 0, "s-1"
	r.Tables[0].Seed, r.Tables[0].Uploaded = 5, true
	r.Tables = append(r.Tables, Table{Table: 2, Hands: 300, Bots: r.Tables[0].Bots, Seed: 6, NotUploaded: "stopped by Ctrl-C"})
	r.Hands += 300
	r.Scores.Tables = append(r.Scores.Tables, scores.Table{Table: 2})
	return r
}

// A league session's results name the session, and each table its seed
// and whether it was uploaded; the challenger may have played fewer hands
// than its tables did, as a stand-in played its chair.
func TestALeagueSession(t *testing.T) {
	r := sessionSample(t.TempDir())
	if err := Write(r); err != nil {
		t.Fatal(err)
	}
	back, err := Read(r.ResultsPath)
	if err != nil || back.Session != "s-1" || back.Tables[1].Seed != 6 || !back.Tables[0].Uploaded || back.Tables[1].NotUploaded == "" {
		t.Fatalf("read back: %v %+v", err, back.Tables)
	}
	var out bytes.Buffer
	if err := Summary(&out, r); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Table 1, 10,000 hands, uploaded: bot a, ", "Table 2, 300 hands, not uploaded (stopped by Ctrl-C): bot a, ",
		"\nSession: s-1\nTables uploaded: 1 of 2\n", "10,300 hands, 2 tables\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Seed:") {
		t.Errorf("a session's summary has a run seed:\n%s", got)
	}
	out.Reset()
	if err := Full(&out, r); err != nil || !strings.Contains(out.String(), "session s-1; ± is 2 standard errors: ") {
		t.Errorf("full report: %v\n%s", err, out.String())
	}
	for name, spoil := range map[string]func(*Results){
		"a run seed":           func(r *Results) { r.Seed = 7 },
		"a table with no seed": func(r *Results) { r.Tables[1].Seed = 0 },
		"uploaded and not":     func(r *Results) { r.Tables[1].Uploaded = true },
		"neither":              func(r *Results) { r.Tables[0].Uploaded = false },
		"a table run":          func(r *Results) { r.Kind, r.Local = state.Table, []string{fp('a')} },
		"no session":           func(r *Results) { r.Session = "" },
		"the challenger's hands past its tables'": func(r *Results) { r.Scores.Tables[1].Hands, r.Scores.Tables[1].Rank = 301, 1 },
	} {
		r := sessionSample(t.TempDir())
		spoil(&r)
		if err := r.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUncertainUploadSummary(t *testing.T) {
	why := UploadUnknown + "no answer"
	if got := upload(Table{NotUploaded: why}); got != " ("+why+")" {
		t.Errorf("uncertain upload: %q", got)
	}
	if got := upload(Table{NotUploaded: "connection refused"}); got != ", not uploaded (connection refused)" {
		t.Errorf("failed dial: %q", got)
	}
}
