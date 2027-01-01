package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmgen"
)

// versions are n copies of Perch, each in a folder of its own (v1, v2,
// ...) as mybot.wasm, with a data folder naming it, so each is its own
// bot: the arguments that give them, each wasm file then --data folder.
func versions(t *testing.T, n int) []string {
	t.Helper()
	perch, err := os.ReadFile(bots(t)["six"])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var args []string
	for i := 1; i <= n; i++ {
		v := filepath.Join(dir, fmt.Sprint("v", i))
		data := filepath.Join(v, "data")
		if err := os.MkdirAll(data, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(v, "mybot.wasm"), perch, 0o644)
		os.WriteFile(filepath.Join(data, "v.txt"), []byte(fmt.Sprint(i)), 0o644)
		args = append(args, filepath.Join(v, "mybot.wasm"), "--data", data)
	}
	return args
}

// bot is versions' ith bot's arguments: its wasm file, --data and its folder.
func bot(v []string, i int) []string { return v[3*i : 3*i+3] }

// Six of the coach's bots fill the table: botpoker asks no server (this
// one isn't there), uploads nothing, and the summary marks all six.
func TestTableOfSixAsksNoServer(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: "http://127.0.0.1:1"}
	local := versions(t, 6)
	// Two strategies share one module; give each its own data folder.
	for i, name := range []string{"steady", "wild"} {
		v := bot(local, i)
		data := filepath.Join(filepath.Dir(v[2]), name)
		if err := os.Rename(v[2], data); err != nil {
			t.Fatal(err)
		}
		v[0], v[2] = local[0], data
	}
	args := append([]string{"table", "--hands", "120"}, local...)
	code, out, errw := env.botpoker(append(args, "--json")...)
	if code != exitOK {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Kind != state.Table || len(r.Local) != 6 || r.Server != "" || r.Hands != 120 || len(r.Skipped) != 0 || r.Session != "" {
		t.Fatalf("%+v", r)
	}
	labels := []string{"steady", "wild", "v3", "v4", "v5", "v6"}
	for i, s := range r.Seats {
		if s.Label != labels[i] || s.Fingerprint != r.Local[i] {
			t.Errorf("seat %d: %s %s, want %s", i, s.Label, s.Fingerprint, labels[i])
		}
	}
	if !strings.HasPrefix(r.ResultsPath, filepath.Join(home, "runs")+string(filepath.Separator)) || !strings.HasSuffix(filepath.Dir(r.ResultsPath), "-table") {
		t.Errorf("results at %s", r.ResultsPath)
	}
	if f := r.Fuel; f == nil || f.Decisions == 0 || f.Mean <= 0 || f.P95 > f.P99 || f.P99 > f.Max {
		t.Fatalf("challenger fuel: %+v", f)
	}
	wantFuel := fmt.Sprintf("Your fuel per decision: mean %.1f, p95 ≈%d, p99 ≈%d, max %d (%d decisions)\n",
		r.Fuel.Mean, r.Fuel.P95, r.Fuel.P99, r.Fuel.Max, r.Fuel.Decisions)
	if code, text, errw := env.botpoker("report", filepath.Dir(r.ResultsPath)); code != exitOK || !strings.Contains(text, wantFuel) {
		t.Fatalf("report: %d\n%s\n%s", code, text, errw)
	}
	code, saved, errw := env.botpoker("report", "--json", filepath.Dir(r.ResultsPath))
	var persisted report.Results
	if code != exitOK || json.Unmarshal([]byte(saved), &persisted) != nil || persisted.Fuel == nil || *persisted.Fuel != *r.Fuel {
		t.Fatalf("saved report fuel: %d, %+v; want %+v\n%s", code, persisted.Fuel, r.Fuel, errw)
	}
	log, _ := os.ReadFile(r.LogPath)
	for _, label := range labels {
		if !strings.Contains(string(log), "\n* "+label+" ") {
			t.Errorf("%s not marked yours in the summary:\n%s", label, log)
		}
	}
	if !strings.Contains(string(log), "vs your other five bots: 120 hands, one table") {
		t.Errorf("run log:\n%s", log)
	}
}

