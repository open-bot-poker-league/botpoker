package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/shellword"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// The session's tables are the ones played: each table's seed and seats
// as issued, every hand, each uploaded as it ends with each chair's
// result and each hand's nets; results.json and session.sqlite say so.
func TestLeaguePlaysTheIssuedTables(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	s.handsAt = map[int]int{2: 30}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errw)
	}
	sess := s.issuedSession(t)
	got := s.counted()
	if len(got) != 3 || len(s.uploads) != 3 || s.open != nil || len(s.abandons) != 0 {
		t.Fatalf("%d counted, %d uploads, abandons %v", len(got), len(s.uploads), s.abandons)
	}
	if r.Session != sess.ID || r.Seed != 0 || r.Hands != 110 || len(r.Tables) != 3 || r.Challenger != mine.entry.Fingerprint ||
		!slices.Equal(r.Defenders, sess.Defenders) || r.Scores.Hands != 110 {
		t.Fatalf("results %+v", r)
	}
	for _, tk := range sess.Tables {
		u, rt := got[tk.N], r.Tables[tk.N-1]
		if rt.Table != tk.N || rt.Seed != tk.Seed || rt.Hands != tk.Hands || !rt.Uploaded || !slices.Equal(rt.Bots, tk.Seats) {
			t.Fatalf("table %d: %+v, ticket %+v", tk.N, rt, tk)
		}
		if u.Hands != tk.Hands || len(u.Nets) != tk.Hands || len(u.Seats) != 6 || len(u.Digest) != 64 || u.SDKVersion != sdk.Version || u.BotpokerVersion != sdk.Version {
			t.Fatalf("table %d's upload: %d hands, %d nets, %d seats, digest %q", tk.N, u.Hands, len(u.Nets), len(u.Seats), u.Digest)
		}
		for c, seat := range u.Seats {
			var chips int64
			for _, row := range u.Nets {
				chips += int64(row[c])
			}
			if seat.Fingerprint != tk.Seats[c] || seat.Chips != chips || seat.BotHands != tk.Hands || seat.Fault != "" || seat.FaultHand != 0 || seat.FaultKind != "" {
				t.Fatalf("table %d chair %d: %+v, column %d", tk.N, c, seat, chips)
			}
		}
	}
	if n := countRows(t, r.DBPath, "SELECT count(*) FROM session WHERE closed = 1 AND id = '"+sess.ID+"'"); n != 1 {
		t.Error("session.sqlite's session isn't closed")
	}
	if n := countRows(t, r.DBPath, "SELECT count(DISTINCT table_no) FROM hands"); n != 3 {
		t.Errorf("hands at %d tables", n)
	}
	for _, want := range []string{"Session " + sess.ID + " for mine 1.0.0: 3 tables, open until ", "Table 2: sent.", "is over: all 3 tables count.", "Tables uploaded: 3 of 3"} {
		if !strings.Contains(errw, want) {
			t.Errorf("no %q in the log:\n%s", want, errw)
		}
	}
}

// countRows is a query's one number, from a hand database.
func countRows(t *testing.T, path, q string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// A botpoker folder whose name holds '?', '#' or "%23" keeps the run's
// hands at the db_path results.json names, and nowhere else.
func TestLeagueWithURICharactersInTheHome(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	for _, name := range []string{"a?b", "a#b", "a%23b"} {
		s, mine, _, env := leagueSetup(t)
		s.tables, s.hands = 1, 30
		parent := t.TempDir()
		home := filepath.Join(parent, name)
		env[state.HomeEnv] = home
		saveSignIn(t, home, s.acc.base, s.acc.signIn(t, "c"), "c")
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitOK {
			t.Fatalf("%s: exit %d: %s", name, code, errw)
		}
		if !strings.HasPrefix(r.DBPath, home+string(filepath.Separator)) || r.Scores.Hands != 30 {
			t.Fatalf("%s: db_path %s, scores of %d hands", name, r.DBPath, r.Scores.Hands)
		}
		if fi, err := os.Stat(r.DBPath); err != nil || fi.Size() == 0 {
			t.Fatalf("%s: %v", name, err)
		}
		if es, _ := os.ReadDir(parent); len(es) != 1 || es[0].Name() != name {
			t.Errorf("%s: %s holds %v", name, parent, es)
		}
	}
}

// A league session plays the signed-in coach's own bots: another coach's
// is refused before a session is asked for, and one's own session is
// asked for and uploaded signed in.
func TestLeaguePlaysOnlyYourOwnBotsAndUploadsSignedIn(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, home, env := leagueSetup(t)
	s.tables = 1
	theirs := s.addAs(t, "Bea", "theirs", bots(t)["six"])
	code, _, errw := env.botpoker("league", theirs.wasm, "--data", theirs.data)
	if code != exitUsage || !strings.Contains(errw, "not by the coach you are signed in as") || s.issued != 0 {
		t.Fatalf("another coach's bot: %d %q, %d issued", code, errw, s.issued)
	}
	code, _, errw = env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitOK || len(s.counted()) != 1 {
		t.Fatalf("my bot: %d %q", code, errw)
	}
	tok := loadCreds(t, home)[s.acc.base].Token
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	for _, want := range []string{"/v1/sessions Bearer " + tok, "/v1/sessions/" + s.lastIssued.ID + "/tables/1 Bearer " + tok} {
		if !slices.Contains(s.acc.authorized, want) {
			t.Errorf("no signed-in %s in %q", want, s.acc.authorized)
		}
	}
}

func TestLeagueRefusesAnUnpublishedBot(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	other := filepath.Join(t.TempDir(), "other data")
	os.Mkdir(other, 0o755)
	os.WriteFile(filepath.Join(other, "x"), []byte("not published"), 0o644)
	code, _, errw := env.botpoker("league", mine.wasm, "--data", other)
	if code != exitUsage || !strings.Contains(errw, "is not published") || !strings.Contains(errw, "botpoker publish "+shellword.Quote(mine.wasm)+" --name N --version V --data "+shellword.Quote(other)) {
		t.Fatalf("%d %q", code, errw)
	}
	if s.issued != 0 {
		t.Fatal("a session was issued")
	}
}

// A bot the coach has retired is out of the pool: league says so, and
// does not send the coach to publish it, which the server would refuse.
// The coach's own list decides: the pool is read first, so a retire that
// lands between the two reads leaves the bot in the pool listing league
// holds, and it is still refused before a session is asked for. A retire
// after both reads is the server's to refuse (its 409), said the same way.
func TestLeagueRefusesARetiredBot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		listed bool // the pool listing still has the bot
		server bool // only the server knows
	}{
		{"out of the pool listing", false, false},
		{"still in the pool listing", true, false},
		{"retired as the session is asked for", true, true},
	} {
		s, mine, _, env := leagueOf(t, must(smallBot()))
		if !c.listed {
			s.mu.Lock()
			delete(s.bots, mine.entry.Fingerprint)
			s.mu.Unlock()
		}
		if c.server {
			s.refuse = func() (int, string) { return 409, `{"error":"that bot is retired","retired":true}` }
		} else {
			s.acc.mu.Lock()
			s.acc.owned["c"][0].Active = false
			s.acc.mu.Unlock()
		}
		code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
		if code != exitUsage || out != "" || !strings.Contains(errw, "is retired: \"mine\" 1.0.0 is out of the pool on "+s.acc.base) || strings.Contains(errw, "botpoker publish") {
			t.Errorf("%s: %d\n%s\n%s", c.name, code, out, errw)
		}
		if s.issued != 0 {
			t.Errorf("%s: a session was issued", c.name)
		}
	}
}

