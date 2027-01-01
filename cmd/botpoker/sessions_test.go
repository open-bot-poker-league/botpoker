package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// sessionTest is a coach's home, the stand-in server, and a bot to play.
type sessionTest struct {
	*testing.T
	s    *leagueServer
	mine leagueBot
	home string
	env  testEnv
}

// typed is a command as botpoker tells the coach to type it, with the
// server that the test's environment names.
func (x *sessionTest) typed(args string) string {
	return "botpoker " + args + " --server " + x.env[config.ServerEnv]
}

func newSessionTest(t *testing.T) *sessionTest {
	t.Helper()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.hands = 10 // enough to have something to save and to send
	return &sessionTest{t, s, mine, home, env}
}

// do is a command: its exit code, and all that the coach reads.
func (x *sessionTest) do(args ...string) (int, string) {
	if args[0] == "league" {
		args = append([]string{"league", x.mine.wasm, "--data", x.mine.data}, args[1:]...)
	}
	code, out, errw := x.env.botpoker(args...)
	return code, errw + out
}

// want is do, with what must come of it: the exit code and words to read.
func (x *sessionTest) want(code int, args string, words ...string) string {
	x.Helper()
	got, text := x.do(strings.Fields(args)...)
	if got != code {
		x.Fatalf("botpoker %s: exit %d, not %d:\n%s", args, got, code, text)
	}
	for _, w := range words {
		if !strings.Contains(text, w) {
			x.Errorf("botpoker %s doesn't say %q:\n%s", args, w, text)
		}
	}
	return text
}

// server changes the stand-in server.
func (x *sessionTest) server(do func(s *leagueServer)) {
	x.s.mu.Lock()
	defer x.s.mu.Unlock()
	do(x.s)
}

// file is the only session's database.
func (x *sessionTest) file() string {
	x.Helper()
	files := glob(x.T, filepath.Join(x.home, "runs", "*-league-*", sessiondb.File))
	if len(files) != 1 {
		x.Fatalf("%d session databases", len(files))
	}
	return files[0]
}

// exec changes the session's database behind botpoker's back.
func (x *sessionTest) exec(q string, args ...any) {
	x.Helper()
	db, err := sql.Open("sqlite", "file:"+x.file()+"?_pragma=busy_timeout(10000)") // botpoker may be writing
	if err == nil {
		_, err = db.Exec(q, args...)
		err = errors.Join(err, db.Close())
	}
	if err != nil {
		x.Error(err)
	}
}

// eachOnce fails unless the server has every table of the session once.
func (x *sessionTest) eachOnce() {
	x.Helper()
	if n := len(x.s.issuedSession(x.T).Tables); len(x.s.counted()) != n || len(x.s.kept) != n || x.s.open != nil || x.s.issued != 1 {
		x.Errorf("%d tables counted, %d taken of %d, open %v, %d sessions", len(x.s.counted()), len(x.s.kept), n, x.s.open != nil, x.s.issued)
	}
}

func refusing(tables ...int) func(n, try int) (int, string) {
	return func(n, try int) (int, string) {
		if slices.Contains(tables, n) {
			return 503, `{"error":"down"}`
		}
		return 0, ""
	}
}

// copyHome is a copy of the home as a kill at this moment leaves it: SQLite's
// write-ahead log is there, and no lock is. The log's index (-shm) isn't copied.
func (x *sessionTest) copyHome() string {
	to := filepath.Join(x.TempDir(), "cut")
	err := filepath.WalkDir(x.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || strings.HasSuffix(p, "-shm") { // on Windows its locks keep readers out; SQLite makes it anew from the log
			return err
		}
		rel, err := filepath.Rel(x.home, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), b, 0o600)
	})
	if err != nil {
		x.Error(err)
	}
	return to
}

// kill is what a kill of botpoker at this moment leaves: a copy of its home,
// while the server answers it no more. That comes first: a table it sent from
// now on would be the league's, and not in the copy. One that the server is
// reading already is in the copy, saved before it was sent.
func (x *sessionTest) kill() (home string) {
	x.s.killed.Store(true)
	return x.copyHome()
}

// remains is what a kill left: in the copy of the home, the bots, whether the
// session has its tables, and how many of those are saved or known to be sent;
// and how many the server has taken.
type remains struct {
	bots         int
	ticket       bool
	saved, known int
	taken        int
}

func (x *sessionTest) remains() remains {
	x.Helper()
	home := x.copyHome() // another, as reading the database would tidy up what resume is to find
	files := glob(x.T, filepath.Join(home, "runs", "*-league-*", sessiondb.File))
	if len(files) != 1 {
		x.Fatalf("%d session databases", len(files))
	}
	count := func(what string) int { return countRows(x.T, files[0], "SELECT count(*) FROM "+what) }
	return remains{len(glob(x.T, filepath.Join(home, "bots", "*", "bot.wasm"))), count("session WHERE ticket IS NOT NULL") == 1,
		count("tables WHERE state = 'finished'"), count("tables WHERE state = 'counted'"), len(x.s.counted())}
}

// killAtATable is a league killed as its first table is sent: the server has
// taken none, and table 1 is still to be played, however far the others got.
func (x *sessionTest) killAtATable() {
	x.Helper()
	first := x.home
	var once sync.Once
	x.s.answer = func(int, int) (int, string) {
		once.Do(func() { x.home = x.kill() })
		return noAnswer, ""
	}
	x.do("league")
	if x.home == first {
		x.Fatal("not killed")
	}
	x.env[state.HomeEnv] = x.home
	x.s.answer = nil
	x.s.killed.Store(false)
	for _, rows := range []string{"events", "hands", "seats", "actions", "blinds", "pots", "figures"} {
		x.exec("DELETE FROM " + rows + " WHERE table_no = 1")
	}
	x.exec("UPDATE tables SET state = 'to play', upload = NULL WHERE table_no = 1")
}

func TestStatusOfAnOpenSession(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.want(exitOK, "status", "You have no session open.\n\nStart a new one:  "+x.typed("league mybot.wasm")+"\n")
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league", "table 2 is saved here; whether the league counted it is unknown: ", "Send what is played:  "+x.typed("resume")+"\n")
	id := x.s.lastIssued.ID
	const stands = " for mine 1.0.0\n2 of 3 tables sent, 1 played but not sent yet.\nOpen for another 2"
	text := x.want(exitOK, "status", "Session "+id+stands, "Give it up:           "+x.typed("abandon")+"    (sends the 1)\n")

	// league, whatever its bot, starts nothing and shows the same.
	starts := len(x.s.starts)
	said := x.want(exitUsage, "league", "botpoker league: no new session was started: you already have one open\n")
	if !strings.HasSuffix(said, "\n"+text) {
		t.Errorf("league shows\n%s\nand status\n%s", said, text)
	}
	if len(x.s.starts) != starts || len(x.s.uploads) != 3+1 { // the one more is league's own
		t.Errorf("%d starts, %d uploads", len(x.s.starts), len(x.s.uploads))
	}

	// status changes nothing, and says so much without the server.
	x.s.down = true
	x.want(exitNetwork, "status", "The league couldn't be asked, so this is what is saved on this computer.\nSession "+id+stands, "botpoker status: the server ")
	x.want(exitNetwork, "resume", id+stands)
	x.want(exitNetwork, "abandon", id+stands)
	x.s.down = false

	// Nor does a 404 that isn't the league's own word mean that none is open.
	x.s.proxy = true
	for _, c := range []string{"status", "league", "resume", "abandon"} {
		x.want(exitNetwork, c, id+stands)
	}
	x.s.proxy = false

	var out answer
	_, js, _ := x.env.botpoker("status", "--json")
	if err := json.Unmarshal([]byte(js), &out); err != nil || out.Status == nil || out.Status.Session != id || out.Status.Sent != 2 || !slices.Equal(out.Status.Unsent, []int{2}) || out.Error != "" {
		t.Errorf("%v: %s", err, js)
	}
	if len(x.s.abandons) != 0 || len(x.s.starts) != starts {
		t.Errorf("%v given up, %d starts", x.s.abandons, len(x.s.starts))
	}
	x.s.answer = nil
	x.want(exitOK, "resume", "Table 2: sent.\n", "is over: all 3 tables count.\n")
	x.eachOnce()
	x.want(exitOK, "status", "You have no session open. The last one ended on ", ": all 3 tables count.\n")
	x.want(exitUsage, "resume", "there is no session to go on with", "The last one ended on ")
	x.want(exitOK, "abandon", "There is nothing to give up.\nYou have no session open. The last one ended on ")
}