// Two of the coach's bots, one of them in the pool too: four bots are
// drawn from the pool, never one of the two; no sign-in is asked and
// nothing is uploaded; the same seed draws and deals the same table.
func TestTableFillsFromThePool(t *testing.T) {
	t.Parallel()
	s, mine, _, _ := leagueSetup(t)
	home := filepath.Join(t.TempDir(), "home") // not signed in
	env := testEnv{state.HomeEnv: home, config.ServerEnv: s.acc.base}
	other := versions(t, 1)
	play1 := func() report.Results {
		code, out, errw := env.botpoker(append([]string{"table", mine.wasm, "--data", mine.data, "--hands", "120", "--seed", "8", "--json"}, other...)...)
		if code != exitOK {
			t.Fatalf("%d\n%s\n%s", code, out, errw)
		}
		var r report.Results
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := play1()
	if len(r.Local) != 2 || r.Local[0] != mine.entry.Fingerprint || r.Server != s.acc.base || len(r.Seats) != play.Seats {
		t.Fatalf("%+v", r)
	}
	// On a healthy table, each action is one guest decision. The two
	// supplied bots must have different counts so the second cannot pass
	// for the first by coincidence.
	uri, err := sqlitefile.URI(r.DBPath, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	firstChair := slices.Index(r.Tables[0].Bots, r.Local[0])
	secondChair := slices.Index(r.Tables[0].Bots, r.Local[1])
	if firstChair <= 0 || secondChair < 0 {
		t.Fatalf("fixture needs a nonzero challenger chair and both local bots in %v", r.Tables[0].Bots)
	}
	var recordedChair int
	if err := db.QueryRow("SELECT chair FROM chairs WHERE bot = 0").Scan(&recordedChair); err != nil || recordedChair != firstChair {
		t.Fatalf("challenger chair in DB = %d, want %d: %v", recordedChair, firstChair, err)
	}
	var first, second uint64
	if err := db.QueryRow("SELECT count(CASE WHEN chair = ? THEN 1 END), count(CASE WHEN chair = ? THEN 1 END) FROM actions", firstChair, secondChair).Scan(&first, &second); err != nil {
		t.Fatal(err)
	}
	if first == 0 || second == 0 || first == second {
		t.Fatalf("fixture needs distinct positive decision counts, got %d and %d", first, second)
	}
	if r.Fuel == nil || r.Fuel.Decisions != first {
		t.Fatalf("fuel %+v: want first bot's %d decisions, not second's %d", r.Fuel, first, second)
	}
	for _, d := range r.Defenders[1:] {
		if d == r.Local[0] || d == r.Local[1] {
			t.Errorf("%s drawn from the pool, though given", d)
		}
		if _, ok := s.bots[d]; !ok {
			t.Errorf("%s is not in the pool", d)
		}
	}
	if s.issued != 0 || len(s.uploads) != 0 {
		t.Errorf("a session issued (%d) or a table uploaded (%d)", s.issued, len(s.uploads))
	}
	// Each of the two given writes its own output file; no drawn bot does.
	entries, err := os.ReadDir(filepath.Dir(r.ResultsPath))
	if err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "output-") {
			outputs = append(outputs, e.Name())
		}
	}
	wantOutputs := []string{fmt.Sprintf("output-table1-seat%d.txt", firstChair+1), fmt.Sprintf("output-table1-seat%d.txt", secondChair+1)}
	slices.Sort(wantOutputs)
	if !slices.Equal(outputs, wantOutputs) {
		t.Errorf("output files %v, want %v", outputs, wantOutputs)
	}
	again := play1()
	if !reflect.DeepEqual(again.Defenders, r.Defenders) || !reflect.DeepEqual(again.Seats, r.Seats) {
		t.Errorf("seed 7 again:\n%+v\n%+v", again.Seats, r.Seats)
	}
}

// One of the coach's bots that faults ends the table with exit 1, though
// it is not the first; one that won't load is refused before the server
// is asked.
func TestTableWhenOneOfYourBotsFails(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: "http://127.0.0.1:1"}
	v := versions(t, 5)
	code, out, errw := env.botpoker(append(append([]string{"table", "--hands", "600", "--json"}, bot(v, 0)...), append([]string{bots(t)["overfuel"]}, v[3:]...)...)...)
	if code != exitBot {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Stopped != "fault" || r.Seats[1].Fault == "" {
		t.Fatalf("%+v %v", r, err)
	}
	junk := filepath.Join(t.TempDir(), "junk.wasm")
	os.WriteFile(junk, []byte("not wasm"), 0o644)
	code, _, errw = env.botpoker(append(append([]string{"table"}, bot(v, 0)...), append([]string{junk}, v[3:]...)...)...)
	if code != exitBot || !strings.Contains(errw, "junk (") || !strings.Contains(errw, "would not load") || strings.Contains(errw, "127.0.0.1:1") {
		t.Errorf("%d\n%s", code, errw)
	}
}

// Usage mistakes are exit 2, before any bot is played.
func TestTableUsage(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: "http://127.0.0.1:1"}
	v := versions(t, 7)
	perch := bots(t)["six"]
	for _, args := range [][]string{
		{"table"},
		append([]string{"table"}, v...), // seven bots
		{"table", perch, perch},
		{"table", "--data", t.TempDir(), perch}, // --data before any wasm file
		{"table", perch, "--data", t.TempDir(), "--data", t.TempDir()},
		{"table", perch, "--data"},
		{"table", bot(v, 0)[0], "--data", bot(v, 0)[2] + "-none"}, // no such data folder
		{"table", filepath.Join(t.TempDir(), "none.wasm")},
		{"table", perch, "--hands", "0"},
		{"table", perch, "--nope"},
	} {
		if code, _, errw := env.botpoker(args...); code != exitUsage {
			t.Errorf("%q: %d\n%s", args, code, errw)
		}
	}
	if code, _, errw := env.botpoker("table", perch, perch); !strings.Contains(errw, "are the same bot") {
		t.Errorf("%d\n%s", code, errw)
	}
	if code, out, _ := env.botpoker("table", "-h"); code != exitOK || !strings.Contains(out, "usage: botpoker table") {
		t.Errorf("-h: %d\n%s", code, out)
	}
}

