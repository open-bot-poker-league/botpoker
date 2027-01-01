package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// fishPool is a stand-in server's pool of Starter Bots: Perch n times,
// each with its own small data file so each has its own fingerprint; the
// fish numbered in junk have a module that is not wasm.
type fishPool struct {
	mu        sync.Mutex
	entries   []client.Entry
	wasms     map[string][]byte // by fingerprint
	tars      map[string][]byte
	downloads int
	gone      map[string]bool // retired, files removed: 410
}

func newFishPool(t *testing.T, path string, n int, junk ...int) *fishPool {
	t.Helper()
	wasm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := &fishPool{wasms: map[string][]byte{}, tars: map[string][]byte{}}
	for i := range n {
		w := wasm
		if slices.Contains(junk, i) {
			w = []byte("not wasm")
		}
		wasmFile := filepath.Join(t.TempDir(), "bot.wasm")
		os.WriteFile(wasmFile, w, 0o644)
		name := fmt.Sprintf("Fish%d", i+1)
		data := t.TempDir()
		os.WriteFile(filepath.Join(data, "name.txt"), []byte(name), 0o644)
		print, err := fingerprint.Dir(wasmFile, data)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		tw.WriteHeader(&tar.Header{Name: "name.txt", Mode: 0o644, Size: int64(len(name)), Typeflag: tar.TypeReg})
		tw.Write([]byte(name))
		tw.Close()
		p.tars[print.Hex], p.wasms[print.Hex] = b.Bytes(), w
		p.entries = append(p.entries, client.Entry{Fingerprint: print.Hex, Name: name, Version: "1", Coach: "house",
			PublishedAt: time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC), WasmBytes: print.WasmBytes, DataBytes: print.DataBytes, Beginner: true})
	}
	return p
}