// Your bot faulting at a table does not end it: a stand-in plays its
// chair to the end, the table is uploaded with the fault, and the exit
// is the bot's (1).
func TestLeagueYourBotFaults(t *testing.T) {
	t.Parallel()
	s, _, _, env := leagueSetup(t)
	s.tables, s.hands = 2, 200
	bad := s.addAs(t, "c", "exits", exitingBot(t))
	code, r, errw := leagueRun(t, env, bad.wasm, "--data", bad.data)
	if code != exitBot {
		t.Fatalf("exit %d: %s", code, errw)
	}
	got := s.counted()
	if len(got) != 2 || r.Hands != 400 || r.Seats[0].Fault == "" || r.Seats[0].Hands >= 400 || r.Scores.Hands != r.Seats[0].Hands {
		t.Fatalf("%d counted; results %+v", len(got), r.Seats[0])
	}
	for n, u := range got {
		me := u.Seats[0]
		if len(u.Nets) != 200 || me.Fault == "" || me.FaultKind != "exit" || me.BotHands < 1 || me.BotHands >= 200 || me.FaultHand != me.BotHands {
			t.Fatalf("table %d: %d nets, challenger %+v", n, len(u.Nets), me)
		}
	}
	if h := r.Seats[0].Health; h == nil || len(h.Stops) != 2 || h.Stops[0].Table != 1 || h.Stops[0].Kind != "exit" {
		t.Fatalf("health %+v", h)
	}
	if !strings.Contains(errw, "Your bot stopped at 2 of 2 tables. From there a stand-in") || !strings.Contains(errw, "to the table's end") {
		t.Fatalf("log:\n%s", errw)
	}
}

// A defender that faults stands up for a stand-in: every table plays and
// is uploaded with the defender's fault, and the exit is 0.
func TestLeagueADefenderFaults(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	s.tables, s.hands = 2, 200
	bad := s.add(t, "exits", exitingBot(t))
	s.defenders = []string{bad.entry.Fingerprint}
	for fp := range s.bots {
		if len(s.defenders) < 5 && fp != bad.entry.Fingerprint && fp != mine.entry.Fingerprint {
			s.defenders = append(s.defenders, fp)
		}
	}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitOK || len(s.counted()) != 2 || r.Hands != 400 || r.Seats[0].Hands != 400 {
		t.Fatalf("exit %d, %d counted: %s", code, len(s.counted()), errw)
	}
	if h := r.Seats[0].Health; h == nil || h.Decisions == 0 || h.Errors+h.Illegal+len(h.Stops) != 0 || strings.Contains(errw, "Your bot stopped") || !strings.Contains(errw, "Fault, exits 1.0.0: ") {
		t.Fatalf("a defender's fault put on your bot: %+v\n%s", h, errw)
	}
	for n, u := range s.counted() {
		c := slices.Index(s.issuedSession(t).Tables[n-1].Seats, bad.entry.Fingerprint)
		if f := u.Seats[c]; f.FaultKind != "exit" || f.FaultHand != f.BotHands || f.BotHands >= 200 {
			t.Fatalf("table %d: the defender's seat %+v", n, f)
		}
		for c, seat := range u.Seats { // a chair's chips are its bot's and its stand-in's
			var sum int64
			for _, row := range u.Nets {
				sum += int64(row[c])
			}
			if seat.Chips != sum {
				t.Fatalf("table %d chair %d: chips %d, its hands' nets %d", n, c, seat.Chips, sum)
			}
		}
	}
}

