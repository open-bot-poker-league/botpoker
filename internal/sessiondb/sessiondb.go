// Package sessiondb is the one file a League Session, or a starter or table
// run, is kept in: what the server issued, how each table stands, what
// happened at it and every hand. Nothing else is ever read back.
//
//	session  one row: id, server, account, challenger (its fingerprint), start_key,
//	         ticket (as received, null until it came), play_format (null until
//	         the session is prepared), closed (the server's last
//	         word), big_blind (chips)
//	bots     n (0 is the challenger), fingerprint, name, version, own, memory
//	         (its limit in bytes), out_kind, out_why (why a stand-in plays for
//	         it from the start, else null)
//	tables   table_no, seed, hands (its full length), state (State), why,
//	         upload (the exact bytes for the server), answer (the server's)
//	chairs   table_no, chair, bot (its n): who sits where
//	events   table_no, seq, line, sum: the table's log (package tablelog)
//	hands    table_no, hand, button, board ("Ah Kd 7c ..." or ""), showdown,
//	         returned_chair, returned_amount (an uncalled bet given back)
//	seats    table_no, hand, chair, entry (the chair's number for its bot, 6 or
//	         more for a stand-in), name, cards ("Ah Kd"), start, stack
//	         (after the hand), off, put, won, net (won - put), folded, all_in
//	actions  table_no, hand, n (from 0), street (preflop, flop, turn, river),
//	         chair, kind (fold, check, call, bet, raise), to (the chair's chips
//	         in the street after it), cost (chips it added), all_in
//	blinds   table_no, hand, chair, amount
//	pots     table_no, hand, n, amount, eligible (chairs, "0 3 4")
//	runs     run, started, version, ended (why, null while it goes on)
//	figures  table_no, hands, data: what a report needs and hands don't show
//
// Tables and hands are numbered from 1, chairs from 0.
//
// Each method that writes is one transaction. When it returns, a kill takes
// none of it back, and but for SaveHand's a power cut doesn't either. A forced
// write takes every hand before it to the disk too, and so does SQLite itself
// each time its write-ahead log has grown to 1000 pages, so a power cut costs
// the last hands at most, and never one from the middle.
package sessiondb

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
)

// Format is the version of the tables above, the file's user_version.
const Format = 1

// appID marks a SQLite file as one of these ("obpl").
const appID = 0x6f62706c

const schema = `
CREATE TABLE session (one INTEGER PRIMARY KEY CHECK (one = 1), id TEXT NOT NULL, server TEXT NOT NULL, account TEXT NOT NULL,
    challenger TEXT NOT NULL, start_key TEXT NOT NULL, ticket BLOB, play_format INTEGER,
    closed INTEGER NOT NULL DEFAULT 0, big_blind INTEGER NOT NULL);
CREATE TABLE bots (n INTEGER PRIMARY KEY, fingerprint TEXT NOT NULL, name TEXT NOT NULL, version TEXT NOT NULL,
    own INTEGER NOT NULL, memory INTEGER NOT NULL, out_kind TEXT, out_why TEXT);
CREATE TABLE tables (table_no INTEGER PRIMARY KEY, seed TEXT NOT NULL, hands INTEGER NOT NULL,
    state TEXT NOT NULL, why TEXT NOT NULL DEFAULT '', upload BLOB, answer BLOB);
CREATE TABLE chairs (table_no INTEGER NOT NULL, chair INTEGER NOT NULL, bot INTEGER NOT NULL,
    PRIMARY KEY (table_no, chair)) WITHOUT ROWID;
CREATE TABLE events (table_no INTEGER NOT NULL, seq INTEGER NOT NULL, line TEXT NOT NULL, sum TEXT NOT NULL,
    PRIMARY KEY (table_no, seq)) WITHOUT ROWID;
CREATE TABLE hands (table_no INTEGER NOT NULL, hand INTEGER NOT NULL, button INTEGER NOT NULL, board TEXT NOT NULL,
    showdown INTEGER NOT NULL, returned_chair INTEGER, returned_amount INTEGER,
    PRIMARY KEY (table_no, hand)) WITHOUT ROWID;
CREATE TABLE seats (table_no INTEGER NOT NULL, hand INTEGER NOT NULL, chair INTEGER NOT NULL, entry INTEGER NOT NULL,
    name TEXT NOT NULL, cards TEXT NOT NULL, start INTEGER NOT NULL, stack INTEGER NOT NULL, off INTEGER NOT NULL,
    put INTEGER NOT NULL, won INTEGER NOT NULL, net INTEGER NOT NULL, folded INTEGER NOT NULL, all_in INTEGER NOT NULL,
    PRIMARY KEY (table_no, hand, chair)) WITHOUT ROWID;
CREATE TABLE actions (table_no INTEGER NOT NULL, hand INTEGER NOT NULL, n INTEGER NOT NULL, street TEXT NOT NULL,
    chair INTEGER NOT NULL, kind TEXT NOT NULL, "to" INTEGER NOT NULL, cost INTEGER NOT NULL, all_in INTEGER NOT NULL,
    PRIMARY KEY (table_no, hand, n)) WITHOUT ROWID;
CREATE TABLE blinds (table_no INTEGER NOT NULL, hand INTEGER NOT NULL, chair INTEGER NOT NULL, amount INTEGER NOT NULL,
    PRIMARY KEY (table_no, hand, chair)) WITHOUT ROWID;
CREATE TABLE pots (table_no INTEGER NOT NULL, hand INTEGER NOT NULL, n INTEGER NOT NULL, amount INTEGER NOT NULL,
    eligible TEXT NOT NULL, PRIMARY KEY (table_no, hand, n)) WITHOUT ROWID;
CREATE TABLE runs (run INTEGER PRIMARY KEY, started TEXT NOT NULL, version TEXT NOT NULL, ended TEXT);
CREATE TABLE figures (table_no INTEGER PRIMARY KEY, hands INTEGER NOT NULL, data BLOB NOT NULL);
`