func (p *fishPool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.URL.Path == "/v1/pool" {
		json.NewEncoder(w).Encode(p.entries)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/bots/"), "/")
	tb, ok := p.tars[parts[0]]
	if !ok || len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	if p.gone[parts[0]] {
		w.WriteHeader(http.StatusGone)
		fmt.Fprint(w, `{"error":"bot x was retired, and its files are no longer kept"}`)
		return
	}
	p.downloads++
	switch parts[1] {
	case "wasm":
		w.Write(p.wasms[parts[0]])
	case "data.tar":
		w.Write(tb)
	default:
		http.NotFound(w, r)
	}
}

// starterSetup starts a stand-in server with n Starter Bots and points
// botpoker's home and server at it.
func starterSetup(t *testing.T, n int, junk ...int) (*fishPool, string, testEnv) {
	t.Helper()
	return starterOf(t, bots(t)["six"], n, junk...)
}

// starterOf is starterSetup with copies of the bot at path.
func starterOf(t *testing.T, path string, n int, junk ...int) (*fishPool, string, testEnv) {
	t.Helper()
	p := newFishPool(t, path, n, junk...)
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	home := filepath.Join(t.TempDir(), "home")
	return p, home, testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

// A run fetches the six, plays six tables, writes session.sqlite, run.log
// and results.json, records the run, and prints the results.json object
// with --json. A second run uses the bots it kept.
func TestStarter(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	p, home, env := starterSetup(t, 6)
	code, out, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60", "--seed", "3", "--json")
	if code != exitOK {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.Hands != 60 || r.Seed != 3 || len(r.Seats) != 7 || len(r.Tables) != 6 || r.Kind != state.Beginner {
		t.Fatalf("results %+v", r)
	}
	if r.Fuel == nil || r.Fuel.Decisions < 60 {
		t.Fatalf("challenger fuel: %+v", r.Fuel)
	}
	if s := r.Scores; s.Hands != 60 || len(s.Tables) != 6 || s.Rank.Tables != 6 {
		t.Fatalf("scores %+v", s)
	}
	moved := false
	for i, tb := range r.Tables {
		chair := slices.Index(tb.Bots, r.Challenger)
		if tb.Hands != 10 || len(tb.Bots) != play.Seats || chair < 0 {
			t.Fatalf("table %d: bad seating: %+v", i+1, tb)
		}
		moved = moved || chair != 0
		for _, fp := range tb.Bots {
			if fp == p.entries[i].Fingerprint {
				t.Errorf("table %d seats %s, the bot it leaves out", i+1, p.entries[i].Name)
			}
		}
	}
	if !moved {
		t.Fatal("starter kept the challenger in chair zero on every table")
	}
	for _, f := range []string{r.DBPath, r.ResultsPath, r.LogPath} {
		if !filepath.IsAbs(f) {
			t.Errorf("%s is not absolute", f)
		}
		if _, err := os.Stat(f); err != nil {
			t.Error(err)
		}
	}
	summary, page := filepath.Join(filepath.Dir(r.ResultsPath), "summary.md"), filepath.Join(filepath.Dir(r.ResultsPath), "report.html")
	var printed, saved map[string]any
	b, _ := os.ReadFile(r.ResultsPath)
	if err := errors.Join(json.Unmarshal([]byte(out), &printed), json.Unmarshal(b, &saved)); err != nil {
		t.Fatal(err)
	}
	if saved["summary_path"], saved["html_path"] = summary, page; !reflect.DeepEqual(printed, saved) {
		t.Errorf("--json printed %s\nnot results.json and the paths of the summary and the page: %s", out, b)
	}
	for _, f := range []string{summary, page} {
		if _, err := os.Stat(f); err != nil {
			t.Error(err)
		}
	}
	if b, _ := os.ReadFile(r.LogPath); !strings.Contains(string(b), "table 6: ") || !strings.Contains(string(b), "vs the six Starter Bots: 60 hands, 6 tables") {
		t.Errorf("run.log:\n%s", b)
	}
	if !strings.Contains(errw, "table 1: ") {
		t.Errorf("with --json the run log is on stderr:\n%s", errw)
	}
	for _, e := range p.entries {
		if _, err := os.Stat(filepath.Join(home, "bots", e.Fingerprint, "bot.wasm")); err != nil {
			t.Errorf("%s is not kept: %v", e.Name, err)
		}
	}
	downloads := p.downloads
	if code, out, errw := env.botpoker("starter", bots(t)["six"], "--hands", "6"); code != exitOK || !strings.Contains(out, "Your bot") {
		t.Fatalf("second run: %d\n%s\n%s", code, out, errw)
	}
	if p.downloads != downloads {
		t.Errorf("the second run downloaded %d files again", p.downloads-downloads)
	}
}

// A Starter Bot as the challenger does not meet itself: it plays the
// other five at one table, and the run log says so.
func TestStarterChallengerIsAStarterBot(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	p, _, env := starterSetup(t, 6)
	me := p.entries[2]
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "name.txt"), []byte(me.Name), 0o644)
	code, out, errw := env.botpoker("starter", bots(t)["six"], "--data", data, "--hands", "60", "--seed", "3", "--json")
	if code != exitOK {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.Challenger != me.Fingerprint || r.Hands != 60 || len(r.Tables) != 1 || len(r.Defenders) != 5 || slices.Contains(r.Defenders, me.Fingerprint) {
		t.Fatalf("results %+v", r)
	}
	if tb := r.Tables[0]; tb.Hands != 60 || len(tb.Bots) != 6 || !slices.Contains(tb.Bots, me.Fingerprint) {
		t.Fatalf("table %+v", tb)
	}
	for _, want := range []string{"your bot is the Starter Bot Fish3: it plays the other five, at one table",
		"vs the other five Starter Bots, 60 hands at one table", "table 1: "} {
		if !strings.Contains(errw, want) {
			t.Errorf("the run log does not say %q:\n%s", want, errw)
		}
	}
}

// Five marked bots fill every table; an unmarked sixth pool entry is not
// a Starter Bot. The same seed repeats the seating and the results.
func TestStarterFive(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	p, _, env := starterSetup(t, 6)
	p.mu.Lock()
	p.entries[5].Beginner = false
	p.mu.Unlock()
	var want []string
	for _, e := range p.entries[:5] {
		want = append(want, e.Fingerprint)
	}
	var rs [2]report.Results
	for i := range rs {
		code, out, errw := env.botpoker("starter", bots(t)["six"], "--hands", "61", "--seed", "8", "--json")
		if code != exitOK {
			t.Fatalf("run %d: %d\n%s\n%s", i+1, code, out, errw)
		}
		if !strings.Contains(errw, "vs the five Starter Bots, 61 hands at 6 tables") {
			t.Fatalf("run log:\n%s", errw)
		}
		if err := json.Unmarshal([]byte(out), &rs[i]); err != nil {
			t.Fatal(err)
		}
	}
	r := rs[0]
	if r.Kind != state.Beginner || r.Hands != 61 || r.Seed != 8 || len(r.Tables) != 6 || !slices.Equal(slices.Sorted(slices.Values(r.Defenders)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("results %+v", r)
	}
	lineup := append(slices.Clone(want), r.Challenger)
	slices.Sort(lineup)
	var moved bool
	for i, tb := range r.Tables {
		hands := 10
		if i == 0 {
			hands++
		}
		if tb.Table != i+1 || tb.Hands != hands || !slices.Equal(slices.Sorted(slices.Values(tb.Bots)), lineup) {
			t.Fatalf("table %d: %+v", i+1, tb)
		}
		moved = moved || slices.Index(tb.Bots, r.Challenger) != slices.Index(r.Tables[0].Bots, r.Challenger)
	}
	if !moved {
		t.Fatal("the challenger's seat did not change between tables")
	}
	if !reflect.DeepEqual(r.Tables, rs[1].Tables) || !reflect.DeepEqual(r.Seats, rs[1].Seats) || !reflect.DeepEqual(r.Scores, rs[1].Scores) {
		t.Fatal("same seed did not repeat tables, seats and scores")
	}
	code, out, errw := env.botpoker("report", filepath.Dir(r.ResultsPath))
	if code != exitOK || !strings.Contains(out, "vs the five Starter Bots: 61 hands, 6 tables") {
		t.Fatalf("report: %d\n%s\n%s", code, out, errw)
	}
}

func TestStarterFiveRejectsAStarterBotAsChallenger(t *testing.T) {
	t.Parallel()
	p, home, env := starterSetup(t, 5)
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "name.txt"), []byte(p.entries[2].Name), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errw := env.botpoker("starter", bots(t)["six"], "--data", data, "--hands", "60", "--json")
	if code != exitUsage || out != "" || !strings.Contains(errw, "this is the Starter Bot Fish3 itself, and only four others are left to play it. Change it first, or play another bot") {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	runs, err := os.ReadDir(filepath.Join(home, "runs"))
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs: %v, %v", runs, err)
	}
}

// One seed deals the same run: the same result for the same bot.
func TestStarterSeedReplays(t *testing.T) {
	t.Parallel()
	_, _, env := starterSetup(t, 6)
	var rs [2]report.Results
	for i := range rs {
		code, out, errw := env.botpoker("starter", bots(t)["six"], "--hands", "120", "--seed", "8", "--json")
		if code != exitOK {
			t.Fatalf("%d\n%s", code, errw)
		}
		json.Unmarshal([]byte(out), &rs[i])
	}
	if !reflect.DeepEqual(rs[0].Seats, rs[1].Seats) {
		t.Errorf("%+v\nthen\n%+v", rs[0].Seats, rs[1].Seats)
	}
}

// An unsupported count is the server's problem: exit 3, naming the count.
func TestStarterPoolCount(t *testing.T) {
	t.Parallel()
	for _, n := range []int{4, 7} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			_, _, env := starterSetup(t, n)
			code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60")
			if code != exitNetwork || !strings.Contains(errw, fmt.Sprintf("names %d Starter Bots, not 5 or 6", n)) || strings.Contains(errw, "running?") {
				t.Fatalf("%d\n%s", code, errw)
			}
		})
	}
}