// growing is a bot that has 25 MiB of memory and takes as much again at its
// first decision, or stops if it can't.
func growing(t *testing.T) string {
	t.Helper()
	mod, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 400) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(if (i32.eq (memory.size) (i32.const 400)) (then
				(if (i32.eq (memory.grow (i32.const 400)) (i32.const -1)) (then unreachable))))
			(i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "growing.wasm")
	if err := os.WriteFile(p, mod, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Each bot plays with the memory that its peak in the session allows, the
// coach's own too, and with a whole seat's if it has none.
func TestLeagueGivesEachBotItsMemory(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	for _, measured := range []bool{false, true} {
		s, _, _, env := leagueSetup(t)
		s.tables = 2
		mine, theirs := s.addAs(t, "c", "grows", growing(t)), s.add(t, "grows too", growing(t))
		s.defenders = []string{theirs.entry.Fingerprint}
		for fp, b := range s.bots {
			if len(s.defenders) < 5 && fp != theirs.entry.Fingerprint && b.entry.Coach != "c" {
				s.defenders = append(s.defenders, fp)
			}
		}
		want := ""
		if measured {
			s.peaks = map[string]int64{mine.entry.Fingerprint: 400 << 16, theirs.entry.Fingerprint: 400 << 16}
			want = "memory"
		}
		_, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if len(s.counted()) != 2 {
			t.Fatalf("%d counted: %s", len(s.counted()), errw)
		}
		for n, u := range s.counted() {
			for c, fp := range s.issuedSession(t).Tables[n-1].Seats {
				k := u.Seats[c].FaultKind
				if grows := fp == mine.entry.Fingerprint || fp == theirs.entry.Fingerprint; grows && k != want || !grows && k != "" {
					t.Errorf("measured %v, table %d, chair %d: %q; %+v", measured, n, c, k, r.Seats)
				}
			}
		}
	}
}

// A computer with no memory for the next table plays no more of them. No
// bot is blamed, and the coach is told what to do.
func TestLeagueWithoutTheMemory(t *testing.T) {
	testtier.Push(t)
	s, mine, _, env := leagueSetup(t)
	s.peaks = map[string]int64{}
	for fp := range s.bots {
		s.peaks[fp] = 1 << 16 // 32 MiB is the least a bot gets
	}
	var free atomic.Uint64
	free.Store(700 << 20) // for the first table: 7 x 32 MiB, and six processes
	defer func(f func() (room.Memory, error)) { freeMemory = f }(freeMemory)
	freeMemory = func() (room.Memory, error) {
		m := room.Memory{Free: free.Load(), Total: 4 << 30}
		free.CompareAndSwap(700<<20, 699<<20) // too little for a second beside it
		return m, nil
	}
	s.posted = func(int) { free.Store(1 << 20) }
	s.hands = 400 // the upload is there before the next table is
	s.handsAt = map[int]int{1: 40}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitLocal || r.Stopped != "memory" || !r.Tables[0].Uploaded {
		t.Fatalf("exit %d, stopped %q, %+v: %s", code, r.Stopped, r.Tables, errw)
	}
	last := r.Tables[2]
	if last.Uploaded || last.State != report.Waiting {
		t.Errorf("table 3: %+v", last)
	}
	for _, s := range r.Seats {
		if s.Fault != "" {
			t.Errorf("%s: %s", s.Label, s.Fault)
		}
	}
	if !strings.Contains(errw, "not enough memory: the next table may need ") || !strings.Contains(errw, " and this computer has 0.0 GB free. No bot is to blame. Close other programs") {
		t.Errorf("log:\n%s", errw)
	}
}

// Ctrl-C while the pool downloads: 130, not "the server is down".
func TestLeagueInterruptedFetchingThePool(t *testing.T) {
	canPressCtrlC(t)
	_, mine, home, env := leagueSetup(t)
	asked := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-r.Context().Done()
	}))
	t.Cleanup(slow.Close)
	saveSignIn(t, home, slow.URL, someToken(t), "Ada")
	env[config.ServerEnv] = slow.URL
	go func() {
		<-asked
		pressCtrlC()
	}()
	code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitInterrupted || !strings.Contains(errw, "stopped by Ctrl-C") || strings.Contains(errw, "reached") {
		t.Fatalf("exit %d: %s", code, errw)
	}
}

// Ctrl-C mid-session: no table starts after it, those under way stop, and
// nothing is given up: what was uploaded stays so, and the rest waits for the
// next run. results.json says which table is which, and the exit is 130.
func TestLeagueCtrlCKeepsTheSession(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	canPressCtrlC(t)
	s, mine, _, env := leagueOf(t, must(smallBot()))
	s.tables, s.hands = 4, 10000000
	s.handsAt = map[int]int{1: 20}
	s.posted = func(n int) {
		if n == 1 {
			pressCtrlC()
		}
	}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitInterrupted || r.Stopped != "cancelled" {
		t.Fatalf("exit %d, stopped %q: %s", code, r.Stopped, errw)
	}
	got := s.counted()
	if _, ok := got[1]; !ok || len(got) != 1 || len(s.abandons) != 0 || s.open == nil {
		t.Fatalf("counted %d, abandons %v", len(got), s.abandons)
	}
	if !r.Tables[0].Uploaded {
		t.Fatalf("table 1: %+v", r.Tables[0])
	}
	for _, tb := range r.Tables[1:] {
		if tb.Uploaded || tb.State != report.Waiting {
			t.Fatalf("table %d: %+v", tb.Table, tb)
		}
	}
	for _, want := range []string{"stopped by Ctrl-C. Every hand played is saved. To go on: botpoker resume --server " + env[config.ServerEnv] + "\n"} {
		if !strings.Contains(errw, want) {
			t.Errorf("log lacks %q:\n%s", want, errw)
		}
	}
}