func TestASessionWithoutItsDatabase(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"missing", "damaged", "damaged in its hands"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			x.s.answer = refusing(1, 2)
			x.want(exitNetwork, "league")
			dir := filepath.Dir(x.file())
			words := []string{"1 of 3 tables sent.\n", "This session was started, but its database is missing. botpoker looked in\n" + filepath.Join(x.home, "runs") + ". Perhaps it's on another computer or in another folder.",
				"Where the database is:  " + x.typed("resume") + "\n", "(2 tables would be missing, including any that are\n"}
			var err error
			switch how {
			case "missing":
				err = os.Rename(dir, filepath.Join(x.TempDir(), "elsewhere"))
			case "damaged":
				err = os.WriteFile(filepath.Join(dir, sessiondb.File), make([]byte, 9000), 0o600)
			default: // how its tables stand can still be read
				db := must(sql.Open("sqlite", "file:"+x.file()))
				var page, size int64
				err = db.QueryRow("SELECT rootpage, page_size FROM sqlite_schema, pragma_page_size WHERE name = 'actions'").Scan(&page, &size)
				b, readErr := os.ReadFile(x.file())
				if err = errors.Join(err, db.Close(), readErr); err == nil {
					copy(b[(page-1)*size:page*size], bytes.Repeat([]byte{0xff}, int(size)))
					err = os.WriteFile(x.file(), b, 0o600)
				}
			}
			if how != "missing" {
				words = []string{"1 of 3 tables sent.\n", "This session's database is here, but it can't be read: " + dir, "Give it up:  " + x.typed("abandon") + "    (2 tables would be missing: 0 Finish"}
			}
			if err != nil {
				t.Fatal(err)
			}
			x.want(exitOK, "status", words...)
			x.wantUnknown(exitOK, 1)
			x.want(exitUsage, "league", words...)
			code := exitLocal
			if how == "missing" {
				code = exitUsage
			}
			x.want(code, "resume", append(words, "botpoker resume: nothing was played\n")...)
			x.want(exitOK, "abandon", "Session "+x.s.lastIssued.ID+" is closed: 1 table counts, 2 are missing.\n")
			if len(x.s.uploads) != 3+2 || !slices.Equal(x.s.abandons, []int{2}) { // league tries both once more
				t.Errorf("%s: %d uploads, given up %v", how, len(x.s.uploads), x.s.abandons)
			}
		})
	}
}

// Whatever the moment of a kill, resume plays and sends each table once.
func TestResumeFromEveryCut(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		at   func(s *leagueServer, cut func())
		when func(r remains) bool // it was then: what the kill left
	}{
		"before the server has the start": {func(s *leagueServer, cut func()) { s.refuse = func() (int, string) { cut(); return 503, "" } },
			func(r remains) bool { return r == remains{bots: 1} }},
		"before the start's answer": {func(s *leagueServer, cut func()) { s.issuing = cut },
			func(r remains) bool { return r == remains{bots: 1} }},
		"before the opponents are here": {func(s *leagueServer, cut func()) {
			s.asking = func(p string) {
				if strings.HasSuffix(p, "/wasm") {
					cut()
				}
			}
		}, func(r remains) bool { return r == remains{bots: 1, ticket: true} }},
		// The server has the upload, but counts neither that table nor one that comes with it.
		"with a table saved, not counted": {func(s *leagueServer, cut func()) {
			s.answer = func(int, int) (int, string) { cut(); return noAnswer, "" }
		},
			func(r remains) bool { return r.saved > 0 && r.known == 0 && r.taken == 0 }},
		"with a table sent, but no answer": {func(s *leagueServer, cut func()) { s.posted = func(int) { cut() } },
			func(r remains) bool { return r.saved > 0 && r.known == 0 && r.taken > 0 }},
		"with all tables sent, but no answer": {func(s *leagueServer, cut func()) {
			s.posted = func(int) {
				s.mu.Lock()
				last := len(s.uploads) == 3
				s.mu.Unlock()
				if last {
					cut()
				}
			}
		}, func(r remains) bool { return r.saved > 0 && r.saved+r.known == 3 && r.taken == 3 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			var once sync.Once
			var cut string
			c.at(x.s, func() { once.Do(func() { cut = x.kill() }) })
			x.do("league")
			if cut == "" {
				t.Fatal("not cut")
			}
			x.home, x.env[state.HomeEnv] = cut, cut
			if r := x.remains(); !c.when(r) {
				t.Fatalf("cut at another moment: %+v", r)
			}
			x.s.killed.Store(false)
			x.server(func(s *leagueServer) { s.refuse, s.issuing, s.asking, s.posted, s.answer = nil, nil, nil, nil, nil })
			if name == "before the server has the start" {
				x.want(exitUsage, "resume", "there is no session to go on with", "You have no session open.\n")
				x.want(exitOK, "league")
				x.eachOnce()
				return
			}
			if x.s.open == nil {
				x.want(exitUsage, "resume", "is over: all 3 tables count.\n", "there is no session to go on with")
			} else {
				x.want(exitOK, "resume", "all 3 tables count")
			}
			x.eachOnce()
			var r report.Results
			b := must(os.ReadFile(filepath.Join(filepath.Dir(x.file()), "results.json")))
			if err := json.Unmarshal(b, &r); err != nil || !r.Over || slices.ContainsFunc(r.Tables, func(t report.Table) bool { return !t.Uploaded }) {
				t.Errorf("%v, %+v", err, r)
			}
		})
	}
}