// A Starter Bot retired after the pool was listed (its files gone, 410)
// is said to be that, exit 3, not a server that can't be reached.
func TestStarterWhenAStarterBotWasRetired(t *testing.T) {
	t.Parallel()
	p, _, env := starterSetup(t, 6)
	p.gone = map[string]bool{p.entries[2].Fingerprint: true}
	code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60")
	if code != exitNetwork || !strings.Contains(errw, "the Starter Bot Fish3 1 ("+fingerprint.Short(p.entries[2].Fingerprint)+") was retired on the server after it listed it") ||
		strings.Contains(errw, "running?") {
		t.Fatalf("%d\n%s", code, errw)
	}
}

// A server that can't be reached is exit 3.
func TestStarterUnreachable(t *testing.T) {
	t.Parallel()
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: "http://127.0.0.1:1"}
	code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60")
	if code != exitNetwork || !strings.Contains(errw, "Is the server at") {
		t.Fatalf("%d\n%s", code, errw)
	}
}

// A coach's bot that stops is exit 1, with the results written.
func TestStarterBotFault(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	_, home, env := starterSetup(t, 6)
	code, out, errw := env.botpoker("starter", bots(t)["overfuel"], "--hands", "600", "--json")
	if code != exitBot {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	var r report.Results
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Stopped != "fault" || r.Seats[0].Fault == "" {
		t.Fatalf("%+v %v", r, err)
	}
	if !strings.HasPrefix(r.DBPath, home) {
		t.Errorf("db %s", r.DBPath)
	}
}

// Usage mistakes are exit 2: no bot, a bot that isn't there, too few hands.
func TestStarterUsage(t *testing.T) {
	t.Parallel()
	_, _, env := starterSetup(t, 6)
	for _, args := range [][]string{
		{"starter"},
		{"starter", filepath.Join(t.TempDir(), "none.wasm")},
		{"starter", bots(t)["six"], "--hands", "5"},
		{"starter", bots(t)["six"], "--nope"},
	} {
		if code, _, errw := env.botpoker(args...); code != exitUsage {
			t.Errorf("%q: %d\n%s", args, code, errw)
		}
	}
	if code, out, _ := env.botpoker("starter", "-h"); code != exitOK || !strings.Contains(out, "usage: botpoker starter") {
		t.Errorf("-h: %d\n%s", code, out)
	}
}

// A Starter Bot that can't be seated is the server's problem, exit 3; the
// coach's bot that can't be is exit 1. Each names the bot.
func TestStarterSeatErrors(t *testing.T) {
	t.Parallel()
	p, _, env := starterSetup(t, 6, 2)
	code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60")
	if code != exitNetwork || !strings.Contains(errw, "play: "+p.entries[2].Name+": ") || strings.Contains(errw, "running?") {
		t.Errorf("a junk Starter Bot: %d\n%s", code, errw)
	}
	junk := filepath.Join(t.TempDir(), "mine.wasm")
	os.WriteFile(junk, []byte("not wasm"), 0o644)
	_, _, env = starterSetup(t, 6)
	if code, _, errw := env.botpoker("starter", junk, "--hands", "60"); code != exitBot || !strings.Contains(errw, "play: mine: ") {
		t.Errorf("a junk coach's bot: %d\n%s", code, errw)
	}
}

// A coach's bot that fails as it loads is loaded once, not at every table:
// exit 1, its reason, and no empty table of results.
func TestStarterBotThatDoesNotStart(t *testing.T) {
	t.Parallel()
	_, _, env := starterSetup(t, 6)
	code, out, errw := env.botpoker("starter", bots(t)["nostart"], "--hands", "60")
	if code != exitBot || !strings.Contains(errw, "your bot would not load, so nothing was played") || !strings.Contains(errw, "no table file") {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	if strings.Count(out, "did not start") != 1 || strings.Contains(out, "table 2") || strings.Contains(out, "bb/100") {
		t.Errorf("log:\n%s", out)
	}
}

// A folder given as the wasm, or a file as --data, is a usage error.
func TestStarterPathsAreUsage(t *testing.T) {
	t.Parallel()
	_, _, env := starterSetup(t, 6)
	wasm := bots(t)["six"]
	for _, args := range [][]string{{t.TempDir()}, {wasm, "--data", wasm}} {
		if code, _, errw := env.botpoker(append([]string{"starter"}, args...)...); code != exitUsage {
			t.Errorf("%q: %d\n%s", args, code, errw)
		}
	}
}

// Ctrl-C while the pool downloads exits 130, not "the server is down".
func TestStarterInterruptedFetchingThePool(t *testing.T) {
	canPressCtrlC(t)
	asked := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-r.Context().Done()
	}))
	t.Cleanup(slow.Close)
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: slow.URL}
	go func() {
		<-asked
		pressCtrlC()
	}()
	code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "60")
	if code != exitInterrupted || !strings.Contains(errw, "stopped by Ctrl-C") || strings.Contains(errw, "reached") {
		t.Fatalf("exit %d: %s", code, errw)
	}
}