// bigBot is a module that needs 1000 pages of memory to load.
func bigBot(t *testing.T) string {
	t.Helper()
	mod, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 1000) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	wasm := filepath.Join(t.TempDir(), "big.wasm")
	if err := os.WriteFile(wasm, mod, 0o600); err != nil {
		t.Fatal(err)
	}
	return wasm
}

// The coach's bot is checked with the memory that a session will allow it,
// before one is asked for: a bot that can't load in it loses no tables.
func TestLeagueChecksYourBotInItsMemory(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	wasm := bigBot(t)
	for peak, want := range map[int64]int{1 << 16: exitBot, 1000 << 16: exitOK} {
		s, _, _, env := leagueSetup(t)
		mine := s.addAs(t, "c", "big", wasm)
		s.peaks = map[string]int64{mine.entry.Fingerprint: peak}
		mine.entry.MemoryPeak = peak
		s.mu.Lock()
		s.bots[mine.entry.Fingerprint] = mine
		s.mu.Unlock()
		code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
		if code != want {
			t.Fatalf("a peak of %d: exit %d\n%s", peak, code, errw)
		}
		if want == exitOK {
			continue
		}
		var e answer
		if err := json.Unmarshal([]byte(out), &e); err != nil || s.issued != 0 || !strings.Contains(e.Error, "would not load with the 32 MiB of memory it may use in a league session") ||
			!strings.Contains(e.Error, "The same files can't be published again") || !strings.Contains(e.Error, "memory minimum") {
			t.Errorf("%v, %d issued\n%s\n%s", err, s.issued, out, errw)
		}
	}
}

