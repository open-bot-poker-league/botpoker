package sessiondb

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
)

const id = "0123456789abcdef0123456789abcdef"

func made(t *testing.T) (*DB, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "a%b#c", "1-league-"+id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, File)
	d, err := Create(path, Session{ID: id, Server: "s", Account: "a", Challenger: "c", StartKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, path
}

func prepared(t *testing.T) (*DB, string) {
	t.Helper()
	d, path := made(t)
	bots := make([]Bot, 6)
	for i := range bots {
		bots[i] = Bot{Fingerprint: fmt.Sprint("f", i), Name: fmt.Sprint("b", i), Memory: 1 << 20}
	}
	var tables []Table
	for n := 1; n <= 3; n++ {
		tables = append(tables, Table{Table: n, Seed: 1<<63 + uint64(n), Hands: 40, Chairs: []int{1, 2, 3, 4, 5, 0}})
	}
	if err := errors.Join(d.SaveTicket([]byte("{}")), d.Prepare(1, bots, tables)); err != nil {
		t.Fatal(err)
	}
	return d, path
}

func count(t *testing.T, path, q string) (n int) {
	t.Helper()
	uri, err := sqlitefile.URI(path, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func line(table, hand int) session.HandLine {
	return session.HandLine{Table: table, Hand: hand, Seats: []session.HandSeat{{Name: "x"}}, Events: []session.Event{{Kind: "fold"}}}
}

func finish(d *DB, table, hand int) error {
	return d.Finish(tablelog.Line{Seq: hand}, line(table, hand), []byte("u"), []byte("{}"))
}

// Tables write at once, and a reader sees every hand that SaveHand returned
// for, while the file is still open.
func TestTablesWriteAtOnce(t *testing.T) {
	d, path := prepared(t)
	var wg sync.WaitGroup
	for n := 1; n <= 3; n++ {
		wg.Go(func() {
			for h := 1; h <= 40; h++ {
				if err := d.SaveHand(tablelog.Line{Seq: h, Text: "hand", Sum: "s"}, line(n, h)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for _, q := range []string{"hands", "events", "seats", "actions"} {
		if n := count(t, path, "SELECT count(*) FROM "+q); n != 120 {
			t.Errorf("%d rows of %s, not 120", n, q)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if d, err := Open(path); err != nil {
		t.Fatal(err)
	} else {
		d.Close()
	}
}

// A short lock held by another SQLite connection must not interrupt a session.
func TestSessionWaitsForSQLiteLock(t *testing.T) {
	for _, opening := range []bool{true, false} {
		name := "write"
		if opening {
			name = "open"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, path := made(t)
			query := "_txlock=immediate"
			if opening {
				if err := d.Close(); err != nil {
					t.Fatal(err)
				}
				query = "_pragma=locking_mode(EXCLUSIVE)&_txlock=exclusive"
			}
			uri, err := sqlitefile.URI(path, query)
			if err != nil {
				t.Fatal(err)
			}
			other, err := sql.Open("sqlite", uri)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			held, err := other.Begin()
			if err != nil {
				t.Fatal(err)
			}
			unlocked := make(chan error, 1)
			const hold = 50 * time.Millisecond
			start := time.Now()
			time.AfterFunc(hold, func() {
				// Exclusive locking mode keeps the lock past rollback, until close.
				unlocked <- errors.Join(held.Rollback(), other.Close())
			})
			const ticket = `{"saved":true}`
			if opening {
				d, err = Open(path)
				if err == nil {
					defer d.Close()
				}
			} else {
				err = d.SaveTicket([]byte(ticket))
			}
			elapsed := time.Since(start)
			if unlockErr := <-unlocked; unlockErr != nil {
				t.Fatal(unlockErr)
			}
			if err != nil || elapsed < hold {
				t.Fatalf("%s returned after %v with lock held for at least %v: %v", name, elapsed, hold, err)
			}
			if opening {
				if err := d.SaveTicket([]byte(ticket)); err != nil {
					t.Fatal(err)
				}
			}
			var got string
			if err := d.db.QueryRow("SELECT ticket FROM session").Scan(&got); err != nil || got != ticket {
				t.Fatalf("saved ticket = %q, want %q: %v", got, ticket, err)
			}
		})
	}
}

// Plan gives back what Prepare took, with the lines saved since, but for the
// tables that are over.
func TestPlan(t *testing.T) {
	d, path := made(t)
	bots := []Bot{{Fingerprint: "f0", Name: "b0", Version: "1", Own: true, Memory: 5}, {Fingerprint: "f1", Name: "b1", Memory: 6, OutKind: "trap", OutWhy: "gone"}}
	tables := []Table{{Table: 1, Seed: 1, Hands: 2, Chairs: []int{1, 0}}, {Table: 4, Seed: 1<<64 - 1, Hands: 3, Chairs: []int{0, 1}}, {Table: 5, Seed: 2, Hands: 1, Chairs: []int{1, 1}}}
	lines := []tablelog.Line{{Seq: 1, Text: "try", Sum: "a"}, {Seq: 2, Text: "hand", Sum: "b"}}
	if err := errors.Join(d.Prepare(7, bots, tables), d.PutAside(5, "x"), d.SaveLine(4, lines[0]), d.SaveHand(lines[1], line(4, 1)), finish(d, 1, 1), d.Close()); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	tables[1].Lines = lines
	format, gotBots, gotTables, err := d.Plan()
	if err != nil || format != 7 || !reflect.DeepEqual(gotBots, bots) || !reflect.DeepEqual(gotTables, tables[1:2]) {
		t.Errorf("%v, format %d\n%+v\n%+v", err, format, gotBots, gotTables)
	}
}

// A hand that can't be saved whole isn't saved in part, and nothing is written
// after it.
func TestAFailedWriteIsTheLast(t *testing.T) {
	d, path := prepared(t)
	bad := line(1, 1)
	bad.Events = append(bad.Events, session.Event{Round: 9})
	err := d.SaveHand(tablelog.Line{Seq: 1}, bad)
	if err == nil {
		t.Fatal("a bad hand was saved")
	}
	if got := d.SaveHand(tablelog.Line{Seq: 1}, line(1, 1)); got != err {
		t.Errorf("then %v, not %v", got, err)
	}
	if n := count(t, path, "SELECT (SELECT count(*) FROM hands) + (SELECT count(*) FROM events)"); n != 0 {
		t.Errorf("%d rows were left", n)
	}
}

// A table has one state, and only the steps there are.
func TestStates(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(*DB) error
		ok   bool
	}{
		{"finished, counted", func(d *DB) error {
			return errors.Join(finish(d, 1, 40), d.Settle(false, Word{1, Counted, []byte("a")}))
		}, true},
		{"set aside, missing", func(d *DB) error { return errors.Join(d.PutAside(1, "why"), d.Settle(false, Word{1, Missing, nil})) }, true},
		{"finished twice", func(d *DB) error { return errors.Join(finish(d, 1, 40), finish(d, 1, 41)) }, false},
		{"finished, set aside", func(d *DB) error { return errors.Join(finish(d, 1, 40), d.PutAside(1, "why")) }, false},
		{"settled twice", func(d *DB) error {
			return errors.Join(d.Settle(false, Word{1, Missing, nil}), d.Settle(false, Word{1, Counted, nil}))
		}, false},
		{"closed", func(d *DB) error {
			return d.Settle(true, Word{1, Missing, nil}, Word{2, Missing, nil}, Word{3, Counted, nil})
		}, true},
		{"closed with a table unsettled", func(d *DB) error { return d.Settle(true, Word{1, Missing, nil}, Word{3, Counted, nil}) }, false},
		{"no such table", func(d *DB) error { return finish(d, 9, 40) }, false},
		{"prepared twice", func(d *DB) error { return d.Prepare(1, nil, nil) }, false},
		{"another ticket", func(d *DB) error { return d.SaveTicket([]byte("x")) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, _ := prepared(t)
			if err := c.do(d); (err == nil) != c.ok {
				t.Error(err)
			}
		})
	}
}

// A change that must last is forced, and one that shares its transaction with a
// hand too; a hand alone isn't.
func TestForced(t *testing.T) {
	d, _ := prepared(t)
	loose, firm := &change{loose: true}, &change{}
	for _, c := range []struct {
		all  []*change
		want int // PRAGMA synchronous: 1 NORMAL, 2 FULL
	}{{[]*change{loose}, 1}, {[]*change{firm}, 2}, {[]*change{loose, firm}, 2}, {[]*change{loose, loose}, 1}} {
		got := 0
		for _, x := range c.all {
			x.do = func(t tx) error { return t.QueryRow("PRAGMA synchronous").Scan(&got) }
		}
		if err := d.commit(c.all); err != nil || got != c.want {
			t.Errorf("synchronous %d, not %d: %v", got, c.want, err)
		}
	}
	saves := func(what string, want int, err error) {
		got := 0
		if err = errors.Join(err, d.db.QueryRow("PRAGMA synchronous").Scan(&got)); err != nil || got != want {
			t.Errorf("%s: synchronous %d, not %d: %v", what, got, want, err)
		}
	}
	saves("a line", 2, d.SaveLine(1, tablelog.Line{Seq: 1}))
	saves("a hand", 1, d.SaveHand(tablelog.Line{Seq: 2}, line(1, 1)))
	saves("the last hand", 2, d.Finish(tablelog.Line{Seq: 3}, line(1, 2), nil, []byte("{}")))
	saves("figures", 2, d.SaveFigures(2, 0, []byte("{}")))
}

// A session can close before it was prepared: it has no tables then.
func TestClosedBeforePrepared(t *testing.T) {
	d, path := made(t)
	if err := errors.Join(d.SaveTicket([]byte("{}")), d.Settle(true)); err != nil {
		t.Fatal(err)
	}
	got, err := List(filepath.Dir(filepath.Dir(path)))
	if err != nil || len(got) != 1 || !got[0].Closed || got[0].PlayFormat != 0 || got[0].Tables != nil {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestOpenRefuses(t *testing.T) {
	for _, c := range []struct {
		name, sql string
		want      error
	}{
		{"newer", "PRAGMA user_version = 99", ErrNewer},
		{"another program's", "PRAGMA application_id = 1", ErrDamaged},
		{"without a table", "DROP TABLE pots", ErrDamaged},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, path := made(t)
			if _, err := d.db.Exec(c.sql); err != nil {
				t.Fatal(err)
			}
			d.Close()
			if _, err := Open(path); !errors.Is(err, c.want) {
				t.Errorf("%v, not %v", err, c.want)
			}
		})
	}
	for _, q := range []string{"DROP TABLE tables", "PRAGMA ignore_check_constraints = 1; UPDATE session SET closed = 7"} {
		d, path := made(t)
		if _, err := d.db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
		d.Close()
		if h, err := look(path); !errors.Is(err, ErrDamaged) {
			t.Errorf("after %s: %+v, %v", q, h, err)
		}
	}
	t.Run("damaged", func(t *testing.T) {
		d, path := prepared(t)
		d.Close()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i := 5000; i < len(b); i++ {
			b[i] = 0xff
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); !errors.Is(err, ErrDamaged) {
			t.Errorf("%v, not ErrDamaged", err)
		}
	})
	// A file cut off as it was made: before SQLite wrote to it, and after.
	t.Run("not begun", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "x.sqlite")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the first Open leaves a file in WAL mode, with no tables
			if _, err := Open(path); !errors.Is(err, ErrNotBegun) {
				t.Errorf("%v, not ErrNotBegun", err)
			}
		}
	})
	t.Run("another session's folder", func(t *testing.T) {
		if _, err := Create(filepath.Join(t.TempDir(), File), Session{ID: id}); err == nil {
			t.Error("made")
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := Open(filepath.Join(t.TempDir(), "x.sqlite")); !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	t.Run("there already", func(t *testing.T) {
		_, path := made(t)
		if _, err := Create(path, Session{}); !errors.Is(err, os.ErrExist) {
			t.Error(err)
		}
	})
}

// List says how each league session stands, also while its file is open, and
// names one whose file can't be read. Other folders aren't its business.
// List shows each session as it stood at one moment, though it is written to
// meanwhile: here a closed one has no table to play.
func TestListIsOfOneMoment(t *testing.T) {
	d, path := prepared(t)
	set := func(closed bool, s State) error {
		return d.force(func(t tx) error {
			if _, err := t.Exec("UPDATE session SET closed = ?", closed); err != nil {
				return err
			}
			_, err := t.Exec("UPDATE tables SET state = ?", s)
			return err
		})
	}
	stop, ended := make(chan struct{}), make(chan error)
	go func() {
		var err error
		for closed := true; err == nil; closed = !closed {
			select {
			case <-stop:
				ended <- nil
				return
			default:
			}
			err = set(closed, map[bool]State{true: SetAside, false: ToPlay}[closed])
		}
		<-stop
		ended <- err
	}()
	for range 300 {
		h, err := look(path)
		if err != nil || len(h.Tables) != 3 || h.Closed == (h.Tables[0].State == ToPlay) {
			t.Errorf("closed %v, %v, %v", h.Closed, h.Tables, err)
			break
		}
	}
	close(stop)
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func TestList(t *testing.T) {
	d, path := prepared(t)
	runs := filepath.Dir(filepath.Dir(path))
	if err := errors.Join(finish(d, 2, 40), d.PutAside(3, "why")); err != nil {
		t.Fatal(err)
	}
	bad, empty := "ffff456789abcdef0123456789abcdef", "eeee456789abcdef0123456789abcdef"
	for name, data := range map[string]string{"2-league-" + bad: "not a database, and long enough", "3-league-" + empty: "", "4-table": "x", "1-league-" + id + " copy": "x"} {
		if err := os.Mkdir(filepath.Join(runs, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runs, name, File), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := List(runs)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	want := Here{File: path, Session: Session{id, "s", "a", "c", "k"}, Ticket: []byte("{}"), PlayFormat: 1,
		Tables: []TableState{{1, ToPlay, ""}, {2, Finished, ""}, {3, SetAside, "why"}}}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("%+v, not %+v", got[0], want)
	}
	if got[1].ID != bad || !errors.Is(got[1].Bad, ErrDamaged) {
		t.Errorf("%+v", got[1])
	}
	if b, err := d.Upload(2); err != nil || string(b) != "u" {
		t.Errorf("%q, %v", b, err)
	}
	if none, err := List(filepath.Join(runs, "none")); err != nil || none != nil {
		t.Error(none, err)
	}
}

// A status takes the lock for a moment to look: a league that starts just then
// waits for it. One that plays keeps it, and the next is told so.
func TestLockWaitsAMoment(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("a second lock: %v", err)
	}
	time.AfterFunc(200*time.Millisecond, func() { unlock() })
	again, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := again(); err != nil {
		t.Error(err)
	}
}

// quick_check says in one way that a page has something wrong in it and that it
// couldn't be read just now. Only the first is damage.
func TestAPageThatCantBeReadNow(t *testing.T) {
	const at = "*** in database main ***\nTree 9 page 27: "
	for found, damaged := range map[string]bool{
		at + "unable to get the page. error code=8458": false, // SQLITE_IOERR_...: the disk's
		at + "unable to get the page. error code=10":   false,
		at + "failed to get page 31":                   false,
		at + "unable to get the page. error code=11":   true, // SQLITE_CORRUPT
		at + "btreeInitPage() returns error code 11":   true,
		"row 3 missing from index x":                   true,
	} {
		if err := wrong(found); errors.Is(err, ErrDamaged) != damaged {
			t.Errorf("%q: %v", found, err)
		}
	}
}

// Damage counts only if a second try finds it too: SQLite may say the same of a
// read that failed once.
func TestDamageIsLookedForTwice(t *testing.T) {
	other := errors.New("not damage")
	for _, c := range []struct {
		finds []error // each try's
		want  error
		tries int
	}{
		{[]error{nil}, nil, 1},
		{[]error{ErrDamaged, nil}, nil, 2},
		{[]error{ErrDamaged, other}, other, 2},
		{[]error{ErrDamaged, ErrDamaged}, ErrDamaged, 2},
		{[]error{other}, other, 1},
	} {
		tries := 0
		got, err := sure(func() (int, error) {
			tries++
			return tries, c.finds[tries-1]
		})
		if err != c.want || got != c.tries || tries != c.tries {
			t.Errorf("%v: %v after %d tries, not %v after %d", c.finds, err, tries, c.want, c.tries)
		}
	}
}
