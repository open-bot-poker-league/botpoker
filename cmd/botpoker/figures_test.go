package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// The figures sent with a session's tables, added up, are what a report counts
// from the saved hands, for each of its six bots: to the last digit.
func TestFiguresAreTheReports(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, mine, _, env := leagueSetup(t)
	s.tables, s.hands = 3, 300
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitOK || strings.Contains(errw, "figures") {
		t.Fatalf("exit %d: %s", code, errw)
	}
	all := sameAsTheReport(t, r.DBPath, s.issuedSession(t), s.counted())
	net := int64(0)
	for i, b := range all.Bots {
		a := b.All()
		net += a.Net
		if a.N != 900 {
			t.Errorf("bot %d: %d hands", i, a.N)
		}
	}
	if net != 0 {
		t.Errorf("the six bots' results add up to %d", net)
	}
	// The hands had what the figures are of.
	var some figures.Bot
	for i := range all.Bots {
		some.Add(&all.Bots[i], nil)
		for _, o := range all.Bots[i].Against {
			some.Against = append(some.Against, o)
		}
	}
	folds := 0
	for _, o := range some.Against {
		folds += o.Folds.It
	}
	if some.River[0].N == 0 || some.River[1].N == 0 || some.River[2].N+some.River[3].N == 0 || some.Style.CBet == 0 || some.Style.FacedCBet == 0 || folds == 0 {
		t.Errorf("too little happened to tell: river %+v, style %+v, %d folds after the flop", some.River, some.Style, folds)
	}
}