// Your bot is checked before a session is asked for: one that won't load
// here exits 1 with no session issued.
func TestLeagueChecksYourBotBeforeTheSession(t *testing.T) {
	t.Parallel()
	s, _, _, env := leagueSetup(t)
	junk := filepath.Join(t.TempDir(), "junk.wasm")
	if err := os.WriteFile(junk, []byte("not a module"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := s.addAs(t, "c", "junk", junk)
	code, out, errw := env.botpoker("league", bad.wasm, "--data", bad.data, "--json")
	var e answer
	if err := json.Unmarshal([]byte(out), &e); err != nil || code != exitBot || s.issued != 0 || !strings.Contains(e.Error, "your bot would not load on this computer, so no session was asked for") {
		t.Fatalf("exit %d, %d issued, %v: %s", code, s.issued, err, errw)
	}
}

// seating makes the session seat the bot fp and four others of other coaches.
func (s *leagueServer) seating(fp string, mine leagueBot) {
	s.defenders = []string{fp}
	for other, b := range s.bots {
		if len(s.defenders) < 5 && other != fp && b.entry.Coach != mine.entry.Coach {
			s.defenders = append(s.defenders, other)
		}
	}
}

// A defender that won't load, by its own doing, sits out: a stand-in plays
// its chair at every table, the tables are uploaded with its fault, "not
// loaded" unless it stopped as it started, and the log says so.
func TestLeagueADefenderThatDoesNotLoadSitsOut(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	for how, kind := range map[string]arena.FaultKind{"junk": play.FaultNotLoaded, "nostart": arena.FaultStart} {
		s, mine, _, env := leagueSetup(t)
		s.tables = 2
		var bad leagueBot
		if how == "junk" {
			bad = s.junkBots(t, 1)[0]
		} else {
			bad = s.add(t, "nostart", bots(t)["nostart"])
		}
		s.seating(bad.entry.Fingerprint, mine)
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitOK || len(s.counted()) != 2 {
			t.Fatalf("%s: exit %d, %d counted: %s", how, code, len(s.counted()), errw)
		}
		for n, u := range s.counted() {
			c := slices.Index(s.issuedSession(t).Tables[n-1].Seats, bad.entry.Fingerprint)
			f := u.Seats[c]
			if f.FaultKind != string(kind) || f.BotHands != 0 || f.FaultHand != 0 || f.FaultDecision != 0 || f.Fault == "" {
				t.Fatalf("%s: table %d: its seat %+v", how, n, f)
			}
			// An error met here may name this computer's folders: a fixed
			// sentence goes up.
			if want := "not loaded at loading: it would not load here"; how == "junk" && f.Fault != want {
				t.Fatalf("table %d: its fault %q, want %q", n, f.Fault, want)
			}
		}
		if !strings.Contains(errw, ": sits out: it would not load here: ") || r.Seats[1+slices.Index(r.Defenders, bad.entry.Fingerprint)].Hands != 0 {
			t.Fatalf("%s: log:\n%s", how, errw)
		}
	}
}

// A step that fails for a defender is tried once more, and the defender
// plays if it works then. If its download fails twice, no table is played, no
// bot is blamed, and resume plays the same session later. If its
// files are gone for good, that is said.
func TestLeagueADefendersStepsAreEachTriedOnceMore(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	for _, c := range []struct {
		name, bot    string
		busy         int
		gone         bool
		asked, again int             // times its files were asked for, and it was tried again
		kind         arena.FaultKind // "" if it plays
		says         string          // the error, if nothing is played
	}{
		{"busy once", "six", 1, false, 2, 1, "", ""},
		{"busy twice", "six", 2, false, 2, 1, "", "could not be downloaded: "},
		{"gone", "six", 0, true, 1, 0, "", "can't be downloaded any more"},
		{"busy, then no start twice", "nostart", 1, false, 2, 2, arena.FaultStart, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, mine, _, env := leagueSetup(t)
			s.tables = 1
			d := s.add(t, "late", bots(t)[c.bot]).entry.Fingerprint
			s.busy, s.gone = map[string]int{d: c.busy}, map[string]bool{d: c.gone}
			s.seating(d, mine)
			code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
			if again := strings.Count(errw, ": trying once more: "); again != c.again || s.asked[d] != c.asked {
				t.Errorf("tried again %d times, its files asked for %d times:\n%s", again, s.asked[d], errw)
			}
			if c.says != "" {
				if code != exitNetwork || len(s.uploads)+len(s.abandons) != 0 || s.open == nil || !strings.Contains(errw, c.says) || strings.Contains(errw, "sits out") {
					t.Fatalf("exit %d, %d uploads: %s", code, len(s.uploads), errw)
				}
				if c.gone {
					return
				}
				if !strings.Contains(errw, "Nothing was played, and your session is kept, with the same opponents") || !strings.Contains(errw, "Play the rest:  botpoker resume") {
					t.Errorf("log:\n%s", errw)
				}
				code, out, errw = env.botpoker("resume", "--json")
			}
			var r report.Results
			if err := json.Unmarshal([]byte(out), &r); err != nil || code != exitOK || len(s.counted()) != 1 || s.issued != 1 {
				t.Fatalf("exit %d, %d counted, %d issued, %v: %s", code, len(s.counted()), s.issued, err, errw)
			}
			for n, u := range s.counted() {
				if f := u.Seats[slices.Index(s.issuedSession(t).Tables[n-1].Seats, d)]; f.FaultKind != string(c.kind) {
					t.Errorf("table %d: uploaded as %q, want %q: %s", n, f.FaultKind, c.kind, f.Fault)
				}
			}
		})
	}
}

// pressAt keeps what is written to it, and presses Ctrl-C as the nth write
// that holds line comes.
type pressAt struct {
	bytes.Buffer
	line string
	nth  int
	at   time.Time     // when it was pressed
	wait time.Duration // how long the write takes after it
}

func (p *pressAt) Write(b []byte) (int, error) {
	if strings.Contains(string(b), p.line) {
		if p.nth--; p.nth == 0 {
			p.at = time.Now()
			pressCtrlC()
			time.Sleep(p.wait)
		}
	}
	return p.Buffer.Write(b)
}

// Ctrl-C while a defender waits to be tried again, for the first time or the
// second, stops the session at once: no more tries, nothing uploaded.
func TestLeagueCtrlCWhileADefenderWaits(t *testing.T) {
	testtier.Push(t)
	canPressCtrlC(t)
	defer func(d time.Duration) { retryAfter = d }(retryAfter)
	retryAfter = 3 * time.Second
	for waits := 1; waits <= 2; waits++ {
		s, mine, _, env := leagueSetup(t)
		d := s.add(t, "late", bots(t)["nostart"]).entry.Fingerprint
		s.busy = map[string]int{d: waits - 1} // the first wait for the download, then one for the load
		s.defenders = []string{d}
		for fp := range s.bots {
			if len(s.defenders) < 5 && fp != d && fp != mine.entry.Fingerprint {
				s.defenders = append(s.defenders, fp)
			}
		}
		var out bytes.Buffer
		log := &pressAt{line: "trying once more", nth: waits}
		code := run(func(k string) string { return env[k] }, []string{"league", mine.wasm, "--data", mine.data, "--json"}, &out, log)
		took, errw := time.Since(log.at), log.String()
		if code != exitInterrupted || took > time.Second || len(s.uploads) != 0 || len(s.abandons) != 0 || strings.Count(errw, "trying once more") != waits || strings.Contains(errw, "sits out") {
			t.Errorf("wait %d: exit %d after %s, %d uploads:\n%s", waits, code, took, len(s.uploads), errw)
		}
	}
}

// A defender whose files are lost on this computer once it was checked is
// not at fault, and no stand-in plays for it: the tables not yet seated are
// given up, and exit 4 says it is this computer's trouble. Nothing about
// its folders goes up.
func TestLeagueWhenADefendersFilesAreLost(t *testing.T) {
	testtier.Push(t)
	other, err := os.ReadFile(bots(t)["nostart"])
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(dir string) error{
		"moved":        func(dir string) error { return os.Rename(dir, dir+"x") },
		"another bot":  func(dir string) error { return os.WriteFile(filepath.Join(dir, "bot.wasm"), other, 0o644) },
		"data deleted": func(dir string) error { return os.Remove(filepath.Join(dir, "data", "name.txt")) },
		"data emptied": func(dir string) error { return os.Truncate(filepath.Join(dir, "data", "name.txt"), 0) },
		"data spoilt, its size and time kept": func(dir string) error {
			f := filepath.Join(dir, "data", "name.txt")
			info, err := os.Stat(f)
			if err != nil {
				return err
			}
			return errors.Join(os.WriteFile(f, make([]byte, info.Size()), 0o644), os.Chtimes(f, time.Time{}, info.ModTime()))
		},
	} {
		t.Run(name, func(t *testing.T) { filesLost(t, spoil) })
	}
}

// moreThanSeated is a number of tables of which a third are seated at once, on
// any computer. Its test can't be parallel.
func moreThanSeated(t *testing.T) int {
	was := runtime.GOMAXPROCS(min(4, runtime.GOMAXPROCS(0)))
	t.Cleanup(func() { runtime.GOMAXPROCS(was) })
	return 3 * room.Threads()
}

func filesLost(t *testing.T, spoil func(dir string) error) {
	s, mine, home, env := leagueSetup(t)
	s.tables = moreThanSeated(t)
	d := s.add(t, "late", bots(t)["needsdata"]).entry.Fingerprint
	s.defenders = []string{d}
	for fp := range s.bots {
		if len(s.defenders) < 5 && fp != d && fp != mine.entry.Fingerprint {
			s.defenders = append(s.defenders, fp)
		}
	}
	var once sync.Once
	s.posted = func(int) {
		once.Do(func() {
			if err := spoil(filepath.Join(home, "bots", d)); err != nil {
				t.Error(err)
			}
		})
	}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	aside := 0
	for _, rt := range r.Tables {
		if !rt.Uploaded && strings.Contains(rt.NotUploaded, "late 1.0.0") {
			aside++
		}
	}
	if code != exitLocal || aside == 0 || aside+len(s.counted()) != s.tables {
		t.Errorf("exit %d, %d given up, %d of %d uploaded:\n%s", code, aside, len(s.counted()), s.tables, errw)
	}
	for _, u := range s.uploads {
		if slices.ContainsFunc(u.body.Seats, func(s client.UploadSeat) bool { return s.Fault != "" }) || strings.Contains(string(u.raw), t.Name()) {
			t.Errorf("table %d: %s", u.n, u.raw)
		}
	}
}

// The same goes for the copy of the coach's own bot that the session plays,
// changed or lost meanwhile: what is there now isn't the bot it is for.
func TestLeagueWhenTheCopyOfYourBotChanges(t *testing.T) {
	testtier.Push(t)
	other, err := os.ReadFile(bots(t)["six"])
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(dir string) error{
		"data deleted, first read at a decision": func(dir string) error { return os.Remove(filepath.Join(dir, "data", "name.txt")) },
		"another module":                         func(dir string) error { return os.WriteFile(filepath.Join(dir, "bot.wasm"), other, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			s, _, home, env := leagueSetup(t)
			s.tables = moreThanSeated(t)
			wasm, err := os.ReadFile(bots(t)["latedata"])
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "mybot.wasm")
			if err := os.WriteFile(file, wasm, 0o644); err != nil {
				t.Fatal(err)
			}
			mine := s.addAs(t, "c", "own", file)
			var once sync.Once
			s.posted = func(int) {
				once.Do(func() {
					if err := spoil(filepath.Join(home, "bots", mine.entry.Fingerprint)); err != nil {
						t.Error(err)
					}
				})
			}
			code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
			aside := 0
			for _, rt := range r.Tables {
				if !rt.Uploaded && strings.Contains(rt.NotUploaded, "own 1.0.0") {
					aside++
				}
			}
			if code != exitLocal || aside == 0 || aside+len(s.counted()) != s.tables {
				t.Errorf("exit %d, %d given up, %d of %d uploaded:\n%s", code, aside, len(s.counted()), s.tables, errw)
			}
			for _, u := range s.uploads {
				if slices.ContainsFunc(u.body.Seats, func(s client.UploadSeat) bool { return s.Fault != "" }) {
					t.Errorf("table %d: %s", u.n, u.raw)
				}
			}
		})
	}
}