// Each --data belongs to the wasm file before it; the other flags go
// anywhere, with or without "=".
func TestTableArgs(t *testing.T) {
	flags := flag.NewFlagSet("table", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	hands := flags.Int("hands", 0, "")
	asJSON := flags.Bool("json", false, "")
	got, err := tableArgs(flags, []string{"--hands", "9", "a.wasm", "--data", "da", "b.wasm", "-json", "c.wasm", "--data=dc", "--", "-d.wasm"})
	want := []localArg{{"a.wasm", "da"}, {"b.wasm", ""}, {"c.wasm", "dc"}, {"-d.wasm", ""}}
	if err != nil || !reflect.DeepEqual(got, want) || *hands != 9 || !*asJSON {
		t.Fatalf("%q %v hands %d json %v", got, err, *hands, *asJSON)
	}
}

// Flags go anywhere up to a "--"; what follows it is no flag, whatever it
// looks like, for every command that takes flags after an argument.
func TestArguments(t *testing.T) {
	for _, c := range []struct {
		args  string
		named string // or the error
		data  string
		json  bool
	}{
		{"", "", "", false},
		{"a -json b --data d c", "a b c", "d", true},
		{"--data=d - a", "- a", "d", false},
		{"-- a -json", "a -json", "", false},
		{"a -- -json", "a -json", "", false},
		{"-json a -- b -- --data", "a b -- --data", "", true},
		{"--data -- a -json", "a", "--", true}, // the flag's value, as flag reads it
		{"-json=false -- -h", "-h", "", false},
		{"a --", "a", "", false},
		{"a --data", "flag needs an argument: -data", "", false},
		{"a --nothing b", "flag provided but not defined: -nothing", "", false},
		{"a -h", "flag: help requested", "", false},
	} {
		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		data := flags.String("data", "", "")
		asJSON := flags.Bool("json", false, "")
		named, err := arguments(flags, strings.Fields(c.args))
		got := strings.Join(named, " ")
		if err != nil {
			got = err.Error()
		}
		if got != c.named || *data != c.data || *asJSON != c.json {
			t.Errorf("%q: %q, data %q, json %v; want %q, %q, %v", c.args, got, *data, *asJSON, c.named, c.data, c.json)
		}
	}
	for args, want := range map[string]string{
		"publish -- my.wasm --anyway": `one wasm file, not also "--anyway"`,
		"retire -- abc --server":      `one fingerprint, not also "--server"`,
		"report -- --json":            `no run --json`,
	} {
		if code, _, errw := (testEnv{state.HomeEnv: t.TempDir()}).botpoker(strings.Fields(args)...); code != exitUsage || !strings.Contains(errw, want) {
			t.Errorf("%s: exit %d: %s", args, code, errw)
		}
	}
}

func TestNameApart(t *testing.T) {
	seats := []play.Seat{
		{Label: "mybot", WasmPath: "/a/v1/mybot.wasm"},
		{Label: "mybot", WasmPath: "/a/v2/mybot.wasm"},
		{Label: "other", WasmPath: "/a/v2/other.wasm"},
		{Label: "x", WasmPath: "/a/x.wasm", DataDir: "/d1"},
		{Label: "x", WasmPath: "/a/x.wasm", DataDir: "/d2"},
		{Label: "same", WasmPath: "/a/same.wasm", DataDir: "/one/shared/strategy"},
		{Label: "same", WasmPath: "/a/same.wasm", DataDir: "/two/shared/strategy"},
		{Label: "a/same #1"}, // a literal label is reserved before numbering
		{Label: "strategy"},  // a distinct WASM name keeps its label
		{Label: "pybot", WasmPath: "/sdk/pybot.wasm", DataDir: "/alice/data/"},
		{Label: "pybot", WasmPath: "/sdk/pybot.wasm", DataDir: "/bob/data/."},
		{Label: "pool", WasmPath: "/sdk/pool.wasm", DataDir: "/strategy!/"},
		{Label: "twin", WasmPath: "/left/v1/twin.wasm"},
		{Label: "twin", WasmPath: "/right/v1/twin.wasm"},
		{Label: "pool", Version: "1.0.0"}, // the published bot keeps its name
	}
	nameApart(seats, len(seats)-1)
	var got []string
	for _, s := range seats {
		got = append(got, s.Label)
	}
	if want := []string{"v1/mybot", "v2/mybot", "other", "d1", "d2", "a/same #2", "a/same #3", "a/same #1", "strategy", "alice", "bob", "sdk/pool", "v1/twin #1", "v1/twin #2", "pool"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

func TestTableExit(t *testing.T) {
	mine := map[string]bool{"a": true, "b": true}
	for _, c := range []struct {
		seats   []play.SeatResult
		stopped string
		want    int
	}{
		{[]play.SeatResult{{Fingerprint: "a"}, {Fingerprint: "b"}, {Fingerprint: "p"}}, "", exitOK},
		{[]play.SeatResult{{Fingerprint: "a"}, {Fingerprint: "b", Fault: "x"}, {Fingerprint: "p"}}, "fault", exitBot},
		{[]play.SeatResult{{Fingerprint: "a"}, {Fingerprint: "b"}, {Fingerprint: "p", Fault: "x"}}, "fault", exitNetwork},
		{[]play.SeatResult{{Fingerprint: "a"}, {Fingerprint: "b"}, {Fingerprint: "p"}}, "cancelled", exitInterrupted},
	} {
		if got := tableExit(play.Result{Seats: c.seats, Stopped: c.stopped}, mine); got != c.want {
			t.Errorf("%+v %s: %d, want %d", c.seats, c.stopped, got, c.want)
		}
	}
}

// Signed in, the fill never draws a bot the coach published, but it may
// draw a Starter Bot, whoever published it; not signed in, it may draw
// the coach's own.
func TestTableLeavesOutYourPublishedBots(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s := &leagueServer{bots: map[string]leagueBot{}, acc: newAccounts()}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.acc.base = srv.URL
	perch := bots(t)["six"]
	own := map[string]bool{}
	for i := 1; i <= 3; i++ {
		own[s.addBy(t, fmt.Sprint("mine", i), "c", perch, false).entry.Fingerprint] = true
	}
	fish := s.addBy(t, "fish", "c", perch, true).entry.Fingerprint
	for i := 1; i <= 4; i++ {
		s.addBy(t, fmt.Sprint("theirs", i), fmt.Sprint("d", i), perch, false)
	}
	signedIn := filepath.Join(t.TempDir(), "home")
	saveSignIn(t, signedIn, srv.URL, s.acc.signIn(t, "c"), "c")
	v := versions(t, 1)
	drawn := func(home string, seed int) []string {
		env := testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
		code, out, errw := env.botpoker(append([]string{"table", "--hands", "6", "--seed", fmt.Sprint(seed), "--json"}, v...)...)
		if code != exitOK {
			t.Fatalf("%d\n%s\n%s", code, out, errw)
		}
		var r report.Results
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		return r.Defenders
	}
	sawFish, sawOwn := false, false
	for seed := 1; seed <= 6; seed++ {
		for _, d := range drawn(signedIn, seed) {
			if own[d] {
				t.Errorf("seed %d drew the coach's own %s", seed, d)
			}
			sawFish = sawFish || d == fish
		}
		for _, d := range drawn(filepath.Join(t.TempDir(), "home"), seed) {
			sawOwn = sawOwn || own[d]
		}
	}
	if !sawFish || !sawOwn {
		t.Errorf("a Starter Bot drawn signed in: %v; one of the coach's drawn not signed in: %v", sawFish, sawOwn)
	}
}

// Not signed in, or signed in with a token the server no longer takes,
// table still plays, from the whole pool, and the run log says so and how
// to sign in; the saved sign-in is left as it was.
func TestTableWithoutAGoodSignIn(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, _, _, _ := leagueSetup(t)
	stale := filepath.Join(t.TempDir(), "home")
	saveSignIn(t, stale, s.acc.base, someToken(t), "Ada")
	saved, err := os.ReadFile(credentials.Path(stale))
	if err != nil {
		t.Fatal(err)
	}
	for home, want := range map[string]string{
		filepath.Join(t.TempDir(), "home"): "not signed in: the draw can't leave out bots you published (botpoker login%s signs you in)\n",
		stale:                              "the server no longer takes your sign-in (from " + credentials.Path(stale) + "): the draw can't leave out bots you published (botpoker login%s signs you in again)\n",
	} {
		want := fmt.Sprintf(want, " --server "+s.acc.base)
		for flag, env := range map[string]testEnv{
			"":                        {state.HomeEnv: home, config.ServerEnv: s.acc.base},
			" --server " + s.acc.base: {state.HomeEnv: home, config.ServerEnv: "http://127.0.0.1:1"},
		} {
			args := append([]string{"table", "--hands", "6", "--json"}, strings.Fields(flag)...)
			code, _, errw := env.botpoker(append(args, versions(t, 1)...)...)
			if code != exitOK || !strings.Contains(errw, want) {
				t.Errorf("%d\n%s\nwant a line %q", code, errw, want)
			}
		}
	}
	if now, err := os.ReadFile(credentials.Path(stale)); err != nil || string(now) != string(saved) {
		t.Errorf("the saved sign-in changed: %v", err)
	}
}

// The fill seats at most one drawn bot per coach, OBPL Team's excepted;
// your own bots, given on the command line, are not drawn and don't count.
// This pool can fill five seats only with both Team bots and one bot of
// each other coach, so every seed must draw exactly that.
func TestTableSeatsOneDrawnBotPerCoach(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s := &leagueServer{bots: map[string]leagueBot{}, acc: newAccounts()}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.acc.base = srv.URL
	perch := bots(t)["six"]
	coachOf := map[string]string{}
	for _, b := range []struct{ name, coach string }{
		{"team1", limits.TeamCoach}, {"team2", limits.TeamCoach},
		{"dee1", "d"}, {"dee2", "d"}, {"dee3", "d"}, {"eve", "e"}, {"fay", "f"},
	} {
		coachOf[s.addBy(t, b.name, b.coach, perch, false).entry.Fingerprint] = b.coach
	}
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: srv.URL}
	for seed := 1; seed <= 6; seed++ {
		code, out, errw := env.botpoker(append([]string{"table", "--hands", "6", "--seed", fmt.Sprint(seed), "--json"}, versions(t, 1)...)...)
		if code != exitOK {
			t.Fatalf("seed %d: %d\n%s\n%s", seed, code, out, errw)
		}
		var r report.Results
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for _, d := range r.Defenders {
			count[coachOf[d]]++
		}
		if len(r.Defenders) != 5 || count[limits.TeamCoach] != 2 || count["d"] != 1 || count["e"] != 1 || count["f"] != 1 {
			t.Errorf("seed %d drew by coach %v", seed, count)
		}
	}
}

// A pool bot that this computer has no memory to compile is skipped, and another
// drawn. It isn't told as one that doesn't load. If too few are left because of
// it, the coach is told what to do: exit 4. Any other trouble of this computer's
// with a bot still ends the run.
func TestTableSkipsAPoolBotThereIsNoMemoryToCompile(t *testing.T) {
	// Not parallel: it changes how every test compiles.
	s, mine, home, env := leagueOf(t, must(smallBot()))
	junk := s.junkBots(t, 1)[0] // its bytes stand for a module that there is no memory for
	var fails error = &compilechild.NoRoom{Memory: 2 << 30}
	compileHere()
	t.Cleanup(compileHere)
	session.CompileWith(func(_ context.Context, wasm []byte) (*arena.Program, error) {
		if string(wasm) == "not a module" {
			return nil, &fs.PathError{Op: "compile", Path: "this program", Err: fails}
		}
		return arena.Compile(wasm)
	})
	const why = "this computer doesn't have the 2 GiB of free memory that compiling it may take. The bot isn't blamed"
	args := []string{"table", mine.wasm, "--data", mine.data, "--hands", "10", "--seed", fmt.Sprint(s.offering(mine, junk))}
	code, out, errw := env.botpoker(args...)
	if code != exitOK || !strings.Contains(out, `"junk1" 1.0.0 by OBPL Team (`+junk.entry.Fingerprint[:12]+"): "+why+"\n") || !strings.Contains(out, ": skipped: "+why+"\n") || strings.Contains(out+errw, "not load") {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}
	code, out, errw = env.botpoker(append(args, "--json")...)
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != exitOK || len(r.Skipped) != 1 || r.Skipped[0].Reason != why || !r.Skipped[0].ThisComputer {
		t.Errorf("exit %d, %v, skipped %+v: %s", code, err, r.Skipped, errw)
	}

	fails = errors.New("too many open files")
	if code, _, errw := env.botpoker(args...); code != exitLocal || !strings.Contains(errw, "too many open files") {
		t.Errorf("out of files: exit %d: %s", code, errw)
	}

	fails = &compilechild.NoRoom{Memory: 2 << 30}
	s.mu.Lock()
	for fp := range s.bots { // leave the coach's bot, this one and three others
		if fp != mine.entry.Fingerprint && fp != junk.entry.Fingerprint && len(s.bots) > 5 {
			delete(s.bots, fp)
		}
	}
	s.mu.Unlock()
	s.junkBots(t, 3)
	const few = "this table needs 5 defenders, and only 3 could be seated: this computer doesn't have the 2 GiB of free memory that compiling others may take. Nothing was played or uploaded."
	const then = " Close other programs, then run table again"
	if code, _, errw := env.botpoker(args...); code != exitLocal || !strings.Contains(errw, few+then) {
		t.Errorf("too few: exit %d: %s", code, errw)
	}

	// The disk has too little room for some as well.
	s.mu.Lock()
	for fp, b := range s.bots {
		if b.entry.WasmBytes > 100 && fp != mine.entry.Fingerprint {
			b.entry.DataBytes += 100 << 20
			s.bots[fp] = b
		}
	}
	s.mu.Unlock()
	os.RemoveAll(filepath.Join(home, "bots"))
	freeDisk.Store(home, 100<<20)
	code, _, errw = env.botpoker(args...)
	if code != exitLocal || !strings.Contains(errw, strings.Replace(few, "only 3", "only 0", 1)+" Free some disk space too: there was too little for some of them."+then) {
		t.Errorf("the disk too: exit %d: %s", code, errw)
	}
}

// A pool bot that takes longer than the time limit to compile is
// skipped, the limit named and the compile stopped there, and the table
// plays without it; it is not called broken.
func TestTableSkipsAPoolBotThatCompilesTooSlowly(t *testing.T) {
	testtier.Push(t)
	// Not parallel: it sets compilechild.Default.
	inChildren(t)
	defer func(d compilechild.Limits) { compilechild.Default = d }(compilechild.Default)
	compilechild.Default.Time = 5 * time.Second // the module below takes far longer
	s, mine, _, env := leagueSetup(t)
	path := filepath.Join(t.TempDir(), "slow.wasm")
	os.WriteFile(path, wasmgen.SlowToCompile(), 0o644)
	slow := s.add(t, "slow", path)
	exit, out, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--json", "--seed", fmt.Sprint(s.offering(mine, slow)))
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil || exit != exitOK {
		t.Fatalf("exit %d, %v: %s", exit, err, errw)
	}
	if len(r.Skipped) != 1 || r.Skipped[0].Fingerprint != slow.entry.Fingerprint ||
		!strings.Contains(r.Skipped[0].Reason, "compiling the module took longer than 5 s on this computer, the limit") {
		t.Fatalf("skipped %+v", r.Skipped)
	}
}

// A pool bot past a cap on what a module may cost to compile is skipped
// without compiling it, naming the cap: a server that filed it (an old
// one, or not this one) can't make every coach compile it.
func TestTableSkipsAPoolBotPastACompileCap(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	path := filepath.Join(t.TempDir(), "huge.wasm")
	os.WriteFile(path, wasmgen.ManyFunctions(limits.Functions+1), 0o644)
	huge := s.add(t, "huge", path)
	exit, out, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--json", "--seed", fmt.Sprint(s.offering(mine, huge)))
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil || exit != exitOK {
		t.Fatalf("exit %d, %v: %s", exit, err, errw)
	}
	if len(r.Skipped) != 1 || r.Skipped[0].Fingerprint != huge.entry.Fingerprint ||
		!strings.Contains(r.Skipped[0].Reason, "the module has 50001 functions, over the limit of 50000 (the limits are under File and compile limits in docs/runtime.md)") {
		t.Fatalf("skipped %+v", r.Skipped)
	}
}

// A pool bot that would not load here is skipped and another is drawn:
// the table plays, and the summary, run.log and results.json name the
// bot skipped and why.
func TestTableSkipsADrawnBotThatDoesNotLoad(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	junk := s.junkBots(t, 1)[0]
	seed := s.offering(mine, junk)
	code, out, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--json", "--seed", fmt.Sprint(seed))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Skipped) != 1 || r.Skipped[0].Fingerprint != junk.entry.Fingerprint || r.Skipped[0].Coach != junk.entry.Coach || !strings.Contains(r.Skipped[0].Reason, "not a valid") {
		t.Fatalf("skipped %+v", r.Skipped)
	}
	if len(r.Defenders) != limits.TableDefenders || r.Hands != 50 {
		t.Fatalf("results %+v", r)
	}
	for _, d := range r.Defenders {
		if d == junk.entry.Fingerprint {
			t.Fatal("the skipped bot was seated")
		}
	}
	line := fmt.Sprintf("Skipped, \"junk1\" 1.0.0 by OBPL Team (%s): would not load here: ", junk.entry.Fingerprint[:12])
	runLog, _ := os.ReadFile(r.LogPath) // with --json the summary is in run.log, not on stderr
	if !strings.Contains(string(runLog), line) {
		t.Errorf("run.log does not name the skipped bot (%q):\n%s", line, runLog)
	}
}

// A pool bot retired between the listing and its download (410) stops the
// run, exit 3, saying so: not a fault of the server's, nothing played.
func TestTableWhenADrawnBotWasRetired(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	var drawn leagueBot
	for _, b := range s.bots {
		if b.entry.Fingerprint != mine.entry.Fingerprint {
			drawn = b
			break
		}
	}
	s.gone = map[string]bool{drawn.entry.Fingerprint: true}
	code, _, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--seed", fmt.Sprint(s.offering(mine, drawn)))
	if code != exitNetwork || !strings.Contains(errw, "was retired on the server after it listed the pool") ||
		!strings.Contains(errw, "run table again") || strings.Contains(errw, "running?") {
		t.Fatalf("exit %d:\n%s", code, errw)
	}
}

// When fewer than five bots of the pool load here, nothing is played:
// exit 3, naming the bots that would not load.
func TestTableWhenTooFewDrawnBotsLoad(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueSetup(t)
	for fp := range s.bots { // leave the coach's bot and four Perches
		if fp != mine.entry.Fingerprint && len(s.bots) > 5 {
			delete(s.bots, fp)
		}
	}
	s.junkBots(t, 3)
	code, _, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50")
	if code != exitNetwork {
		t.Fatalf("exit %d: %s", code, errw)
	}
	for _, want := range []string{"this table needs 5 defenders; only 4 could be seated", "3 bots would not load here", `"junk1" 1.0.0 by OBPL Team`, `"junk3" 1.0.0 by OBPL Team`} {
		if !strings.Contains(errw, want) {
			t.Errorf("error %q lacks %q", errw, want)
		}
	}
	if runs, err := os.ReadDir(filepath.Join(home, "runs")); err != nil || len(runs) != 0 {
		t.Fatalf("runs %v, %v", runs, err)
	}
}

// A draw that spends its whole check budget on the pool's bots ends there:
// exit 3, saying so, with nothing played, and no bot left unchecked is
// called broken.
func TestTableStopsCheckingThePoolPastItsBudget(t *testing.T) {
	// Not parallel: it sets checkBudget.
	defer func(b time.Duration) { checkBudget = b }(checkBudget)
	checkBudget = time.Nanosecond // the first check spends it
	_, mine, home, env := leagueSetup(t)
	code, _, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50")
	if code != exitNetwork {
		t.Fatalf("exit %d: %s", code, errw)
	}
	for _, want := range []string{"checking the pool's bots took ", "past the 1ns a run allows, with 1 of the 5 defenders found. Checked: \"perch", " by OBPL Team, on ", "Nothing was played or uploaded"} {
		if !strings.Contains(errw, want) {
			t.Errorf("error %q lacks %q", errw, want)
		}
	}
	if strings.Contains(errw, "skipped") {
		t.Errorf("a bot was called broken:\n%s", errw)
	}
	if runs, err := os.ReadDir(filepath.Join(home, "runs")); err != nil || len(runs) != 0 {
		t.Fatalf("runs %v, %v", runs, err)
	}
}

// Ctrl-C while a pool bot compiles: the compile stops then, its process
// gone, and the run exits 130 without calling the bot skipped.
func TestTableInterruptedCompilingAPoolBot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("finds the compile's process in /proc")
	}
	inChildren(t)
	s, mine, _, env := leagueSetup(t)
	path := filepath.Join(t.TempDir(), "slow.wasm")
	os.WriteFile(path, wasmgen.SlowToCompile(), 0o644)
	slow := s.add(t, "slow", path)
	seed := s.offering(mine, slow)
	done := make(chan struct{})
	defer close(done)
	children := make(chan []int, 1)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if pids := compileChildren(); len(pids) > 0 {
				children <- pids
				pressCtrlC()
				return
			}
		}
	}()
	began := time.Now()
	code, out, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--seed", fmt.Sprint(seed))
	if took := time.Since(began); code != exitInterrupted || !strings.Contains(errw, "stopped by Ctrl-C") || strings.Contains(out+errw, "skipped") || took > 30*time.Second {
		t.Fatalf("exit %d after %v: %s%s", code, took, out, errw)
	}
	select {
	case pids := <-children:
		for _, pid := range pids {
			if _, err := os.Stat(fmt.Sprint("/proc/", pid)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the compile's process %d is still there: %v", pid, err)
			}
		}
	default:
		t.Fatal("no compile was seen under way")
	}
}