// A start that may have worked is found by its id, and never asked for twice.
func TestAStartWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	for _, there := range []bool{true, false} {
		x := newSessionTest(t)
		if there {
			x.s.noStart = true
		} else {
			x.s.refuse = func() (int, string) { return 502, "bad gateway" }
		}
		x.want(exitNetwork, "league", "Whether the session started isn't known: "+x.typed("status")+" says so")
		x.s.noStart, x.s.refuse = false, nil
		if !there {
			x.want(exitOK, "status", "You have no session open.\n")
			x.want(exitOK, "league")
			if x.s.issued != 1 {
				t.Errorf("%d sessions", x.s.issued)
			}
			continue
		}
		starts := len(x.s.starts)
		x.want(exitOK, "status", "0 of 3 tables sent, 3 left to play.\n", "Play the rest:  "+x.typed("resume")+"\n", "(3 tables would be missing: 0 Finish\n Points")
		x.want(exitOK, "resume", "Going on with session "+x.s.lastIssued.ID+", with the saved copy of mine 1.0.0: 3 tables are left.\n")
		x.eachOnce()
		if len(x.s.starts) != starts {
			t.Errorf("resume asked for %d starts", len(x.s.starts)-starts)
		}
	}
}

// The day is over with a table played and not sent: league says what came of
// the session, reports it, and starts the new one at once.
func TestASessionThatRanOut(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(3)
	x.want(exitNetwork, "league")
	first, file := x.s.lastIssued.ID, x.file()
	x.server(func(s *leagueServer) { s.close("expired"); s.answer = nil })
	uploads := len(x.s.uploads)
	x.want(exitOK, "status", "You have no session open. The last one ended on ", ": 2 tables count, 1 is missing.\n")
	text := x.want(exitOK, "league", "Session "+first+" is over: 2 tables count, 1 is missing.\n", "Table 3, 10 hands, not uploaded (the session closed without it)")
	if second := x.s.lastIssued.ID; second == first || !strings.Contains(text, "Session "+second+" is over: all 3 tables count.\n") || x.s.issued != 2 || len(x.s.uploads) != uploads+3 {
		t.Errorf("%d sessions, %d uploads:\n%s", x.s.issued, len(x.s.uploads), text)
	}
	if countRows(t, file, "SELECT count(*) FROM session WHERE closed = 1") != 1 || countRows(t, file, "SELECT count(*) FROM tables WHERE state = 'missing'") != 1 {
		t.Error("the first session isn't saved as closed")
	}
	x.s.acc.mu.Lock()
	asked := len(x.s.acc.authorized)
	x.s.acc.mu.Unlock()
	x.want(exitUsage, "resume")
	x.s.acc.mu.Lock()
	defer x.s.acc.mu.Unlock()
	n := 0
	for _, a := range x.s.acc.authorized[asked:] {
		if strings.HasPrefix(a, "/v1/sessions/") && !strings.HasPrefix(a, "/v1/sessions/current") {
			n++
		}
	}
	if n != 1 { // the last one's, to say how it ended
		t.Errorf("%d sessions that are known to be closed asked about", n)
	}
}

// An upload that fails keeps no other back; one that the server refuses stays
// saved, and resume tries it again; abandon gives it up, and says so.
func TestUploadsThatFail(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2, 3)
	x.want(exitNetwork, "league")
	x.s.answer = func(n, try int) (int, string) {
		if n == 1 {
			return 400, `{"error":"chair 2 is wrong","bad_table":true}`
		}
		return refusing(2)(n, try)
	}
	x.want(exitNetwork, "resume", "Table 1: the league refused it. It stays saved.", "Table 2: saved here; whether the league counted it is unknown: ", "Table 3: sent.\n", "1 of 3 tables sent, 2 played but not sent yet.\n")
	for range 2 { // each time with the league's reason
		x.want(exitOK, "status", "1 of 3 tables sent, 2 played but not sent yet.\n")
		x.want(exitNetwork, "resume", "Table 1: the league refused it. It stays saved.", "Its answer: chair 2 is wrong\n")
	}
	x.want(exitNetwork, "abandon", "nothing was given up; table 2 is saved here; whether the league counted it is unknown: ")
	if len(x.s.abandons) != 0 {
		t.Fatal("given up")
	}
	x.s.cooldown = 30 * time.Minute
	x.server(func(s *leagueServer) {
		s.answer = func(n, try int) (int, string) {
			if n == 1 {
				return 400, `{"error":"chair 2 is wrong","bad_table":true}`
			}
			return 0, ""
		}
	})
	x.want(exitOK, "abandon", "Table 1: the league refused it, so it is given up too. Its answer: chair 2 is wrong\nTable 2: sent.\n",
		"is closed: 2 tables count, 1 is missing.\nYou can start a new one at ")
}

// The server's word that another result counts for a table settles it.
func TestAnotherResultCounts(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2)
	x.want(exitNetwork, "league")
	x.server(func(s *leagueServer) { s.answer, s.returned[1] = nil, []byte("another computer's") })
	x.want(exitNetwork, "resume", "Table 2: sent.\n", "all 3 tables count", "; 1 the league has another result for.\n")
	if n := countRows(t, x.file(), "SELECT count(*) FROM tables WHERE state = 'other' AND table_no = 1"); n != 1 {
		t.Error("table 1 isn't saved as another's")
	}
}

// Tables set aside for the same reason share a line, and what to do about a
// computer short of memory is said once, if a table says it was. In the JSON
// each table has its own line.
func TestWhyTablesAreSetAside(t *testing.T) {
	t.Parallel()
	const (
		short = "it has no tries left. At least once this computer had no memory or thread to spare for a bot. A table has 3 tries"
		other = "it has no tries left. A table has 3 tries"
		close = "Close other programs before you play more."
	)
	for _, c := range []struct{ whys, lines []string }{
		{[]string{other, other, other}, []string{"Tables 1, 2 and 3 can't be finished, each for this reason: " + other}},
		{[]string{short, other, short}, []string{"Tables 1 and 3 can't be finished, each for this reason: " + short, "Table 2 can't be finished: " + other, close}},
		{[]string{short, short + ", too", other}, []string{"Table 1 can't be finished: " + short, "Table 2 can't be finished: " + short + ", too", "Table 3 can't be finished: " + other, close}},
	} {
		x := newSessionTest(t)
		x.s.answer = refusing(1, 2, 3)
		x.want(exitNetwork, "league")
		var each []string
		for i, why := range c.whys {
			x.exec(fmt.Sprintf("UPDATE tables SET state = 'set aside', why = '%s', upload = NULL WHERE table_no = %d", why, i+1))
			each = append(each, fmt.Sprintf("Table %d can't be finished: %s", i+1, why))
		}
		people := "\n" + strings.Join(c.lines, "\n") + "\n\n"
		x.want(exitOK, "status", "3 can't be finished.\n", people)
		x.want(exitLocal, "resume", people)
		b, err := json.Marshal(strings.Join(each, "\n"))
		if err != nil {
			t.Fatal(err)
		}
		x.want(exitOK, "status --json", `"cant_play":`+string(b))
	}
}