// The server's other refusals: a pool too small to seat five is the
// server's (3), its words shown.
func TestLeagueWhenThePoolIsTooSmall(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueOf(t, must(smallBot()))
	s.refuse = func() (int, string) {
		return 409, `{"error":"a league session needs 5 defenders; the pool can supply only 1 with one bot per coach (except OBPL Team)","pool":true}`
	}
	code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitNetwork || !strings.Contains(errw, "the server refused it: a league session needs 5 defenders; the pool can supply only 1") {
		t.Fatalf("exit %d: %s", code, errw)
	}
}

// A coach in their cooldown is told when a table went missing and when
// the next session can start, in their own zone: exit 3, nothing played.
func TestLeagueInTheCooldown(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	until := time.Now().Add(25*time.Minute - time.Second).UTC().Truncate(time.Second)
	s.refuse = func() (int, string) {
		return 429, `{"error":"no new session until then","cooldown":true,"cooldown_until":"` + until.Format(time.RFC3339) + `"}`
	}
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
	var e answer
	if err := json.Unmarshal([]byte(out), &e); err != nil || code != exitNetwork || e.CooldownUntil == nil || !e.CooldownUntil.Equal(until) {
		t.Fatalf("exit %d, %v: %s\n%s", code, err, out, errw)
	}
	for _, want := range []string{"went missing at " + until.Add(-limits.SessionCooldown).Local().Format("15:04"),
		"waits 30 minutes after a missing table", "The next can start at " + until.Local().Format("15:04")} {
		if !strings.Contains(e.Error, want) {
			t.Errorf("error lacks %q: %s", want, e.Error)
		}
	}
	if runs, _ := os.ReadDir(filepath.Join(home, "runs")); len(runs) != 0 {
		t.Errorf("runs %v", runs)
	}
	s.refuse = func() (int, string) { return 429, `{"error":"slow down"}` }
	if code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data); code != exitNetwork || strings.Contains(errw, "next can start") || !strings.Contains(errw, "slow down") {
		t.Fatalf("another 429: exit %d: %s", code, errw)
	}
}