var (
	// ErrDamaged is a file that can't be trusted. Nothing here removes it.
	ErrDamaged = errors.New("the session's file is damaged")
	// ErrNotBegun is a file cut off as it was made. Nothing was ever sent to
	// the server from it.
	ErrNotBegun = errors.New("the session's file was never begun")
	// ErrNewer is a file of a later version of botpoker.
	ErrNewer = errors.New("the session's file is from a newer botpoker")
	// ErrBusy is a file that another program holds locked.
	ErrBusy = errors.New("another program has the session's file locked")
	// ErrLocked means another command holds the home run lock.
	ErrLocked = errors.New("another run is using this botpoker home")
	// ErrNoWAL is a folder in which SQLite can't keep its write-ahead log.
	ErrNoWAL = errors.New("this folder can't hold a session's file: it needs a disk of this computer")
)

// State is how a table stands: the only place that says so.
type State string

const (
	ToPlay   State = "to play"
	Finished State = "finished"  // every hand played, the upload saved
	Counted  State = "counted"   // the server has our upload
	Other    State = "other"     // the server settled it with another result than ours
	Missing  State = "missing"   // the server closed it without a result
	SetAside State = "set aside" // it can never be finished here
)

// DB is an open file. Its methods may be called at once from several
// goroutines. After one fails every later one returns that error: what the
// file holds is known again only when it is next opened.
type DB struct {
	path string
	db   *sql.DB
	ins  map[string]*sql.Stmt

	mu      sync.Mutex // guards waiting
	waiting []*change
	turn    sync.Mutex // held to write; guards err and each change's done and err
	err     error
}

// change is one method's writes.
type change struct {
	do    func(tx) error
	loose bool // a power cut may take it back
	done  bool
	err   error
}

// File is the name of the file in its folder.
const File = "session.sqlite"

// idOf is the league session whose file path is, by its folder's name, which
// ends in "-league-" and the ID: so a file that can't be read still says whose
// it is. It is "" for any other folder, a copy with another name too.
func idOf(path string) string {
	_, id, _ := strings.Cut(filepath.Base(filepath.Dir(path)), "-league-")
	if b, err := hex.DecodeString(id); err != nil || len(b) != 16 {
		return ""
	}
	return id
}

// Session is the session row as a file begins. Of a starter or table run only
// Challenger is set. A league session's folder is named for its ID (idOf).
type Session struct {
	ID, Server, Account, Challenger, StartKey string
}