func TestAbandon(t *testing.T) {
	t.Parallel()
	t.Run("sends first", func(t *testing.T) {
		t.Parallel()
		x := newSessionTest(t)
		x.s.answer = refusing(2)
		x.want(exitNetwork, "league")
		x.exec("UPDATE tables SET state = 'set aside', why = 'its log is damaged', upload = NULL WHERE table_no = 2")
		x.want(exitOK, "status", "2 of 3 tables sent, 1 can't be finished.\n", "Table 2 can't be finished: its log is damaged\n", "\nGive it up:  "+x.typed("abandon")+"    (1 table would be missing: ")
		x.want(exitLocal, "resume", "botpoker resume: nothing was played\n", "Table 2 can't be finished")
		const why = "the session closed without it: its log is damaged"
		x.want(exitOK, "abandon", "is closed: 2 tables count, 1 is missing.\n", "not uploaded ("+why+")")
		if n := countRows(t, x.file(), "SELECT count(*) FROM session WHERE closed = 1"); n != 1 {
			t.Error("not saved as closed")
		}
		r, err := report.Read(filepath.Join(filepath.Dir(x.file()), "results.json"))
		if err != nil || r.Tables[1].NotUploaded != why {
			t.Errorf("results.json: %+v, %v", r.Tables, err)
		}
	})
	t.Run("its answer is lost", func(t *testing.T) {
		t.Parallel()
		x := newSessionTest(t)
		x.s.noStart, x.s.mute = true, true
		x.want(exitNetwork, "league")
		x.want(exitNetwork, "abandon", "Whether the session is closed isn't known: "+x.typed("status")+" says so")
		x.want(exitOK, "status", "You have no session open. The last one ended on ", "all 3 tables are missing")
		x.want(exitOK, "abandon", "There is nothing to give up.\n")
		if !slices.Equal(x.s.abandons, []int{3}) {
			t.Errorf("given up %v", x.s.abandons)
		}
	})
}

// Signed in as somebody else, a session here is neither asked about nor touched.
func TestAnotherSignIn(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	id, file := x.s.lastIssued.ID, x.file()
	saveSignIn(t, x.home, x.s.acc.base, x.s.acc.signIn(t, "Bea"), "Bea")
	x.s.acc.mu.Lock()
	x.s.acc.authorized = nil
	x.s.acc.mu.Unlock()
	const other = "This computer also has a session that you started with another sign-in or on another server.\n"
	x.want(exitOK, "status", "You have no session open.\n", other)
	x.want(exitUsage, "resume", other)
	x.want(exitOK, "abandon", other)
	x.s.acc.mu.Lock()
	for _, a := range x.s.acc.authorized {
		if strings.Contains(a, id) {
			t.Errorf("asked: %s", a)
		}
	}
	x.s.acc.mu.Unlock()
	if n := countRows(t, file, "SELECT count(*) FROM session WHERE closed = 0"); n != 1 {
		t.Error("saved as closed")
	}
	saveSignIn(t, x.home, x.s.acc.base, x.s.acc.signIn(t, "c"), "c")
	x.s.answer = nil
	x.want(exitOK, "resume")
	x.eachOnce()
}

// resume plays the copy that was saved, whatever became of the coach's files;
// without it, or with another play format, nothing can be played, and it says so.
func TestWhatCanBePlayed(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.noStart = true
	x.want(exitNetwork, "league")
	x.s.noStart = false
	copied := filepath.Join(x.home, "bots", x.mine.entry.Fingerprint)
	if err := errors.Join(os.Rename(copied, copied+"x"), os.RemoveAll(x.mine.data)); err != nil {
		t.Fatal(err)
	}
	x.want(exitLocal, "resume", "nothing was played", "The copy of your bot that this session plays can't be used: ", "\nGive it up:  botpoker abandon")
	if err := os.Rename(copied+"x", copied); err != nil {
		t.Fatal(err)
	}
	x.exec("UPDATE session SET play_format = 9999")
	x.want(exitLocal, "resume", "nothing was played", "The tables left can't be played with this botpoker: a newer version of botpoker began it")
	x.exec("UPDATE session SET play_format = NULL")
	x.want(exitOK, "resume")
	x.eachOnce()
}

// Only one botpoker plays here at a time, and status says that it does.
func TestTwoAtOnce(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.tables = 1
	var once sync.Once
	x.s.posted = func(int) {
		once.Do(func() {
			const busy = "botpoker is playing a league session on this computer already"
			var others sync.WaitGroup // each waits a while for its turn
			for _, c := range []struct {
				command string
				code    int
				words   []string
			}{{"status", exitOK, []string{"0 of 1 tables sent, 1 played but not sent yet.\n", "botpoker is playing it on this computer now."}},
				{"league", exitUsage, []string{busy}}, {"resume", exitUsage, []string{busy}}, {"abandon", exitUsage, []string{busy}}} {
				others.Go(func() {
					code, text := x.do(c.command)
					if code != c.code || slices.ContainsFunc(c.words, func(w string) bool { return !strings.Contains(text, w) }) {
						t.Errorf("%s: exit %d: %s", c.command, code, text)
					}
				})
			}
			others.Wait()
		})
	}
	x.want(exitOK, "league")
	x.eachOnce()
}

// A session given up from elsewhere ends the run at the next upload: no table
// starts after it.
func TestASessionClosedInPlay(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.tables, x.s.hands = 3*room.Threads(), 40
	var once sync.Once
	x.s.posted = func(int) { once.Do(func() { x.server(func(s *leagueServer) { s.close("abandoned") }) }) }
	x.want(exitNetwork, "league", "too late, the session has closed.\n", " tables are missing.\n")
	if n := len(x.s.uploads); n >= x.s.tables {
		t.Errorf("%d tables played", n)
	}
	if n := countRows(t, x.file(), "SELECT count(*) FROM tables WHERE state <> 'missing'"); n != 0 {
		t.Errorf("%d tables without the word", n)
	}
}

// A write fails while a table saved before it is being sent: nothing more is
// played, the coach is told, and resume does the rest.
func TestAFailedWriteWhileATableIsSent(t *testing.T) {
	testtier.Push(t)
	x := newSessionTest(t)
	x.s.hands, x.s.handsAt = 3000, map[int]int{1: 20}
	x.s.posted = func(n int) {
		if n != 1 {
			return
		}
		x.exec("CREATE TRIGGER full BEFORE INSERT ON hands BEGIN SELECT RAISE(FAIL, 'the disk is full'); END")
		time.Sleep(300 * time.Millisecond) // until the others have met it
	}
	x.want(exitLocal, "league", "the disk is full", "No hand that is saved is lost.", "botpoker resume")
	x.exec("DROP TRIGGER full")
	if len(x.s.counted()) != 1 {
		t.Errorf("%d counted", len(x.s.counted()))
	}
	x.want(exitOK, "resume")
	x.eachOnce()
}

// The server is asked about no more than it takes, and only about this
// session: a fixed count, so that a new question is a decision.
func TestWhatASessionAsks(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.want(exitOK, "league")
	id := x.s.lastIssued.ID
	got := map[string]int{}
	x.s.acc.mu.Lock()
	defer x.s.acc.mu.Unlock()
	for _, a := range x.s.acc.authorized {
		path, _, _ := strings.Cut(a, " ")
		if !strings.HasPrefix(path, "/v1/bots/") {
			got[strings.Replace(path, id, "ID", 1)]++
		}
	}
	want := map[string]int{"/v1/me": 1, "/v1/my/bots": 1, "/v1/pool": 1, "/v1/sessions": 1, "/v1/sessions/current": 5, "/v1/sessions/ID": 1,
		"/v1/sessions/ID/tables/1": 1, "/v1/sessions/ID/tables/2": 1, "/v1/sessions/ID/tables/3": 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("asked %v, not %v", got, want)
	}
}