// A bot the server says is resting: exit 3 with what the server said, and
// with --json when the rest ends.
func TestLeagueWhileTheBotRests(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueOf(t, must(smallBot()))
	until := time.Now().Add(25 * time.Minute).UTC().Truncate(time.Second)
	s.refuse = func() (int, string) {
		return 429, `{"error":"this bot is resting until then","resting":true,"resting_until":"` + until.Format(time.RFC3339) + `"}`
	}
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
	var e answer
	if err := json.Unmarshal([]byte(out), &e); err != nil || code != exitNetwork || e.RestingUntil == nil || !e.RestingUntil.Equal(until) || e.CooldownUntil != nil || !strings.Contains(e.Error, "this bot is resting until then") {
		t.Fatalf("exit %d, %v: %s\n%s", code, err, out, errw)
	}
}

// A league session's seeds and lengths are the server's: --seed and
// --hands are usage errors.
func TestLeagueHasNoSeedOrHands(t *testing.T) {
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	for _, flag := range []string{"--seed", "--hands"} {
		code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data, flag, "7")
		if code != exitUsage || !strings.Contains(errw, "flag provided but not defined: -"+strings.TrimPrefix(flag, "--")) {
			t.Errorf("%s: exit %d: %s", flag, code, errw)
		}
	}
	if s.issued != 0 {
		t.Fatal("a session was issued")
	}
}

// An upload the server could not take (unreached, 5xx) is tried again
// with the same body; one it refuses is not, and a table never taken is
// given up at the end: exit 3.
func TestLeagueUploadRetries(t *testing.T) {
	testtier.Push(t)
	defer func(w []time.Duration) { uploadWaits = w }(uploadWaits)
	uploadWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
	t.Run("then taken", func(t *testing.T) {
		s, mine, _, env := leagueSetup(t)
		s.tables = 1
		s.answer = func(n, try int) (int, string) {
			if try < 3 {
				return 503, `{"error":"busy"}`
			}
			return 0, ""
		}
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitOK || len(s.uploads) != 3 || !r.Tables[0].Uploaded {
			t.Fatalf("exit %d, %d uploads: %s", code, len(s.uploads), errw)
		}
		for _, u := range s.uploads[1:] {
			if string(u.raw) != string(s.uploads[0].raw) {
				t.Fatal("a retry sent another body")
			}
		}
	})
	t.Run("never taken", func(t *testing.T) {
		s, mine, _, env := leagueSetup(t)
		s.tables = 2
		s.answer = func(n, try int) (int, string) {
			if n == 2 {
				return 502, "bad gateway"
			}
			return 0, ""
		}
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitNetwork || s.tries[2] != 7 || !r.Tables[0].Uploaded || !strings.Contains(r.Tables[1].NotUploaded, "bad gateway") || len(s.abandons) != 0 {
			t.Fatalf("exit %d, %d tries, abandons %v, %+v: %s", code, s.tries[2], s.abandons, r.Tables, errw)
		}
	})
	t.Run("too late", func(t *testing.T) {
		s, mine, _, env := leagueSetup(t)
		s.tables = 1
		s.posted = func(int) { s.mu.Lock(); s.close("expired"); s.mu.Unlock() }
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitNetwork || s.tries[1] != 1 || r.Tables[0].State != report.Missing {
			t.Fatalf("exit %d, %d tries, %+v: %s", code, s.tries[1], r.Tables, errw)
		}
	})
}

func TestLeagueWithNoSuchWasm(t *testing.T) {
	t.Parallel()
	_, _, _, env := leagueSetup(t)
	code, _, errw := env.botpoker("league", filepath.Join(t.TempDir(), "missing.wasm"))
	if code != exitUsage {
		t.Fatalf("exit %d: %s", code, errw)
	}
}

// A folder given as the wasm, or a file as --data, is a usage error, as
// in publish.
func TestLeagueWithAFolderForAFile(t *testing.T) {
	t.Parallel()
	_, mine, _, env := leagueSetup(t)
	for _, args := range [][]string{{mine.data}, {mine.wasm, "--data", mine.wasm}} {
		code, _, errw := env.botpoker(append([]string{"league"}, args...)...)
		if code != exitUsage {
			t.Errorf("%v: exit %d: %s", args, code, errw)
		}
	}
}

func TestLeagueWithNoServer(t *testing.T) {
	t.Parallel()
	_, mine, home, env := leagueSetup(t)
	env[config.ServerEnv] = "http://127.0.0.1:1"
	// Not signed in there: the sign-in can't start.
	code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
	if code != exitNetwork || !strings.Contains(errw, "could not start a sign-in") || !strings.Contains(errw, "Is the server at http://127.0.0.1:1 running?") || !json.Valid([]byte(out)) {
		t.Fatalf("signed out: %d %q %q", code, out, errw)
	}
	// Signed in: the pool can't be fetched.
	saveSignIn(t, home, "http://127.0.0.1:1", someToken(t), "c")
	code, out, errw = env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
	if code != exitNetwork || !strings.Contains(errw, "Is the server at") || strings.Contains(errw, "sign-in") || !json.Valid([]byte(out)) {
		t.Fatalf("signed in: %d %q %q", code, out, errw)
	}
}

