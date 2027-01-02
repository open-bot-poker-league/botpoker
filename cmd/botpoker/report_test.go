package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// A league run ends with its files; botpoker report writes those that show it
// again and prints the full report, by the run's name or its folder's path, and
// --json is the run's results.json and where they are.
func TestReport(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueSetup(t)
	s.hands = 20
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	files := regexp.MustCompile(`(?m)^Summary \(for agents, ~\d+k tokens\): (.*)\nSQLite \(for scripts, [0-9.]+ [kM]B\): (.*)\nDrillable HTML \(for humans, [0-9.]+ [kM]B\): (.*)\n`)
	m := files.FindStringSubmatch(out)
	if m == nil || strings.Contains(out, "Full report:") || !strings.Contains(out, "\nToo few hands to tell where folding would have been better: ") {
		t.Fatalf("the run's text ends without its files:\n%s", out)
	}
	dir := filepath.Dir(m[1])
	name := filepath.Base(dir)
	if m[1] != filepath.Join(home, "runs", name, "summary.md") || m[2] != filepath.Join(dir, "session.sqlite") || m[3] != filepath.Join(dir, "report.html") {
		t.Fatalf("files %q", m[1:])
	}
	views := func() string {
		summary, err := os.ReadFile(m[1])
		page, perr := os.ReadFile(m[3])
		if err := errors.Join(err, perr); err != nil {
			t.Fatal(err)
		}
		return string(summary) + string(page)
	}
	first := views()
	if figures := regexp.MustCompile(`(?s)id="run">(.*?)</script>`).FindStringSubmatch(first); figures == nil {
		t.Error("the page has no figures")
	} else {
		var run struct{ Hands, Tables, Opponents []any }
		if err := json.Unmarshal([]byte(figures[1]), &run); err != nil || len(run.Hands) != 60 || len(run.Tables) != 3 || len(run.Opponents) == 0 {
			t.Errorf("the page has %d hands, %d tables, %d opponents; %v", len(run.Hands), len(run.Tables), len(run.Opponents), err)
		}
	}
	for _, run := range []string{name, dir} {
		if err := errors.Join(os.Remove(m[1]), os.Remove(m[3])); err != nil {
			t.Fatal(err)
		}
		code, out, errw := env.botpoker("report", run)
		if code != exitOK || errw != "" {
			t.Fatalf("report %s: exit %d: %s", run, code, errw)
		}
		for _, want := range []string{"Your bot mine 1.0.0 (", " 1.0.0, perch", "\nRESULT ", "\nTABLES ", "  table 1 ", "  table 3 ", "session " + s.issuedSession(t).ID + "; ", "\nWHERE YOUR HANDS ENDED ", "\nBY POSITION ",
			"\nHOW YOU PLAYED ", "\nOPPONENTS ", "\n" + m[0]} {
			if !strings.Contains(out, want) {
				t.Errorf("report %s lacks %q:\n%s", run, want, out)
			}
		}
		if views() != first {
			t.Errorf("report %s: the summary or the page isn't as it was", run)
		}
	}
	code, out, errw = env.botpoker("report", "--json", name, "--server", "not a URL")
	var got, want map[string]any
	file, _ := os.ReadFile(filepath.Join(dir, "results.json"))
	if err := errors.Join(json.Unmarshal([]byte(out), &got), json.Unmarshal(file, &want)); err != nil {
		t.Fatal(err)
	}
	want["summary_path"], want["html_path"] = m[1], m[3]
	if code != exitOK || !reflect.DeepEqual(got, want) {
		t.Fatalf("report --json: exit %d, %s; not results.json:\n%s", code, errw, out)
	}
}