// What was decided about the bots as the session was prepared holds for a later
// run: one that would not load sits out there too, and isn't asked for again.
func TestABotSitsOutAfterACutToo(t *testing.T) {
	testtier.Push(t)
	defer func(d time.Duration) { retryAfter = d }(retryAfter)
	retryAfter = 0
	x := newSessionTest(t)
	d := x.s.add(t, "late", bots(t)["nostart"]).entry.Fingerprint
	x.s.seating(d, x.mine)
	x.s.peaks = map[string]int64{x.mine.entry.Fingerprint: 40 << 20}
	x.killAtATable()
	x.want(exitOK, "resume", "Going on with session ")
	if x.s.asked[d] != 1 {
		t.Errorf("its files asked for %d times", x.s.asked[d])
	}
	memory := map[uint64]bool{}
	for n, u := range x.s.counted() {
		if f := u.Seats[slices.Index(x.s.issuedSession(t).Tables[n-1].Seats, d)]; f.FaultKind != "start" || f.BotHands != 0 {
			t.Errorf("table %d: %+v", n, f)
		}
		memory[u.Seats[0].MemoryLimit] = true
	}
	if len(memory) != 1 || memory[0] {
		t.Errorf("the coach's bot was allowed %v", memory)
	}
	x.eachOnce()
}

// An upload that fails as the tables are played is sent once more after them,
// by resume as by league.
func TestSentOnceMoreAfterPlay(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"league", "resume"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			if command == "resume" {
				x.s.noStart = true
				x.want(exitNetwork, "league")
				x.s.noStart = false
			}
			x.s.answer = func(n, try int) (int, string) {
				if n == 2 && try == 1 {
					return 503, `{"error":"down"}`
				}
				return 0, ""
			}
			x.want(exitOK, command, "Table 2: saved here; whether the league counted it is unknown: ", "Table 2: sent.\n", "all 3 tables count")
			x.eachOnce()
		})
	}
}

// A command's session closes as it works on it, and another computer opens the
// next one: that one isn't touched, and the coach reads how theirs ended.
func TestACommandKeepsToItsSession(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"abandon", "resume", "league"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			if command != "league" {
				x.s.answer = refusing(2, 3)
				x.want(exitNetwork, "league")
				x.s.answer = nil
			}
			uploads := len(x.s.uploads)
			var once sync.Once
			var first string
			x.s.posted = func(int) {
				once.Do(func() {
					x.server(func(s *leagueServer) {
						first = s.open.ID
						next := *s.open
						s.close("expired")
						next.ID = strings.Repeat("ab", 16)
						s.open, s.lastIssued, s.returned = &next, &next, map[int][]byte{}
					})
				})
			}
			code, says := exitNetwork, "Session %s is over: 1 table counts, 2 are missing.\n"
			switch command {
			case "abandon":
				code = exitOK
			case "league":
				says = "Session %s is over: all 3 tables are missing.\n"
			}
			text := x.want(code, command, "Another session has been opened since, and it was left alone: "+x.typed("status")+" shows it.\n")
			if want := fmt.Sprintf(says, first); !strings.Contains(text, want) {
				t.Errorf("%s doesn't say %q:\n%s", command, want, text)
			}
			if x.s.open == nil || len(x.s.abandons) != 0 || len(x.s.returned) != 0 {
				t.Errorf("%s: the other session: open %v, given up %v, %d tables", command, x.s.open != nil, x.s.abandons, len(x.s.returned))
			}
			if command != "league" && len(x.s.uploads) != uploads+1 {
				t.Errorf("%s: %d uploads after the close", command, len(x.s.uploads)-uploads-1)
			}
			x.want(exitOK, "status", "Session "+strings.Repeat("ab", 16)+" for ", "its database is missing")
		})
	}
}

// The same if the session had run out before the command.
func TestAbandonOfASessionThatRanOut(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	x.server(func(s *leagueServer) { s.close("expired") })
	x.want(exitOK, "abandon", "is over: 2 tables count, 1 is missing.\n", "There is nothing to give up.\n")
	if len(x.s.abandons) != 0 {
		t.Error("given up")
	}
}

// A session counts as closed here only once its report is written: a command
// that ends before that leaves it to the next one.
func TestTheReportComesBeforeClosed(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.noStart = true
	x.want(exitNetwork, "league")
	x.s.noStart = false
	dir := filepath.Dir(x.file())
	inTheWay := filepath.Join(dir, "results.json")
	if err := os.Mkdir(inTheWay, 0o700); err != nil {
		t.Fatal(err)
	}
	x.want(exitLocal, "resume", "all 3 tables count", "could not be saved")
	if n := countRows(t, x.file(), "SELECT count(*) FROM session WHERE closed = 1"); n != 0 {
		t.Error("closed without its report")
	}
	if err := os.Remove(inTheWay); err != nil {
		t.Fatal(err)
	}
	x.want(exitUsage, "resume", "all 3 tables count")
	if n := countRows(t, x.file(), "SELECT count(*) FROM session WHERE closed = 1"); n != 1 {
		t.Error("not closed")
	}
	for _, name := range []string{"results.json", "report.html"} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The server can't say what became of a session saved here: no command takes
// that for its end, and none starts or saves anything.
func TestNoWordOnASavedSession(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	x.server(func(s *leagueServer) { s.close("expired"); s.noWord = true })
	starts := len(x.s.starts)
	for _, command := range []string{"league", "resume", "abandon"} {
		x.want(exitNetwork, command)
	}
	if len(x.s.starts) != starts {
		t.Error("another session was asked for")
	}
	if n := countRows(t, x.file(), "SELECT count(*) FROM session WHERE closed = 1"); n != 0 {
		t.Error("closed without the server's word")
	}
	x.server(func(s *leagueServer) { s.noWord = false })
	x.want(exitUsage, "resume", "2 tables count, 1 is missing.")
}

// Another computer's result for a table arrives just before this one's.
func TestAnotherResultCameFirst(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	// The other tables wait until table 1 has its answer: the last one closes
	// the session.
	first := make(chan struct{})
	answered := sync.OnceFunc(func() { close(first) })
	x.s.posted = func(n int) {
		if n != 1 {
			<-first
			return
		}
		x.server(func(s *leagueServer) { s.returned[1] = []byte("another computer's") })
	}
	x.s.answered = func(n int) {
		if n == 1 {
			answered()
		}
	}
	x.want(exitNetwork, "league", "Table 1: the league has another result for it, which counts.\n", "all 3 tables count")
	if n := countRows(t, x.file(), "SELECT count(*) FROM tables WHERE state = 'other' AND table_no = 1"); n != 1 {
		t.Error("table 1 isn't saved as another's")
	}
}

// Whether a bot sits out is found once a session: resume doesn't ask again of
// one that did load, even if it wouldn't now.
func TestABotThatLoadedIsNotAskedAgain(t *testing.T) {
	testtier.Push(t)
	defer func(d time.Duration) { retryAfter = d }(retryAfter)
	retryAfter = 0
	x := newSessionTest(t)
	x.killAtATable()
	x.exec("UPDATE bots SET memory = 65536 WHERE own = 0")
	_, text := x.do("resume")
	if !strings.Contains(text, "Going on with session ") || strings.Contains(text, "sits out") {
		t.Error(text)
	}
}

// A proxy answers for the league as a table is sent. Whatever its status, that
// refuses nothing: abandon gives nothing up, resume plays on, and the other
// tables are sent.
func TestAProxyRefusesNoTable(t *testing.T) {
	t.Parallel()
	for _, status := range []int{400, 404, 408, 410, 413} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			x.s.noStart = true
			x.want(exitNetwork, "league")
			x.s.noStart = false
			x.s.answer = func(n, try int) (int, string) {
				if n == 1 {
					return status, proxyPage
				}
				return 0, ""
			}
			text := x.want(exitNetwork, "resume", "Table 1: not sent, but saved: ", "Table 2: sent.\n", "Table 3: sent.\n", "2 of 3 tables sent, 1 played but not sent yet.\n")
			if strings.Contains(text, "refused it") {
				t.Errorf("%d: %s", status, text)
			}
			x.want(exitNetwork, "abandon", "nothing was given up, as table 1 can't be sent now")
			if x.s.open == nil || len(x.s.abandons) != 0 {
				t.Fatalf("%d: given up", status)
			}
			x.s.answer = nil
			x.want(exitOK, "abandon", "Table 1: sent.\n", "all 3 tables count")
			x.eachOnce()
		})
	}
}