// A failure of this computer (4): before the session is asked for, none
// is; once it is issued, it is kept.
func TestLeagueWhenThisComputerFails(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	for _, issued := range []bool{false, true} {
		s, mine, home, env := leagueSetup(t)
		noRuns := func() {
			os.RemoveAll(filepath.Join(home, "runs"))
			if err := os.WriteFile(filepath.Join(home, "runs"), nil, 0o644); err != nil {
				t.Error(err)
			}
		}
		if issued {
			s.issuing = noRuns
		} else {
			os.MkdirAll(home, 0o755)
			noRuns()
		}
		code, out, errw := env.botpoker("league", mine.wasm, "--data", mine.data, "--json")
		if code != exitLocal || !json.Valid([]byte(out)) || (s.issued > 0) != issued || len(s.abandons) != 0 {
			t.Errorf("issued %v: %d %q %q, %d issued, abandons %v", issued, code, out, errw, s.issued, s.abandons)
		}
	}
}

// A session plays the bot as it was when league started: the coach's files
// rebuilt or removed before a table loads change nothing.
func TestLeaguePlaysACopyOfYourBot(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	rebuilt, err := os.ReadFile(exitingBot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, how := range []string{"rebuilt", "removed"} {
		s, mine, home, env := leagueSetup(t)
		module, err := os.ReadFile(mine.wasm)
		if err != nil {
			t.Fatal(err)
		}
		own := filepath.Join(t.TempDir(), "mybot.wasm")
		os.WriteFile(own, module, 0o644)
		s.issuing = func() {
			var err error
			if how == "rebuilt" {
				err = errors.Join(os.WriteFile(own, rebuilt, 0o644), os.WriteFile(filepath.Join(mine.data, "name.txt"), []byte("new"), 0o644))
			} else {
				err = errors.Join(os.Remove(own), os.RemoveAll(mine.data))
			}
			if err != nil {
				t.Error(err)
			}
		}
		code, r, errw := leagueRun(t, env, own, "--data", mine.data)
		if code != exitOK || r.Seats[0].Fault != "" || r.Seats[0].Hands != r.Hands || len(s.counted()) != 3 {
			t.Errorf("%s: exit %d, %+v\n%s", how, code, r.Seats[0], errw)
		}
		fp := mine.entry.Fingerprint
		kept := filepath.Join(home, "bots", fp)
		if p, err := fingerprint.Dir(filepath.Join(kept, "bot.wasm"), filepath.Join(kept, "data")); err != nil || p.Hex != fp {
			t.Errorf("%s: the copy is %s, %v", how, p.Short(), err)
		}
	}
}

// No copy, no session.
func TestLeagueWhenTheBotCannotBeCopied(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueSetup(t)
	os.MkdirAll(home, 0o755)
	os.WriteFile(filepath.Join(home, "bots"), nil, 0o644)
	if code, _, _ := env.botpoker("league", mine.wasm, "--data", mine.data); code != exitLocal || s.issued != 0 {
		t.Errorf("bots is a file: exit %d, %d sessions issued", code, s.issued)
	}
	os.Remove(filepath.Join(home, "bots"))
	kept := filepath.Join(home, "bots", mine.entry.Fingerprint)
	os.MkdirAll(filepath.Dir(kept), 0o500) // nothing can be made in it
	t.Cleanup(func() { os.Chmod(filepath.Dir(kept), 0o700) })
	if f, err := os.Create(filepath.Join(filepath.Dir(kept), "probe")); err == nil {
		f.Close()
		t.Skip("this user can write in a read-only folder")
	}
	code, _, errw := env.botpoker("league", mine.wasm, "--data", mine.data)
	if code != exitLocal || s.issued != 0 || !strings.Contains(errw, "the copy could not be made, so no session was asked for: ") {
		t.Errorf("exit %d, %d sessions issued\n%s", code, s.issued, errw)
	}
}

// A table that blames a bot for a process something else ended is never
// uploaded; one that blames it for a crash of its own is.
func TestALostProcessIsNeverUploaded(t *testing.T) {
	for kind, refused := range map[arena.FaultKind]bool{arena.FaultLost: true, arena.FaultCrash: false, arena.FaultHost: false} {
		body, err := uploadOf(play.TableResult{Table: 3, Hands: 1, Nets: [][]int{{0, 0}}, Seats: []play.SeatResult{{Label: "a"}, {Label: "b", Fault: "x", FaultKind: string(kind)}}}, nil, io.Discard)
		if (err != nil) != refused || (body == nil) != refused {
			t.Errorf("%s: %s, %v", kind, body, err)
		}
	}
}

// A crash is uploaded with where it was, and none of the text of how, which
// may name this computer's folders.
func TestACrashIsUploadedWithoutItsText(t *testing.T) {
	body, err := uploadOf(play.TableResult{Table: 1, Seats: []play.SeatResult{{Label: "a", FaultKind: string(arena.FaultCrash), Fault: "crash at decision 20 (hand 8): x at /home/someone/private"}}}, nil, io.Discard)
	if err != nil || strings.Contains(string(body), "private") || !strings.Contains(string(body), "crash at decision 20 (hand 8): "+crashFault) {
		t.Errorf("%s, %v", body, err)
	}
}