func TestReportRefuses(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := testEnv{state.HomeEnv: home}
	bad := filepath.Join(home, "runs", "bad")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "results.json"), []byte(`{"kind": "beginner", "scores": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		{nil, exitUsage, "name the run"},
		{[]string{"--json"}, exitUsage, "name the run"},
		{[]string{"a", "b"}, exitUsage, "no run a"},
		{[]string{"bad", "--json", "bad"}, exitLocal, "results that do not add up"},
		{[]string{"--html", "a"}, exitUsage, "flag provided but not defined"},
		{[]string{"--", "a", "--html"}, exitUsage, "no run a"}, // no flag after "--"
		{[]string{"nosuch"}, exitUsage, "no run nosuch"},
		{[]string{filepath.Join(home, "nosuch")}, exitUsage, "no run " + filepath.Join(home, "nosuch")},
		{[]string{"bad"}, exitLocal, "results that do not add up"},
	} {
		code, out, errw := env.botpoker(append([]string{"report"}, c.args...)...)
		if code != c.code || out != "" || !strings.Contains(errw, c.says) {
			t.Errorf("report %q: exit %d, %q, %q; want %d, %q", c.args, code, out, errw, c.code, c.says)
		}
	}
	if code, out, _ := env.botpoker("report", "-h"); code != exitOK || !strings.HasPrefix(out, "usage: botpoker report") {
		t.Errorf("report -h: exit %d, %q", code, out)
	}
}

// Several runs make one report in a folder of its own, wherever theirs are, and
// change nothing of theirs.
func TestReportOverSeveralRuns(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.hands = 20
	runs := filepath.Join(home, "runs")
	var names []string
	for range 2 {
		if code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data); code != exitOK {
			t.Fatalf("exit %d: %s", code, errw)
		}
		for _, d := range glob(t, filepath.Join(runs, "*")) {
			if n := filepath.Base(d); !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	if len(names) != 2 {
		t.Fatalf("runs %q", names)
	}
	moved := filepath.Join(must(filepath.EvalSymlinks(t.TempDir())), "moved")
	if err := os.Rename(filepath.Join(runs, names[1]), moved); err != nil {
		t.Fatal(err)
	}
	contents := func() (all string) {
		for _, f := range append(glob(t, filepath.Join(runs, names[0], "*")), glob(t, filepath.Join(moved, "*"))...) {
			if strings.HasSuffix(f, "-shm") || strings.HasSuffix(f, "-wal") { // SQLite's own, there from when the database is read
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			all += f + string(b)
		}
		return all
	}
	before := contents()

	code, out, errw := env.botpoker("report", names[0], moved)
	m := regexp.MustCompile(`(?m)^Summary \(for agents, ~\d+k tokens\): (.*)\nDrillable HTML \(for humans, [0-9.]+ [kM]B\): (.*)\n\z`).FindStringSubmatch(out)
	if code != exitOK || errw != "" || m == nil || !strings.HasPrefix(out, "mine over 2 runs\n") || !strings.Contains(out, " over 120 hands, first at ") || !strings.Contains(out, "\n   2. moved: ") {
		t.Fatalf("exit %d: %s%s", code, out, errw)
	}
	dir := filepath.Dir(m[1])
	if filepath.Dir(dir) != runs || !strings.HasSuffix(dir, "-report") || m[2] != filepath.Join(dir, "report.html") {
		t.Errorf("files %q", m[1:])
	}
	if summary := must(readText(m[1])); !strings.Contains(summary, "`"+filepath.Join(moved, "session.sqlite")+"`: run 2, tables 1, 2 and 3\n") || strings.Contains(summary, "only in the result") {
		t.Errorf("summary\n%s", summary)
	}

	code, out, errw = env.botpoker("report", moved, "--json", names[0])
	var got struct {
		Runs   []struct{ Name string }
		Result struct{ Hands int }
		HTML   string `json:"html_path"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || errw != "" || len(got.Runs) != 2 || got.Runs[1].Name != "moved" || got.Result.Hands != 120 || got.HTML == m[2] || got.HTML == "" {
		t.Errorf("--json: exit %d, %v, %s%s", code, err, out, errw)
	}
	if contents() != before {
		t.Error("a run's own files changed")
	}

	// One run named twice is that run's own report.
	code, out, errw = env.botpoker("report", moved, moved)
	if code != exitOK || errw != "botpoker report: moved was named more than once, and counts once.\n" || !strings.Contains(out, "\nSQLite (for scripts, ") || !strings.Contains(out, ": "+filepath.Join(moved, "session.sqlite")+"\n") {
		t.Errorf("twice: exit %d: %s%s", code, out, errw)
	}

	results := filepath.Join(moved, "results.json")
	text := must(readText(results))
	fp := must(report.Read(results)).Challenger
	if err := os.WriteFile(results, []byte(strings.ReplaceAll(text, fp, strings.Repeat("ab", len(fp)/2))), 0o600); err != nil {
		t.Fatal(err)
	}
	had := len(glob(t, filepath.Join(runs, "*")))
	code, out, errw = env.botpoker("report", moved, names[0])
	if code != exitUsage || out != "" || !strings.Contains(errw, "not all of the same version of your bot") || !strings.Contains(errw, ": moved\n") || len(glob(t, filepath.Join(runs, "*"))) != had {
		t.Errorf("two versions: exit %d: %s%s", code, out, errw)
	}
}