// abandon sends the tables after the one that a proxy answers for, too.
func TestAbandonSendsTheOthers(t *testing.T) {
	t.Parallel()
	for _, status := range []int{404, 410} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			x.s.answer = refusing(1, 2, 3)
			x.want(exitNetwork, "league")
			x.s.answer = func(n, try int) (int, string) {
				if n == 1 {
					return status, proxyPage
				}
				return 0, ""
			}
			x.want(exitNetwork, "abandon", "Table 1: not sent, but saved: ", "Table 2: sent.\n", "Table 3: sent.\n", "nothing was given up, as table 1 can't be sent now")
			if x.s.open == nil || len(x.s.abandons) != 0 {
				t.Fatalf("%d: given up", status)
			}
		})
	}
}

// A start goes through, but a proxy answers it: what is saved of it stays, and
// resume plays it.
func TestAProxyAnswersAStart(t *testing.T) {
	t.Parallel()
	for _, status := range []int{400, 404, 408, 409, 429} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			x.s.proxied = status
			x.want(exitNetwork, "league", "Whether the session started isn't known: "+x.typed("status")+" says so")
			x.want(exitOK, "resume", "all 3 tables count")
			x.eachOnce()
		})
	}
}

// The league's own refusal of a start leaves nothing behind.
func TestARefusedStartLeavesNoFolder(t *testing.T) {
	t.Parallel()
	for _, no := range []struct {
		status int
		body   string
	}{{409, `{"error":"no","pool":true}`}, {409, `{"error":"no","retired":true}`},
		{429, `{"error":"no","cooldown":true,"cooldown_until":"2099-01-01T00:00:00Z"}`}, {429, `{"error":"no","resting":true,"resting_until":"2099-01-01T00:00:00Z"}`}} {
		x := newSessionTest(t)
		x.s.refuse = func() (int, string) { return no.status, no.body }
		if code, text := x.do("league"); code == exitOK || strings.Contains(text, "isn't known") {
			t.Errorf("%s: exit %d: %s", no.body, code, text)
		}
		if left := glob(t, filepath.Join(x.home, "runs", "*")); len(left) != 0 {
			t.Errorf("%s: %v is left", no.body, left)
		}
	}
}

// Another program has the session's file locked: no command takes it for one
// that can't be read, and nothing is given up.
func TestALockedDatabase(t *testing.T) {
	testtier.Push(t) // each command waits 5 seconds for the file
	x := newSessionTest(t)
	x.s.answer = refusing(1)
	x.want(exitNetwork, "league")
	x.s.answer = nil
	other, err := sql.Open("sqlite", "file:"+x.file()+"?_pragma=locking_mode(EXCLUSIVE)&_txlock=exclusive")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.SetMaxOpenConns(1)
	held, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"abandon", "resume", "status"} {
		text := x.want(exitLocal, command, "another program has the session's file locked", "try again once that program lets go of it")
		if command == "status" != strings.Contains(text, "Look again:  "+x.typed("status")+"\n") || strings.Contains(text, "  botpoker abandon ") {
			t.Errorf("%s: %s", command, text)
		}
	}
	if x.s.open == nil || len(x.s.abandons) != 0 {
		t.Fatal("given up")
	}
	if err := errors.Join(held.Rollback(), other.Close()); err != nil {
		t.Fatal(err)
	}
	x.want(exitOK, "resume", "Table 1: sent.\n", "all 3 tables count")
	x.eachOnce()
}

// A database that can't be opened just now, though nothing is wrong with it,
// is no reason to lose what is played: abandon closes the session only once it
// was sent.
func TestADatabaseThatCantBeOpenedNow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		how         string
		word        string
		break_, fix func(x *sessionTest) error
	}{
		{"SQLite can't make its files", "The session was left as it is: fix that and run the command again. If it can't be fixed, move the folder ",
			func(x *sessionTest) error { return os.Mkdir(x.file()+"-wal", 0o700) },
			func(x *sessionTest) error { return os.Remove(x.file() + "-wal") }},
		{"no permission", "The session was left as it is: fix that and run the command again. If it can't be fixed, move the folder ",
			func(x *sessionTest) error { return os.Chmod(x.file(), 0) },
			func(x *sessionTest) error { return os.Chmod(x.file(), 0o600) }},
		{"a newer botpoker's", "update botpoker",
			func(x *sessionTest) error { x.exec("PRAGMA user_version = 99"); return nil },
			func(x *sessionTest) error {
				x.exec(fmt.Sprintf("PRAGMA user_version = %d", sessiondb.Format))
				return nil
			}},
	} {
		t.Run(c.how, func(t *testing.T) {
			t.Parallel()
			if c.how == "no permission" && (runtime.GOOS == "windows" || os.Getuid() == 0) {
				t.Skip("permissions keep nobody out here")
			}
			x := newSessionTest(t)
			x.s.answer = refusing(1, 2)
			x.want(exitNetwork, "league")
			x.s.answer = nil
			if err := c.break_(x); err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{"abandon", "resume", "league", "status"} {
				text := x.want(exitLocal, command, x.file(), c.word)
				if strings.Contains(text, "  botpoker abandon ") || strings.Contains(text, "left to play") {
					t.Errorf("%s: %s", command, text)
				}
			}
			x.wantUnknown(exitLocal, 1)
			if x.s.open == nil || len(x.s.abandons) != 0 {
				t.Fatal("given up")
			}
			if err := c.fix(x); err != nil {
				t.Fatal(err)
			}
			x.want(exitOK, "abandon", "Table 1: sent.\n", "Table 2: sent.\n", "all 3 tables count")
			x.eachOnce()
		})
	}
}

// wantUnknown is of `status --json` where how the tables stand here isn't known:
// it says so, and guesses at none.
func (x *sessionTest) wantUnknown(exit, sent int) {
	x.Helper()
	code, js, _ := x.env.botpoker("status", "--json")
	var out struct {
		Status map[string]any `json:"status"`
	}
	err := json.Unmarshal([]byte(js), &out)
	ok := err == nil && code == exit && out.Status["sent"] == float64(sent) && out.Status["tables"] == float64(len(x.s.lastIssued.Tables))
	for _, k := range []string{"played_not_sent", "to_play", "set_aside"} {
		v, there := out.Status[k]
		ok = ok && there && v == nil
	}
	if !ok {
		x.Errorf("exit %d, %v: %s", code, err, js)
	}
}