// A pool with too few coaches to seat one bot per coach plays nothing.
func TestTableRefusesAThinCoachPool(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	for fp, b := range s.bots {
		if fp != mine.entry.Fingerprint {
			b.entry.Coach = "Bea"
			s.bots[fp] = b
		}
	}
	code, _, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "10")
	if code != exitNetwork || !strings.Contains(errw, "the pool can supply only 1 with one bot per coach") || !strings.Contains(errw, "Nothing was played or uploaded") {
		t.Fatalf("exit %d: %s", code, errw)
	}
}

// offering is a seed whose draw, for mine, offers b before the table is
// full.
func (s *leagueServer) offering(mine, b leagueBot) uint64 {
	for seed := uint64(1); ; seed++ {
		if slices.Contains(s.offers(mine, seed), b.entry.Fingerprint) {
			return seed
		}
	}
}

// offers is which bots a table of mine's with seed is offered, in turn, if it
// takes each.
func (s *leagueServer) offers(mine leagueBot, seed uint64) (fps []string) {
	var pool []client.Entry
	for _, b := range s.bots {
		pool = append(pool, b.entry)
	}
	pickDefenders(context.Background(), pool, leaveFor(pool, mine.entry), limits.TableDefenders, seed, "this table", func(e client.Entry) (string, error) {
		fps = append(fps, e.Fingerprint)
		return "", nil
	})
	return fps
}