// Two starter runs of one seed, one of them cut by Ctrl-C: at each table the
// shorter's hands are the first of the longer's, and only the longer counts.
func TestReportOverACutRunOfTheSameSeed(t *testing.T) {
	canPressCtrlC(t)
	if testtier.Apart(t) {
		return
	}
	_, home, env := starterOf(t, must(smallBot()), 6)
	db := func(run string) string { return filepath.Join(home, "runs", run, "session.sqlite") }
	code, out, errw := env.botpoker("starter", must(smallBot()), "--hands", "120", "--seed", "8", "--json")
	var whole, cut report.Results
	if err := json.Unmarshal([]byte(out), &whole); err != nil || code != exitOK {
		t.Fatalf("exit %d, %v: %s", code, err, errw)
	}
	first := filepath.Base(filepath.Dir(whole.ResultsPath))

	stopped := make(chan struct{})
	go func() { // Ctrl-C once a table is past the whole run's
		defer close(stopped)
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			for _, d := range glob(t, filepath.Join(home, "runs", "*")) {
				if name := filepath.Base(d); name != first && longest(db(name)) > 20 {
					pressCtrlC()
					return
				}
			}
		}
	}()
	code, out, errw = env.botpoker("starter", must(smallBot()), "--hands", "60000000", "--seed", "8", "--json")
	<-stopped
	if err := json.Unmarshal([]byte(out), &cut); err != nil || code != exitInterrupted || cut.Stopped == "" {
		t.Fatalf("exit %d, %v: %s", code, err, errw)
	}
	second := filepath.Base(filepath.Dir(cut.ResultsPath))

	want := 0
	hands := func(run string, table, most int) (rows []string) {
		c := must(sql.Open("sqlite", "file:"+db(run)+"?mode=ro"))
		defer c.Close()
		r := must(c.Query("SELECT hand||' '||chair||' '||cards||' '||net FROM seats WHERE table_no=? AND hand<=? ORDER BY hand, chair", table, most))
		defer r.Close()
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, s)
		}
		return rows
	}
	longer, shorter := 0, 0
	for i, a := range whole.Tables {
		b := cut.Tables[i]
		want += max(a.Hands, b.Hands)
		if b.Hands > a.Hands {
			longer++
		} else if b.Hands < a.Hands {
			shorter++
		}
		most := min(a.Hands, b.Hands)
		if x, y := hands(first, i+1, most), hands(second, i+1, most); !slices.Equal(x, y) || len(x) != 6*most {
			t.Errorf("table %d: the first %d hands differ", i+1, most)
		}
	}
	if longer == 0 {
		t.Fatalf("the cut run is at no table the longer: %+v", cut.Tables)
	}
	code, out, errw = env.botpoker("report", first, second, "--json")
	var got struct{ Result struct{ Hands int } }
	if shorter == 0 { // the whole run counts nowhere, and it is the cut run's own report
		got.Result.Hands = must(report.Read(cut.ResultsPath)).Hands
	} else if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if said := out + errw; code != exitOK || got.Result.Hands != want || !strings.Contains(said, "which played more of them.") || strings.Contains(said, "every ±") {
		t.Errorf("exit %d, %d hands, not %d:\n%s%s", code, got.Result.Hands, want, out, errw)
	}
}