// The way out that the message names, for a database that never opens again.
func TestTheWayOutOfADatabaseThatNeverOpens(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2)
	x.want(exitNetwork, "league")
	x.s.answer = nil
	if err := os.Mkdir(x.file()+"-wal", 0o700); err != nil {
		t.Fatal(err)
	}
	text := x.want(exitLocal, "abandon")
	way := regexp.MustCompile(`move the folder (\S+) out of (.+): then (botpoker abandon --server \S+) gives the session up, without the tables that weren't sent\n`).FindStringSubmatch(text)
	if way == nil || x.s.open == nil {
		t.Fatalf("no way out, or given up: %s", text)
	}
	if err := os.Rename(filepath.Join(way[2], way[1]), filepath.Join(x.TempDir(), "away")); err != nil {
		t.Fatal(err)
	}
	sent := len(x.s.uploads)
	x.want(exitOK, "abandon", "Session "+x.s.lastIssued.ID+" is closed: 1 table counts, 2 are missing.\n")
	if x.s.open != nil || !slices.Equal(x.s.abandons, []int{2}) || len(x.s.uploads) != sent {
		t.Errorf("open %v, given up %v, %d uploads after %d", x.s.open != nil, x.s.abandons, len(x.s.uploads), sent)
	}
	x.want(exitOK, "status", "You have no session open.")
}

// A file that SQLite calls damaged is given up only if the disk can read it.
func TestADamagedDatabaseThatCantBeRead(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2)
	x.want(exitNetwork, "league")
	x.s.answer = nil
	good, err := os.ReadFile(x.file())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(x.file(), make([]byte, 9000), 0o600); err != nil {
		t.Fatal(err)
	}
	was := readThrough
	t.Cleanup(func() { readThrough = was })
	readThrough = func(file string) error {
		if file != x.file() {
			t.Errorf("read %s", file)
		}
		return &os.PathError{Op: "read", Path: file, Err: errors.New("the disk's error")}
	}
	for _, command := range []string{"abandon", "resume", "league", "status"} {
		x.want(exitLocal, command, x.file()+": the disk's error. The session was left as it is: fix that and run the command again.")
	}
	x.wantUnknown(exitLocal, 1)
	if x.s.open == nil || len(x.s.abandons) != 0 {
		t.Fatal("given up")
	}
	readThrough = was
	for _, wal := range []bool{false, true} { // each reads through, so it is damaged
		if wal {
			if err := os.WriteFile(x.file()+"-wal", make([]byte, 100), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := readThrough(x.file()); err != nil {
			t.Error(err)
		}
		os.Remove(x.file() + "-wal")
	}
	if err := os.Mkdir(x.file()+"-wal", 0o700); err != nil {
		t.Fatal(err)
	}
	if readThrough(x.file()) == nil {
		t.Error("a -wal that can't be read is no error")
	}
	os.Remove(x.file() + "-wal")
	if err := os.WriteFile(x.file(), good, 0o600); err != nil {
		t.Fatal(err)
	}
	x.want(exitOK, "abandon", "Table 1: sent.\n", "Table 2: sent.\n", "all 3 tables count")
	x.eachOnce()
}

// The same as abandon is at work: one table can't be sent, and then the
// database can't be opened.
func TestADatabaseThatCantBeOpenedAnyMore(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("permissions keep nobody out here")
	}
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2)
	x.want(exitNetwork, "league")
	x.s.answer = refusing(1)
	file := x.file()
	x.s.posted = func(int) { os.Chmod(file, 0) }
	x.want(exitLocal, "abandon", "The session was left as it is: fix that and run the command again. If it can't be fixed, move the folder ")
	if x.s.open == nil || len(x.s.abandons) != 0 {
		t.Fatal("given up")
	}
	x.s.posted, x.s.answer = nil, nil
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	x.want(exitOK, "abandon", "Table 1: sent.\n", "all 3 tables count")
	x.eachOnce()
}

// The reason a command gives is that of a table which can still be sent, not of
// one that the league refused.
func TestTheReasonIsTheUnsentTables(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(1, 2)
	x.want(exitNetwork, "league")
	x.s.answer = func(n, try int) (int, string) {
		switch n {
		case 1:
			return 400, `{"error":"not that one","bad_table":true}`
		case 2:
			return 503, `{"error":"down"}`
		}
		return 0, ""
	}
	for command, start := range map[string]string{"abandon": "botpoker abandon: nothing was given up; table 2 is saved here; whether the league counted it is unknown: ", "resume": "botpoker resume: table 2 is saved here; whether the league counted it is unknown: "} {
		text := x.want(exitNetwork, command, start)
		_, line, _ := strings.Cut(text, start)
		if line, _, _ = strings.Cut(line, "\n"); line == "" || strings.Contains(line, "not that one") {
			t.Errorf("%s: %s", command, text)
		}
	}
	if x.s.open == nil || len(x.s.abandons) != 0 {
		t.Fatal("given up")
	}
}

// league settles an older session, then can't start: the older one's report
// isn't named as that of a session that stays open.
func TestNoReportOfAnOlderSession(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(1)
	x.want(exitNetwork, "league")
	x.server(func(s *leagueServer) { s.close("expired"); s.refuse = func() (int, string) { return 503, "" } })
	text := x.want(exitNetwork, "league --json", " is over: ")
	if strings.Contains(text, "results_path") {
		t.Error(text)
	}
}

// Two people share a computer. When the league can't say who is signed in,
// the session shown may be the other's, so nothing that acts is offered.
func TestWhoseSessionIsNotKnown(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	saveSignIn(t, x.home, x.s.acc.base, x.s.acc.signIn(t, "Bea"), "Bea")
	x.s.acc.mu.Lock()
	x.s.acc.down = true
	x.s.acc.mu.Unlock()
	for _, command := range []string{"status", "resume", "abandon", "league"} {
		text := x.want(exitNetwork, command, "Whose session it is couldn't be checked either.\n", "2 of 3 tables sent, 1 played but not sent yet.\n", "Look again:  "+x.typed("status")+"\n")
		if strings.Contains(text, "  botpoker resume") || strings.Contains(text, "  botpoker abandon") {
			t.Errorf("%s: %s", command, text)
		}
	}
	// Nor is it known whose session botpoker plays here now.
	unlock, err := sessiondb.Lock(x.home)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if text := x.want(exitNetwork, "status", "Look again:  "+x.typed("status")+"\n"); strings.Contains(text, "playing it") {
		t.Error(text)
	}
}

// After Ctrl-C no try of an upload starts.
func TestNoUploadStartsAfterCtrlC(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	db, err := sessiondb.Open(x.file())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := client.New(x.s.acc.base)
	if err != nil {
		t.Fatal(err)
	}
	s := &sessionRun{db: db, signed: c.WithToken(x.s.acc.signIn(t, "c")), a: &account{}, log: io.Discard, why: map[int]string{}, refused: map[int]bool{}}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	tried := len(x.s.uploads)
	if closed, err := s.sendTable(ctx, x.s.lastIssued.ID, 2, nil); closed || err != nil || s.why[2] == "" || s.refused[2] {
		t.Errorf("closed %v, %v, %q, refused %v", closed, err, s.why[2], s.refused[2])
	}
	if len(x.s.uploads) != tried {
		t.Error("sent")
	}
}