// Bots that stop, or never load, have figures of the hands they played
// themselves, and the others have none of a stand-in as an opponent.
func TestFiguresOfBotsThatStop(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	atOnce, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 1) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) unreachable))`)
	if err != nil {
		t.Fatal(err)
	}
	stops := filepath.Join(t.TempDir(), "atonce.wasm")
	if err := os.WriteFile(stops, atOnce, 0o600); err != nil {
		t.Fatal(err)
	}
	s, mine, _, env := leagueSetup(t)
	s.tables, s.hands = 2, 60
	junk := s.junkBots(t, 1)[0]
	s.seating(junk.entry.Fingerprint, mine)
	s.defenders = s.defenders[:2]
	for name, wasm := range map[string]string{"atonce": stops, "exits1": exitingBot(t), "exits2": exitingBot(t)} {
		s.defenders = append(s.defenders, s.add(t, name, wasm).entry.Fingerprint)
	}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitOK || strings.Contains(errw, "figures") {
		t.Fatalf("exit %d: %s", code, errw)
	}
	sess := s.issuedSession(t)
	all := sameAsTheReport(t, r.DBPath, sess, s.counted())
	hands := map[int]bool{}
	for _, b := range all.Bots {
		hands[b.Hands] = true
	}
	if !hands[0] || !hands[120] || len(hands) < 4 {
		t.Errorf("the bots' hands are %v", hands)
	}
}

// Your own bot can stop too.
func TestFiguresWhenYourBotStops(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	s, _, _, env := leagueSetup(t)
	s.tables, s.hands = 2, 60
	bad := s.addAs(t, "c", "exits", exitingBot(t))
	code, r, errw := leagueRun(t, env, bad.wasm, "--data", bad.data)
	if code != exitBot || strings.Contains(errw, "figures") {
		t.Fatalf("exit %d: %s", code, errw)
	}
	if n := sameAsTheReport(t, r.DBPath, s.issuedSession(t), s.counted()).Bots[0].Hands; n == 0 || n >= 120 {
		t.Errorf("it played %d hands", n)
	}
}

// A table that was cut off is dealt again from its first hand, so its figures
// are of all its hands, each once.
func TestFiguresAfterResume(t *testing.T) {
	testtier.Push(t)
	canPressCtrlC(t)
	s, mine, home, env := leagueSetup(t)
	s.tables, s.hands = 2, 3000
	s.handsAt = map[int]int{1: 20}
	s.posted = func(n int) {
		if n != 1 {
			return
		}
		// Table 1 is sent beside the play. Table 2 may wait for its place.
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			db, err := sql.Open("sqlite", glob(t, filepath.Join(home, "runs", "*", "session.sqlite"))[0])
			if err != nil {
				break
			}
			hands := 0
			err = db.QueryRow("SELECT count(*) FROM hands WHERE table_no = 2").Scan(&hands)
			db.Close()
			if err == nil && hands > 0 {
				break
			}
		}
		pressCtrlC()
	}
	code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
	if code != exitInterrupted || len(s.counted()) != 1 {
		t.Fatalf("exit %d: %s", code, errw)
	}
	if n := countRows(t, r.DBPath, "SELECT count(*) FROM hands WHERE table_no = 2"); n == 0 || n == 3000 {
		t.Fatalf("it was cut after %d hands of table 2", n)
	}
	s.posted = nil
	if code, _, errw := env.botpoker("resume"); code != exitOK || strings.Contains(errw, "figures") {
		t.Fatalf("exit %d: %s", code, errw)
	}
	if n := sameAsTheReport(t, r.DBPath, s.issuedSession(t), s.counted()).Bots[0].Hands; n != 3020 {
		t.Errorf("figures of %d hands", n)
	}
}

// sameAsTheReport compares the figures of a session's uploads with what a
// report of each of its bots counts, and returns them added up, by the
// session's bots: the challenger first.
func sameAsTheReport(t *testing.T, path string, sess client.Session, uploads map[int]client.TableUpload) *figures.Table {
	t.Helper()
	bots := append([]string{sess.Challenger}, sess.Defenders...)
	all := &figures.Table{}
	sources := make([][]spots.Source, len(bots)) // by bot
	for n := range len(sess.Tables) {
		u := uploads[n+1]
		var hands, to [figures.Seats]int
		for c, seat := range u.Seats {
			hands[c], to[c] = seat.BotHands, slices.Index(bots, seat.Fingerprint)
			chips := int64(0)
			for _, row := range u.Nets[:seat.BotHands] {
				chips += int64(row[c])
			}
			sources[to[c]] = append(sources[to[c]], spots.Source{Bots: sess.Tables[n].Seats, Path: path,
				Score: scores.Table{Table: n + 1, Hands: seat.BotHands, Chips: chips}})
		}
		one, err := figures.Read(u.Figures, hands, u.Nets)
		if err != nil {
			t.Fatalf("table %d: %v in %s", n+1, err, u.Figures)
		}
		all.Add(one, to)
	}
	for i := range bots {
		// A copy in which bot i is the coach's.
		as := filepath.Join(t.TempDir(), fmt.Sprint(i, ".sqlite"))
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("VACUUM INTO ?", as)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		if db, err = sql.Open("sqlite", as); err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("UPDATE chairs SET bot = CASE bot WHEN 0 THEN ?1 WHEN ?1 THEN 0 ELSE bot END", i)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		var run spots.Run
		for j, fp := range bots {
			if j != i {
				run.Opponents = append(run.Opponents, spots.Bot{Fingerprint: fp})
			}
		}
		for j := range sources[i] {
			sources[i][j].Path = as
		}
		want, err := spots.Read(t.Context(), &run, limits.BigBlind, sources[i], false)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range run.Tables {
			if table.Missing != "" {
				t.Fatalf("bot %d, table %d: %s", i, table.Table, table.Missing)
			}
		}
		got := spots.SumsOf(&all.Bots[i], limits.BigBlind)
		got.Opponents = slices.Delete(got.Opponents, i, i+1) // its own place
		want.Behind = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("bot %d:\nfigures %+v\nreport  %+v", i, got, want)
		}
	}
	return all
}

// A table counts whatever becomes of its figures.
func TestUploadWithoutFigures(t *testing.T) {
	c := spots.NewCounter(limits.BigBlind)
	tr := play.TableResult{Table: 4, Totals: c.Table(), Seats: make([]play.SeatResult, 6)}
	upload := func() (u client.TableUpload, log string) {
		t.Helper()
		var b strings.Builder
		body, err := uploadOf(tr, nil, &b)
		if err != nil || len(body) > limits.TableUploadBytes {
			t.Fatalf("%d bytes, %v", len(body), err)
		}
		if err := json.Unmarshal(body, &u); err != nil {
			t.Fatal(err)
		}
		return u, b.String()
	}
	if u, log := upload(); u.Figures == nil || log != "" {
		t.Fatalf("figures %q, log %q", u.Figures, log)
	}
	without := func(why string) {
		t.Helper()
		u, log := upload()
		if u.Figures != nil || strings.Count(log, "\n") != 1 || !strings.HasPrefix(log, "table 4: it counts, but goes without its figures for the website: ") || !strings.Contains(log, why) {
			t.Errorf("figures %.80q, log %q, not for %q", u.Figures, log, why)
		}
	}
	tr.Totals.Bots[2].Hands = 1
	without("1 hands, and the table's result has 0")
	tr.Totals.Bots[2].Hands = 0
	// As large a body as the server takes, but for some bytes.
	bare := must(uploadOf(play.TableResult{Seats: tr.Seats}, nil, io.Discard))
	for range (limits.TableUploadBytes - 1000 - len(bare)) / len("[0,0,0,0,0,0],") {
		tr.Nets = append(tr.Nets, make([]int, 6))
	}
	without("more than 262144")
	tr.Totals = nil
	if u, log := upload(); u.Figures != nil || log != "" {
		t.Errorf("figures %q, log %q", u.Figures, log)
	}
}