// longest is the most hands that a table of the session.sqlite at path has.
func longest(path string) (n int) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return 0
	}
	defer db.Close()
	db.QueryRow("SELECT coalesce(max(hand), 0) FROM hands").Scan(&n)
	return n
}

// A run cancelled before its first hand (Ctrl-C as the bots load) leaves a
// session.sqlite with no hands: its results pass the
// check, say cancelled and exit 130, and report shows them.
func TestACancelledRunBeforeItsFirstHand(t *testing.T) {
	t.Parallel()
	six := play.Seat{Label: "six", Fingerprint: strings.Repeat("a", 64), WasmPath: bots(t)["six"]}
	table := []play.Seat{six}
	for i := range 5 {
		table = append(table, play.Seat{Label: "fish", Fingerprint: strings.Repeat(string(rune('b'+i)), 64), WasmPath: six.WasmPath})
	}
	dir := t.TempDir()
	run := state.RunDir{Dir: dir, DB: filepath.Join(dir, "session.sqlite"), Results: filepath.Join(dir, "results.json"), Log: filepath.Join(dir, "run.log")}
	wasm, err := os.ReadFile(six.WasmPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Compile(t.Context(), wasm); err != nil { // kept: a Ctrl-C while a bot compiles ends the run with an error instead
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := playRun(ctx, run, [][]play.Seat{table}, play.Options{Hands: 10, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	r := results(res, run, "", six.WasmPath, "", time.Now())
	if err := readScores(&r); err != nil {
		t.Fatal(err)
	}
	if r.Hands != 0 || r.Stopped != "cancelled" || r.Scores.BigBlind == 0 || runExit(res) != exitInterrupted {
		t.Fatalf("hands %d, stopped %q, big blind %d, exit %d", r.Hands, r.Stopped, r.Scores.BigBlind, runExit(res))
	}
	var out bytes.Buffer
	if err := finishRun(&out, &out, false, &r); err != nil {
		t.Fatal(err)
	}
	env := testEnv{state.HomeEnv: t.TempDir()}
	if code, out, errw := env.botpoker("report", dir); code != exitOK || !strings.Contains(out, "Stopped early: cancelled\n") {
		t.Fatalf("report: exit %d, %s%s", code, out, errw)
	}
}

// report on a run an older botpoker wrote says so.
func TestReportOnAnOlderRun(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	s.tables, s.hands = 1, 12
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "scores")
	b, _ := json.Marshal(m)
	dir := filepath.Join(t.TempDir(), "old")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "results.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := report.Read(filepath.Join(dir, "results.json")); !errors.Is(err, report.ErrOlder) {
		t.Fatalf("read: %v", err)
	}
	code, out, errw = env.botpoker("report", dir)
	if code != exitLocal || out != "" || !strings.Contains(errw, "older botpoker") {
		t.Fatalf("exit %d, %q, %q", code, out, errw)
	}
}

// From a folder that was come to by a symlink, "../run" is the run beside the
// folder itself, not the one beside the symlink. Its files are written there.
func TestReportThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows resolves .. in the path text before following symlinks")
	}
	if testtier.Apart(t) {
		return
	}
	_, home, env := starterOf(t, must(smallBot()), 6)
	if code, _, errw := env.botpoker("starter", must(smallBot()), "--hands", "20"); code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	from := glob(t, filepath.Join(home, "runs", "*"))[0]
	top := must(filepath.EvalSymlinks(t.TempDir()))
	there, wrong := filepath.Join(top, "a", "run"), filepath.Join(top, "b", "run")
	work, link := filepath.Join(top, "a", "work"), filepath.Join(top, "b", "work")
	if err := errors.Join(os.MkdirAll(work, 0o700), os.MkdirAll(wrong, 0o700), os.CopyFS(there, os.DirFS(from))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(work, link); err != nil {
		t.Skip(err)
	}
	inHome := testEnv{}
	for k, v := range env {
		inHome[k] = v
	}
	inHome[state.HomeEnv] = filepath.Join("..", "home") // relative too
	if err := os.CopyFS(filepath.Join(top, "a", "home", "runs", "run"), os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, run, in, from string
		env                 testEnv
	}{
		{"a relative path", filepath.Join("..", "run"), there, link, env},
		{"a whole path", link + string(filepath.Separator) + filepath.Join("..", "run"), there, top, env},
		{"a name", "run", filepath.Join(top, "a", "home", "runs", "run"), link, inHome},
	} {
		t.Chdir(c.from)
		summary, page := filepath.Join(c.in, "summary.md"), filepath.Join(c.in, "report.html")
		if err := errors.Join(os.Remove(summary), os.Remove(page)); err != nil {
			t.Fatal(err)
		}
		code, out, errw := c.env.botpoker("report", c.run)
		if code != exitOK || errw != "" || !strings.Contains(out, "tokens): "+summary+"\n") || !strings.Contains(out, "B): "+page+"\n") {
			t.Errorf("%s: exit %d: %s%s", c.name, code, out, errw)
		}
		if _, err := os.Stat(page); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if other := append(glob(t, filepath.Join(wrong, "*")), glob(t, filepath.Join(top, "b", "home", "*"))...); len(other) != 0 {
			t.Errorf("%s: wrote %q", c.name, other)
		}
	}
}

// A copy of a run's folder, named from another folder: every path is whole and
// in the copy. Then its hands are damaged: that is said, and what is there named.
func TestReportOnACopiedFolder(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.hands = 20
	if code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data); code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	from := glob(t, filepath.Join(home, "runs", "*"))[0]
	dir := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(dir, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	dir = must(filepath.EvalSymlinks(dir)) // as the report names it, and as ".." from here leads to it
	relative, err := filepath.Rel(must(filepath.EvalSymlinks(must(os.Getwd()))), dir)
	if err != nil || filepath.IsAbs(relative) || !strings.Contains(relative, string(filepath.Separator)) {
		t.Skipf("no relative path to it: %q, %v", relative, err)
	}
	code, out, errw := env.botpoker("report", relative)
	db, summary, page := filepath.Join(dir, "session.sqlite"), filepath.Join(dir, "summary.md"), filepath.Join(dir, "report.html")
	text := must(readText(summary))
	if code != exitOK || errw != "" || !strings.Contains(out, "tokens): "+summary+"\n") || !strings.Contains(out, "B): "+db+"\n") || !strings.Contains(out, "B): "+page+"\n") ||
		strings.Contains(out, from) || strings.Contains(out, relative) {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}
	if !strings.Contains(text, "- `"+db+"`\n") || strings.Contains(text, from) || strings.Contains(text, relative) {
		t.Errorf("summary\n%s", text)
	}
	code, out, errw = env.botpoker("report", relative, from, "--json")
	if code != exitOK || !strings.Contains(errw, " was named more than once, and counts once.") || strings.Contains(out, relative) {
		t.Errorf("with the first: exit %d: %s%s", code, out, errw)
	}

	if err := os.Truncate(db, 100); err != nil {
		t.Fatal(err)
	}
	code, out, errw = env.botpoker("report", relative)
	if code != exitOK || !strings.HasPrefix(errw, "botpoker: not all of your bot's hands can be read. tables 1, 2 and 3: its hands can't be read from "+db+": ") || strings.Count(errw, "\n") != 1 ||
		!strings.Contains(out, "the summary covers 60 hands, and none of them can be read now.\n") || !strings.Contains(out, "tokens): "+summary+"\n") || !strings.Contains(out, "B): "+page+"\n") {
		t.Errorf("damaged: exit %d: %s%s", code, out, errw)
	}
	if must(readText(summary)) != text {
		t.Error("the summary changed")
	}
}

// A run's folder from another system: its hands are found in it, by report alone
// and with another run. Without them it says where the run was made and where it
// looked. feedback sends its scores.
func TestARunFromAnotherSystem(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.hands = 20
	if code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data); code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	dir := must(filepath.EvalSymlinks(glob(t, filepath.Join(home, "runs", "*"))[0]))
	there := `C:\Users\Ann B\.botpoker\runs\x-league-y\`
	if runtime.GOOS == "windows" {
		there = "/home/ann/.botpoker/runs/x-league-y/"
	}
	results := filepath.Join(dir, "results.json")
	var r map[string]any
	if err := json.Unmarshal(must(os.ReadFile(results)), &r); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"db_path", "results_path", "log_path", "hands_path"} {
		r[k] = there + filepath.Base(r[k].(string))
	}
	for _, table := range r["tables"].([]any) {
		table.(map[string]any)["hands_path"] = r["db_path"]
	}
	if err := os.WriteFile(results, must(json.Marshal(r)), 0o600); err != nil {
		t.Fatal(err)
	}

	db := filepath.Join(dir, "session.sqlite")
	code, out, errw := env.botpoker("report", dir)
	if code != exitOK || errw != "" || !strings.Contains(out, "B): "+db+"\n") || strings.Contains(out, there) {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}
	var printed struct {
		RunDir string `json:"run_dir"`
		Hands  string `json:"hands_path"`
	}
	code, out, errw = env.botpoker("report", dir, "--json")
	if err := json.Unmarshal([]byte(out), &printed); err != nil || code != exitOK || printed.RunDir != dir || printed.Hands != db {
		t.Errorf("--json: exit %d, %v, %+v: %s", code, err, printed, errw)
	}

	var sent []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":"x"}`)
	}))
	defer srv.Close()
	if code, _, errw := env.botpoker("feedback", "hi", "--run", dir, "--server", srv.URL); code != exitOK || !bytes.Contains(sent, []byte(`"run": {`)) || bytes.Contains(sent, []byte("x-league-y")) {
		t.Errorf("feedback: exit %d: %s\n%s", code, errw, sent)
	}

	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	code, out, errw = env.botpoker("report", dir)
	where := dir + ". The run was made on another system, where it was " + there + "session.sqlite\n"
	if code != exitOK || !strings.HasSuffix(errw, ": the file with its hands isn't in "+where) || !strings.Contains(out, "SQLite: not in "+where) {
		t.Errorf("without its hands: exit %d: %s%s", code, out, errw)
	}
}

// What goes wrong with the files that show a run is one line on stderr: the
// run's results, text and exit code are as ever.
func TestARunWithoutItsViews(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	works := writeViews
	defer func() { writeViews = works }()
	writeViews = func(context.Context, report.Results, string, bool) (*report.Views, error) {
		return nil, errors.New("no space\nleft on device")
	}
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.hands = 20
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitOK || errw != "botpoker: no space left on device\n" || !strings.Contains(out, "Full report: botpoker report ") || strings.Contains(out, "for agents") {
		t.Errorf("exit %d, %q:\n%s", code, errw, out)
	}
	if n := len(glob(t, filepath.Join(home, "runs", "*", "results.json"))); n != 1 {
		t.Errorf("%d results", n)
	}
}