// A copy of the folder, from a start without its answer, has sent table 1:
// the folder it was copied from doesn't play that one again.
func TestATableSentFromACopy(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.noStart = true
	x.want(exitNetwork, "league")
	x.s.noStart = false
	first := x.home
	x.home = x.copyHome()
	x.env[state.HomeEnv] = x.home
	x.s.answer = refusing(2, 3)
	x.want(exitNetwork, "resume", "1 of 3 tables sent, 2 played but not sent yet.\n")
	x.s.answer = nil
	x.home, x.env[state.HomeEnv] = first, first
	x.want(exitOK, "status", "1 of 3 tables sent, 2 left to play.\n")
	before := len(x.s.uploads)
	x.want(exitNetwork, "resume", "all 3 tables count", "the league has another result")
	if len(x.s.uploads) != before+2 {
		t.Errorf("%d tables sent, not 2", len(x.s.uploads)-before)
	}
	x.eachOnce()
}

// A session given up with nothing played: its report says that it is over, and
// has one line for each table.
func TestAbandonWithNothingPlayed(t *testing.T) {
	x := newSessionTest(t)
	x.s.noStart = true
	x.want(exitNetwork, "league")
	x.s.noStart = false
	text := x.want(exitOK, "abandon", "is closed: all 3 tables are missing.\n", "3 tables: 3 missing.\n", "The session is over, and no table was finished here, so there is no result to show.\n")
	if n := strings.Count(text, "the session closed without it"); n != 3 || strings.Contains(text, "yet") {
		t.Errorf("%d lines for 3 tables:\n%s", n, text)
	}
	for n := 1; n <= 3; n++ {
		if strings.Count(text, fmt.Sprintf("Table %d", n)) != 1 {
			t.Errorf("table %d has more than one line:\n%s", n, text)
		}
	}
}

// A copy of the folder has sent table 1, and the session is given up in the
// first folder, where no table was prepared: the report has it as the league does.
func TestAbandonAfterACopySentATable(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.noStart = true
	x.want(exitNetwork, "league")
	x.s.noStart = false
	first := x.home
	x.home = x.copyHome()
	x.env[state.HomeEnv] = x.home
	x.s.answer = refusing(2, 3)
	x.want(exitNetwork, "resume", "1 of 3 tables sent, 2 played but not sent yet.\n")
	x.s.answer = nil
	x.home, x.env[state.HomeEnv] = first, first
	x.want(exitOK, "abandon", "is closed: 1 table counts, 2 are missing.\n", "3 tables: 1 the league has another result for; 2 missing.\n")
	r, err := report.Read(filepath.Join(filepath.Dir(x.file()), "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []report.State{report.OtherResult, report.Missing, report.Missing} {
		if is := r.Tables[i]; is.State != want || (is.NotScored != "") != (want == report.OtherResult) {
			t.Errorf("table %d: %+v, want %s", i+1, is, want)
		}
	}
}

func TestUploadUncertaintySurvivesLaterRefusal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name       string
		status     int
		body, want string
		unknown    bool
	}{
		{"sign-in", 401, `{"error":"sign in"}`, "the server no longer takes your sign-in", true},
		{"address list", 403, `{"error":"not open to this address"}`, "403 Forbidden", true},
		{"upgrade", 426, `{"error":"upgrade"}`, "426 Upgrade Required", true},
		{"bad table", 400, `{"error":"bad table","bad_table":true}`, "the league refused it", false},
		{"too late", 410, `{"error":"too late","too_late":true}`, "too late, the session has closed", false},
		{"counted", 0, "", "sent.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			x := newSessionTest(t)
			x.s.answer = refusing(2)
			x.want(exitNetwork, "league")
			db, err := sessiondb.Open(x.file())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			cl, err := client.New(x.s.acc.base)
			if err != nil {
				t.Fatal(err)
			}
			for _, retryInCall := range []bool{true, false} {
				if c.status == 0 && !retryInCall {
					continue
				} // the previous case settled this table
				var log strings.Builder
				s := &sessionRun{db: db, signed: cl.WithToken(x.s.acc.signIn(t, "c")), a: &account{}, log: &log, why: map[int]string{}, refused: map[int]bool{}}
				x.server(func(server *leagueServer) {
					first := server.tries[2] + 1
					server.answer = func(n, try int) (int, string) {
						if try == first {
							return noAnswer, ""
						}
						return c.status, c.body
					}
				})
				var waits []time.Duration
				if retryInCall {
					waits = []time.Duration{0}
				} else {
					if _, err := s.sendTable(context.Background(), x.s.lastIssued.ID, 2, nil); err != nil {
						t.Fatal(err)
					}
					if !strings.Contains(log.String(), "whether the league counted it is unknown") {
						t.Fatal(log.String())
					}
					log.Reset()
				}
				if _, err := s.sendTable(context.Background(), x.s.lastIssued.ID, 2, waits); err != nil {
					t.Fatal(err)
				}
				const unknown = "whether the league counted it is unknown"
				if got := log.String(); !strings.Contains(got, c.want) || strings.Contains(got, unknown) != c.unknown || strings.Contains(s.why[2], unknown) != c.unknown {
					t.Errorf("retry in call %v: log %q, reason %q", retryInCall, got, s.why[2])
				}
			}
		})
	}
}

func TestUploadOfflineBeforeAndAfterLostAnswer(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.s.answer = refusing(2)
	x.want(exitNetwork, "league")
	db, err := sessiondb.Open(x.file())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	offline, err := client.New("http://127.0.0.1:1") // nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	online, err := client.New(x.s.acc.base)
	if err != nil {
		t.Fatal(err)
	}
	online = online.WithToken(x.s.acc.signIn(t, "c"))
	var log strings.Builder
	s := &sessionRun{db: db, log: &log, why: map[int]string{}, refused: map[int]bool{}}
	for _, status := range []int{403, 429} {
		x.server(func(server *leagueServer) {
			server.answer = func(int, int) (int, string) { return status, `{"error":"not now"}` }
		})
		s.signed = online
		log.Reset()
		if _, err := s.sendTable(context.Background(), x.s.lastIssued.ID, 2, nil); err != nil {
			t.Fatal(err)
		}
		if got := log.String(); !strings.HasPrefix(got, "Table 2: not sent, but saved: ") || !strings.Contains(got, http.StatusText(status)) || s.uncertain[2] {
			t.Errorf("first HTTP %d: log %q, uncertain %v", status, got, s.uncertain[2])
		}
	}
	x.server(func(server *leagueServer) {
		server.answer = func(int, int) (int, string) { return noAnswer, "" }
	})
	for _, tc := range []struct {
		name    string
		c       *client.Client
		unknown bool
		cause   string
	}{
		{"offline first", offline, false, "connect"},
		{"answer lost", online, true, "EOF"},
		{"offline later", offline, true, "connect"},
	} {
		s.signed = tc.c
		log.Reset()
		if _, err := s.sendTable(context.Background(), x.s.lastIssued.ID, 2, nil); err != nil {
			t.Fatal(err)
		}
		want := "not sent, but saved: "
		if tc.unknown {
			want = report.UploadUnknown
		}
		if got := log.String(); !strings.HasPrefix(got, "Table 2: "+want) || !strings.Contains(got, tc.cause) || s.uncertain[2] != tc.unknown {
			t.Errorf("%s: log %q, uncertain %v", tc.name, got, s.uncertain[2])
		}
	}
}