// The seed chooses chairs by argument position, not by bot identity. Check
// the real CLI and the dealt cards, not just the permutation helper.
func TestTableSeedSeatsListedPositions(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: "http://127.0.0.1:1"}
	v := versions(t, 7)
	original := v[:3*play.Seats]
	updated := append(append([]string(nil), bot(v, play.Seats)...), original[3:]...)
	run := func(seed string, seats []string, extra ...string) report.Results {
		t.Helper()
		args := append([]string{"table", "--hands", "8", "--seed", seed, "--json"}, extra...)
		code, out, errw := env.botpoker(append(args, seats...)...)
		var r report.Results
		if code != exitOK || json.Unmarshal([]byte(out), &r) != nil || len(r.Tables) != 1 {
			t.Fatalf("table: %d\n%s\n%s", code, out, errw)
		}
		return r
	}
	cards := func(r report.Results) string {
		t.Helper()
		uri, err := sqlitefile.URI(r.DBPath, "mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", uri)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var result string
		if err := db.QueryRow(`SELECT group_concat(cards, '|') FROM
			(SELECT s.cards FROM seats s JOIN chairs c ON c.table_no = s.table_no AND c.chair = s.entry
			 WHERE c.bot = 0 ORDER BY s.hand)`).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	a, b := run("8", original), run("8", updated)
	if a.Challenger == b.Challenger || a.Seats[0].Fingerprint != a.Local[0] || b.Seats[0].Fingerprint != b.Local[0] {
		t.Fatal("expected a changed first bot while keeping its reporting role")
	}
	for i := range a.Local {
		chair := slices.Index(a.Tables[0].Bots, a.Local[i])
		if chair < 0 || b.Tables[0].Bots[chair] != b.Local[i] {
			t.Fatalf("listed position %d changed chair: %v vs %v", i, a.Tables[0].Bots, b.Tables[0].Bots)
		}
	}
	if x, y := cards(a), cards(b); x != y || strings.Count(x, "|") != 7 {
		t.Fatalf("paired challenger cards: %q vs %q", x, y)
	}
	if c := run("9", original); slices.Equal(a.Tables[0].Bots, c.Tables[0].Bots) {
		t.Fatal("different fixed seeds still seated the same positions")
	}
	if fixed := run("8", original, "--fixed-seats"); !slices.Equal(fixed.Tables[0].Bots, fixed.Local) || slices.Equal(a.Tables[0].Bots, a.Local) {
		t.Fatalf("default %v; preserved %v; listed %v", a.Tables[0].Bots, fixed.Tables[0].Bots, fixed.Local)
	}
}