// Create makes the file at path, which must not exist yet, and makes its name
// in the folder last.
func Create(path string, s Session) (*DB, error) {
	if s.ID != "" && idOf(path) != s.ID {
		return nil, fmt.Errorf("sessiondb: %s isn't in a folder of session %s", path, s.ID)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	d, err := open(path)
	if err != nil {
		return nil, err
	}
	err = d.force(func(t tx) error {
		if _, err := t.Exec(schema + fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d;", appID, Format)); err != nil {
			return err
		}
		return t.exec("INSERT INTO session (one, id, server, account, challenger, start_key, big_blind) VALUES (1, ?, ?, ?, ?, ?, ?)",
			s.ID, s.Server, s.Account, s.Challenger, s.StartKey, session.BigBlind)
	})
	if err == nil { // the file's entry in its folder, and the new folder's in its own
		dir := filepath.Dir(path)
		err = errors.Join(flushDir(dir), flushDir(filepath.Dir(dir)))
	}
	if err == nil {
		err = d.prepare()
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// sure is do, which is done once more if it finds damage: SQLite says the same
// of a read that failed only in passing, and a damaged session is given up.
func sure[T any](do func() (T, error)) (T, error) {
	x, err := do()
	if errors.Is(err, ErrDamaged) {
		x, err = do()
	}
	return x, err
}

// Open opens the file at path to go on with it, and checks all of it.
func Open(path string) (*DB, error) {
	return sure(func() (*DB, error) { return openWhole(path) })
}

func openWhole(path string) (*DB, error) {
	if _, err := os.Stat(path); err != nil { // SQLite would make it
		return nil, err
	}
	d, err := open(path)
	if err != nil {
		return nil, err
	}
	for _, step := range []func() error{d.ours, d.whole, d.prepare} {
		if err := step(); err != nil {
			d.Close()
			return nil, err
		}
	}
	return d, nil
}

func open(path string) (*DB, error) {
	uri, err := sqlitefile.URI(path, "_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // so the settings below hold for every write
	d := &DB{path: path, db: db}
	var mode string
	// fullfsync: on macOS a flush reaches the disk itself only so.
	err = db.QueryRow("PRAGMA busy_timeout=5000; PRAGMA fullfsync=1; PRAGMA journal_mode=WAL").Scan(&mode)
	if err == nil && mode != "wal" {
		err = ErrNoWAL
	}
	if err != nil {
		db.Close()
		return nil, d.why(err)
	}
	return d, nil
}

// ours is whether the file is one of these, and of this version.
func (d *DB) ours() error {
	var app, format, tables int
	if err := d.db.QueryRow("SELECT application_id, user_version, (SELECT count(*) FROM sqlite_schema) FROM pragma_application_id, pragma_user_version").
		Scan(&app, &format, &tables); err != nil {
		return d.why(err)
	}
	switch {
	case app == 0 && format == 0 && tables == 0: // Create marks the file as it makes the tables
		return d.why(ErrNotBegun)
	case app != appID || format < 1:
		return d.why(ErrDamaged)
	case format > Format:
		return d.why(ErrNewer)
	}
	return nil
}

// whole is whether SQLite finds nothing wrong in all of the file.
func (d *DB) whole() error {
	var found string
	if err := d.db.QueryRow("PRAGMA quick_check(1)").Scan(&found); err != nil {
		return d.why(err)
	}
	if found != "ok" {
		return d.why(wrong(found))
	}
	return nil
}

var unread = regexp.MustCompile(`unable to get the page\. error code=(\d+)|failed to get page \d+`)

// wrong is what quick_check found, as an error. It tells of a page that couldn't
// be read just now in the same way as of one with something wrong in it, and
// only the second is damage.
func wrong(found string) error {
	if m := unread.FindStringSubmatch(found); m != nil {
		if code, _ := strconv.Atoi(m[1]); code&0xff != sqlite3.SQLITE_CORRUPT {
			return fmt.Errorf("part of it can't be read now: %s", found)
		}
	}
	return fmt.Errorf("%w: %s", ErrDamaged, found)
}

// why is err with the file's name, as one of the errors above if it is one.
func (d *DB) why(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB, sqlite3.SQLITE_ERROR: // the last: a table or column isn't there
			err = fmt.Errorf("%w: %w", ErrDamaged, err)
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			err = fmt.Errorf("%w: %w", ErrBusy, err)
		}
	}
	return fmt.Errorf("%s: %w", d.path, err)
}

// flushDir makes the names in dir last through a power cut. Windows has no
// such call.
func flushDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Close closes the file, and folds SQLite's write-ahead log into it unless
// another program is reading.
func (d *DB) Close() error {
	d.turn.Lock()
	defer d.turn.Unlock()
	return d.db.Close()
}

// inserts are the statements every hand uses, prepared once.
var inserts = map[string]string{
	"events":  "INSERT INTO events VALUES (?, ?, ?, ?)",
	"hands":   "INSERT INTO hands VALUES (?, ?, ?, ?, ?, ?, ?)",
	"seats":   "INSERT INTO seats VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
	"actions": "INSERT INTO actions VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
	"blinds":  "INSERT INTO blinds VALUES (?, ?, ?, ?)",
	"pots":    "INSERT INTO pots VALUES (?, ?, ?, ?, ?)",
}

func (d *DB) prepare() error {
	d.ins = map[string]*sql.Stmt{}
	for k, q := range inserts {
		s, err := d.db.Prepare(q)
		if err != nil {
			return d.why(err)
		}
		d.ins[k] = s
	}
	return nil
}

// tx is the transaction under way.
type tx struct {
	*sql.Tx
	d *DB
}

func (t tx) insert(table string, args ...any) error {
	_, err := t.Stmt(t.d.ins[table]).Exec(args...)
	return err
}

func (t tx) exec(q string, args ...any) error {
	_, err := t.Exec(q, args...)
	return err
}

// one is exec of a change to exactly one row.
func (t tx) one(q string, args ...any) error {
	r, err := t.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.Join(fmt.Errorf("sessiondb: %d rows changed, not 1: %s", n, q), err)
	}
	return nil
}

// force does one change that a power cut must not take back.
func (d *DB) force(do func(tx) error) error { return d.write(&change{do: do}) }

// write does c. Whoever gets the turn writes every change that waits, so that
// one flush serves them all.
func (d *DB) write(c *change) error {
	d.mu.Lock()
	d.waiting = append(d.waiting, c)
	d.mu.Unlock()

	d.turn.Lock()
	defer d.turn.Unlock()
	if c.done {
		return c.err
	}
	d.mu.Lock()
	all := d.waiting
	d.waiting = nil
	d.mu.Unlock()
	if d.err == nil {
		if err := d.commit(all); err != nil {
			d.err = d.why(err)
		}
	}
	for _, c := range all {
		c.done, c.err = true, d.err
	}
	return c.err
}

func (d *DB) commit(all []*change) error {
	mode := "NORMAL"
	if slices.ContainsFunc(all, func(c *change) bool { return !c.loose }) {
		mode = "FULL"
	}
	if _, err := d.db.Exec("PRAGMA synchronous=" + mode); err != nil {
		return err
	}
	t, err := d.db.Begin()
	if err != nil {
		return err
	}
	for _, c := range all {
		if err := c.do(tx{t, d}); err != nil {
			t.Rollback()
			return err
		}
	}
	return t.Commit()
}

// SaveTicket saves the server's answer to the start.
func (d *DB) SaveTicket(ticket []byte) error {
	return d.force(func(t tx) error {
		return t.one("UPDATE session SET ticket = ? WHERE ticket IS NULL", ticket)
	})
}

// Bot is one of the run's bots: a session's six.
type Bot struct {
	Fingerprint, Name, Version string
	Own                        bool
	Memory                     int64
	OutKind, OutWhy            string // why a stand-in plays for it from the start, or ""
}

// Table is a table to play. Chairs is which of the bots sits in each chair.
type Table struct {
	Table  int
	Seed   uint64
	Hands  int
	Chairs []int
	Lines  []tablelog.Line // what its log holds: Plan's
}

// Prepare saves all that decides how the tables play. Before it nothing may be
// played, and after it nothing of it changes.
func (d *DB) Prepare(playFormat int, bots []Bot, tables []Table) error {
	return d.force(func(t tx) error {
		if err := t.one("UPDATE session SET play_format = ? WHERE play_format IS NULL", playFormat); err != nil {
			return err
		}
		for n, b := range bots {
			if err := t.exec("INSERT INTO bots VALUES (?, ?, ?, ?, ?, ?, ?, ?)", n, b.Fingerprint, b.Name, b.Version, b.Own, b.Memory,
				orNull(b.OutKind), orNull(b.OutWhy)); err != nil {
				return err
			}
		}
		for _, x := range tables {
			// The seed is text: SQLite's integers have a sign.
			if err := t.exec("INSERT INTO tables (table_no, seed, hands, state) VALUES (?, ?, ?, ?)",
				x.Table, strconv.FormatUint(x.Seed, 10), x.Hands, ToPlay); err != nil {
				return err
			}
			for chair, n := range x.Chairs {
				if err := t.exec("INSERT INTO chairs VALUES (?, ?, ?)", x.Table, chair, n); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Plan is what Prepare saved: the bots, and the tables still to play.
func (d *DB) Plan() (playFormat int, bots []Bot, tables []Table, err error) {
	if err := d.db.QueryRow("SELECT coalesce(play_format, 0) FROM session").Scan(&playFormat); err != nil {
		return 0, nil, nil, d.why(err)
	}
	err = d.each("SELECT fingerprint, name, version, own, memory, coalesce(out_kind, ''), coalesce(out_why, '') FROM bots ORDER BY n", nil, func(r *sql.Rows) error {
		var b Bot
		err := r.Scan(&b.Fingerprint, &b.Name, &b.Version, &b.Own, &b.Memory, &b.OutKind, &b.OutWhy)
		bots = append(bots, b)
		return err
	})
	if err != nil {
		return 0, nil, nil, err
	}
	err = d.each("SELECT table_no, seed, hands FROM tables WHERE state = ? ORDER BY table_no", []any{ToPlay}, func(r *sql.Rows) error {
		var t Table
		var seed string
		err := r.Scan(&t.Table, &seed, &t.Hands)
		if err == nil {
			t.Seed, err = strconv.ParseUint(seed, 10, 64)
		}
		tables = append(tables, t)
		return err
	})
	for i := range tables {
		t := &tables[i]
		err = errors.Join(err, d.each("SELECT bot FROM chairs WHERE table_no = ? ORDER BY chair", []any{t.Table}, func(r *sql.Rows) error {
			var n int
			err := r.Scan(&n)
			t.Chairs = append(t.Chairs, n)
			return err
		}), d.each("SELECT seq, line, sum FROM events WHERE table_no = ? ORDER BY seq", []any{t.Table}, func(r *sql.Rows) error {
			var l tablelog.Line
			err := r.Scan(&l.Seq, &l.Text, &l.Sum)
			t.Lines = append(t.Lines, l)
			return err
		}))
	}
	return playFormat, bots, tables, err
}

// each gives do every row of a query.
func (d *DB) each(q string, args []any, do func(*sql.Rows) error) error {
	rows, err := d.db.Query(q, args...)
	if err != nil {
		return d.why(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := do(rows); err != nil {
			return d.why(err)
		}
	}
	if err := rows.Err(); err != nil {
		return d.why(err)
	}
	return nil
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// SaveLine saves a line of table's log that is not a hand's.
func (d *DB) SaveLine(table int, l tablelog.Line) error {
	return d.force(func(t tx) error { return t.line(table, l) })
}

func (t tx) line(table int, l tablelog.Line) error {
	return t.insert("events", table, l.Seq, l.Text, l.Sum)
}

var streets = [...]string{"preflop", "flop", "turn", "river"}

// SaveHand saves a finished hand, but not a table's last, and its line in the
// table's log.
func (d *DB) SaveHand(line tablelog.Line, l session.HandLine) error {
	return d.write(&change{loose: true, do: func(t tx) error { return t.hand(line, l) }})
}

func (t tx) hand(line tablelog.Line, l session.HandLine) error {
	if err := t.line(l.Table, line); err != nil {
		return err
	}
	h, table := l.Hand, l.Table
	var rc, ra any
	if l.Returned != nil {
		rc, ra = l.Returned.Seat, l.Returned.Amount
	}
	if err := t.insert("hands", table, h, l.Button, strings.Join(l.Board, " "), l.Showdown, rc, ra); err != nil {
		return err
	}
	for _, s := range l.Seats {
		if err := t.insert("seats", table, h, s.Chair, s.Entry, s.Name, strings.Join(s.Cards, " "), s.Start, s.Stack, s.Off,
			s.Put, s.Won, s.Won-s.Put, s.Folded, s.AllIn); err != nil {
			return err
		}
	}
	for n, e := range l.Events {
		if e.Round < 0 || e.Round >= len(streets) {
			return fmt.Errorf("sessiondb: hand %d: an action in round %d", h, e.Round)
		}
		if err := t.insert("actions", table, h, n, streets[e.Round], e.Seat, e.Kind, e.To, e.Cost, e.AllIn); err != nil {
			return err
		}
	}
	for _, b := range l.Blinds {
		if err := t.insert("blinds", table, h, b.Seat, b.Amount); err != nil {
			return err
		}
	}
	for n, p := range l.Pots {
		chairs := make([]string, len(p.Eligible))
		for i, c := range p.Eligible {
			chairs[i] = strconv.Itoa(c)
		}
		if err := t.insert("pots", table, h, n, p.Amount, strings.Join(chairs, " ")); err != nil {
			return err
		}
	}
	return nil
}

// Finish saves a table's last hand, its figures and the bytes to upload, at
// once: a table with every hand and no upload can't be. There is none (nil) of a
// starter or table run.
func (d *DB) Finish(line tablelog.Line, l session.HandLine, upload, figures []byte) error {
	return d.force(func(t tx) error {
		if err := t.hand(line, l); err != nil {
			return err
		}
		if err := t.figures(l.Table, l.Hand, figures); err != nil {
			return err
		}
		return t.one("UPDATE tables SET state = ?, upload = ? WHERE table_no = ? AND state = ?", Finished, upload, l.Table, ToPlay)
	})
}

// SaveFigures saves those of a table that ended after hands hands and isn't gone
// on with: a starter or table run's. Finish saves a finished one's.
func (d *DB) SaveFigures(table, hands int, figures []byte) error {
	return d.force(func(t tx) error { return t.figures(table, hands, figures) })
}

func (t tx) figures(table, hands int, data []byte) error {
	return t.exec("INSERT INTO figures VALUES (?, ?, ?)", table, hands, data)
}

// PutAside ends a table that can never be finished here.
func (d *DB) PutAside(table int, why string) error {
	return d.force(func(t tx) error {
		return t.one("UPDATE tables SET state = ?, why = ? WHERE table_no = ? AND state = ?", SetAside, why, table, ToPlay)
	})
}

// Word is the server's last word on a table: Counted, Other or Missing, and the
// answer that said so.
type Word struct {
	Table  int
	State  State
	Answer []byte
}

// Settle saves the server's word on tables: of a closed session all that have
// none yet, so that a closed session has it on every table.
func (d *DB) Settle(closed bool, words ...Word) error {
	return d.force(func(t tx) error {
		for _, w := range words {
			if err := t.one("UPDATE tables SET state = ?, answer = ? WHERE table_no = ? AND state IN (?, ?, ?)",
				w.State, w.Answer, w.Table, ToPlay, Finished, SetAside); err != nil {
				return err
			}
		}
		if !closed {
			return nil
		}
		var left int
		if err := t.QueryRow("SELECT count(*) FROM tables WHERE state IN (?, ?, ?)", ToPlay, Finished, SetAside).Scan(&left); err != nil {
			return err
		}
		if left > 0 {
			return fmt.Errorf("sessiondb: a closed session with %d tables without the server's word", left)
		}
		return t.one("UPDATE session SET closed = 1")
	})
}

// Here is what a league session's file says of it.
type Here struct {
	File string
	Bad  error // why it can't be read: then only File and ID are known
	Session
	Ticket     []byte // nil until it came
	PlayFormat int    // 0 until the session is prepared
	Closed     bool
	Tables     []TableState
}

// TableState is how a table stands, and why if it is SetAside.
type TableState struct {
	Table int
	State State
	Why   string
}

// List is every league session with a file in a folder of runs, the oldest
// folder first. It reads no hands and doesn't check the whole file: Open does.
// A file that was never begun isn't in it.
func List(runs string) ([]Here, error) {
	dirs, err := os.ReadDir(runs)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var all []Here
	for _, dir := range dirs {
		path := filepath.Join(runs, dir.Name(), File)
		id := idOf(path)
		if id == "" {
			continue
		}
		h, err := sure(func() (Here, error) { return look(path) })
		if err == nil && h.ID != id {
			err = fmt.Errorf("%s: %w: it is of session %s", path, ErrDamaged, h.ID)
		}
		if errors.Is(err, ErrNotBegun) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			h = Here{Bad: err, Session: Session{ID: id}}
		}
		h.File = path
		all = append(all, h)
	}
	return all, nil
}

func look(path string) (h Here, err error) {
	if _, err := os.Stat(path); err != nil {
		return h, err
	}
	d, err := open(path)
	if err != nil {
		return h, err
	}
	defer d.Close()
	if err := d.ours(); err != nil {
		return h, err
	}
	return d.Here()
}

// Here is how the file stands now.
func (d *DB) Here() (h Here, err error) {
	// One query, so that both are of one moment while another program writes.
	const q = `SELECT id, server, account, challenger, start_key, ticket, coalesce(play_format, 0), closed,
		coalesce(table_no, 0), coalesce(state, ''), coalesce(why, '') FROM session LEFT JOIN tables ORDER BY table_no`
	err = d.each(q, nil, func(r *sql.Rows) error {
		var t TableState
		err := r.Scan(&h.ID, &h.Server, &h.Account, &h.Challenger, &h.StartKey, &h.Ticket, &h.PlayFormat, &h.Closed, &t.Table, &t.State, &t.Why)
		if err != nil { // a value that can't be one of ours
			err = fmt.Errorf("%w: %w", ErrDamaged, err)
		}
		if t.Table > 0 { // a session has none before it is prepared
			h.Tables = append(h.Tables, t)
		}
		return err
	})
	return h, err
}

// Result is what is saved of a table: how many hands and, once it is finished,
// its upload and its figures.
type Result struct {
	Hands           int
	Upload, Figures []byte
}

// Results are those of every table, by its number.
func (d *DB) Results() (map[int]Result, error) {
	all := map[int]Result{}
	return all, d.each(`SELECT table_no, (SELECT count(*) FROM hands h WHERE h.table_no = t.table_no), upload, data
		FROM tables t LEFT JOIN figures USING (table_no)`, nil, func(r *sql.Rows) error {
		var n int
		var x Result
		err := r.Scan(&n, &x.Hands, &x.Upload, &x.Figures)
		all[n] = x
		return err
	})
}

// Lock takes the home lock for a league command. An exclusive SQLite
// transaction also lets status tell league activity from other runs.
func Lock(dir string) (func() error, error) { return lock(dir, "exclusive") }

// LockOther takes the same home lock for a non-league command. An immediate
// transaction excludes all other writers but still permits status's read.
func LockOther(dir string) (func() error, error) { return lock(dir, "immediate") }

// The existing league.lock file is an empty database, for SQLite's locks.
// Never replace it: older league commands also take an exclusive lock here.
func lock(dir, mode string) (func() error, error) {
	uri, err := sqlitefile.URI(filepath.Join(dir, "league.lock"), "_txlock="+mode+"&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	t, err := db.Begin()
	if err != nil {
		db.Close()
		if lockBusy(err) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() error { return errors.Join(t.Rollback(), db.Close()) }, nil
}

// LeagueLocked probes the exclusive league lock without taking the writer
// lock or creating a file. A non-league holder permits this read.
func LeagueLocked(dir string) bool {
	uri, err := sqlitefile.URI(filepath.Join(dir, "league.lock"), "mode=ro&_pragma=busy_timeout(0)")
	if err != nil {
		return false
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return false
	}
	defer db.Close()
	var version int
	return lockBusy(db.QueryRow("PRAGMA user_version").Scan(&version))
}

func lockBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

// Upload is the bytes that Finish saved for table.
func (d *DB) Upload(table int) (b []byte, err error) {
	if err := d.db.QueryRow("SELECT upload FROM tables WHERE table_no = ? AND upload IS NOT NULL", table).Scan(&b); err != nil {
		return nil, d.why(err)
	}
	return b, nil
}