// Reports join on fingerprint, not on a run's display name for that bot.
func TestTableLabelsAcrossReports(t *testing.T) {
	t.Parallel()
	s, _, _, env := leagueSetup(t)
	args := versions(t, 6)
	playTable := func(files []string, seed string) report.Results {
		t.Helper()
		code, out, errw := env.botpoker(append([]string{"table", "--json", "--hands", "15", "--seed", seed}, files...)...)
		var r report.Results
		if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil {
			t.Fatalf("table exit %d: %v, %s", code, err, errw)
		}
		return r
	}
	old := playTable(bot(args, 0), "11")
	new := playTable(args, "12")
	if old.Challenger != new.Challenger || old.Seats[0].Label != "mybot" || new.Seats[0].Label != "v1" {
		t.Fatalf("old %v; new %v", old.Seats[0], new.Seats[0])
	}
	oldName := filepath.Base(filepath.Dir(old.ResultsPath))
	newName := filepath.Base(filepath.Dir(new.ResultsPath))
	if code, out, errw := env.botpoker("report", oldName); code != exitOK || !strings.Contains(out, "Your bot mybot (") {
		t.Fatalf("old run by name: %d %s %s", code, out, errw)
	}
	code, out, errw := env.botpoker("report", "--json", oldName, newName)
	var joined struct {
		Result struct{ Hands int }
		Runs   []json.RawMessage
	}
	if err := json.Unmarshal([]byte(out), &joined); code != exitOK || err != nil || joined.Result.Hands != 30 || len(joined.Runs) != 2 {
		t.Fatalf("joined report: %d %v %+v %s", code, err, joined, errw)
	}
	// Force a mixed-table name collision without depending on draw order.
	s.mu.Lock()
	for fp, b := range s.bots {
		b.entry.Name = "mybot"
		s.bots[fp] = b
	}
	s.mu.Unlock()
	mixed := playTable(bot(args, 0), "13")
	if mixed.Seats[0].Label != "data" || mixed.Challenger != old.Challenger {
		t.Fatalf("mixed challenger: %+v", mixed.Seats[0])
	}
	for _, seat := range mixed.Seats[1:] {
		if seat.Label != "mybot" || seat.Version != "1.0.0" {
			t.Fatalf("published seat renamed: %+v", seat)
		}
	}
	if code, _, errw := env.botpoker(append(append([]string{"table"}, bot(args, 0)...), bot(args, 0)...)...); code != exitUsage || !strings.Contains(errw, "same bot (fingerprint") {
		t.Fatalf("duplicate seat: %d %s", code, errw)
	}
}
