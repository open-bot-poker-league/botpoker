package play

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
)

// Spec is a table of a test's session. Its seats are by chair, the challenger's
// first.
type Spec struct {
	Table int // 0 for its place in the list
	Seed  uint64
	Hands int
	Seats []Seat
}

// seatsOf are the bots at specs, in the order their session's file has them,
// and the tables as it has them.
func seatsOf(specs []Spec) (bots []Seat, tables []sessiondb.Table) {
	for i, sp := range specs {
		x := sessiondb.Table{Table: sp.Table, Seed: sp.Seed, Hands: sp.Hands}
		if x.Table == 0 {
			x.Table = i + 1
		}
		for chair, s := range sp.Seats {
			var n int
			n, bots = numberOf(s, bots, sp.Seats[:chair])
			x.Chairs = append(x.Chairs, n)
		}
		tables = append(tables, x)
	}
	return bots, tables
}

// openOutput makes a bot's output file.
type openOutput = func(string) (io.WriteCloser, error)

// tablesAt is a run of Tables on the session at path, which it makes for specs
// if it isn't there.
func tablesAt(t *testing.T, path string, ctx context.Context, specs []Spec, o TablesOptions, done func(TableResult), out openOutput) (Result, error) {
	t.Helper()
	bots, tables := seatsOf(specs)
	db, err := sessiondb.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if db, err = sessiondb.Create(path, sessiondb.Session{}); err == nil {
			err = db.Prepare(PlayFormat, rows(bots), tables)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o.DB = db
	if o.Memory == nil {
		// The bots here use little, but may use 1 GiB each: the tables must
		// not wait for a computer with that much free.
		o.Memory = func() (room.Memory, error) { return room.Memory{Free: 1 << 40, Total: 1 << 40}, nil }
	}
	if out == nil {
		out = openNew
	}
	return tablesWithOutput(ctx, bots, o, done, out)
}

// playAt is a run of Play in a new session at path.
func playAt(t *testing.T, path string, ctx context.Context, tables [][]Seat, o Options, out openOutput) (Result, error) {
	t.Helper()
	db, err := sessiondb.Create(path, sessiondb.Session{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o.DB = db
	if out == nil {
		out = openNew
	}
	return playWithOutput(ctx, tables, o, out)
}

// sqlAt runs SQL on the session at path, which may be open, from outside.
func sqlAt(t *testing.T, path, q string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		t.Errorf("%s: %v", q, err)
	}
}

// failFrom makes each later line of the log of table n that can't be saved fail:
// all of them, or those that where fits.
func failFrom(t *testing.T, path string, n int, where string) {
	t.Helper()
	sqlAt(t, path, fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS fail BEFORE INSERT ON events WHEN NEW.table_no = %d AND %s
		BEGIN SELECT RAISE(ABORT, 'injected'); END`, n, where))
}

// kept puts the file at path, which nobody has open, back as it is now.
func kept(t *testing.T, path string) func() {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// cutLog leaves the first n lines of table's log, and the hands they are of.
func cutLog(t *testing.T, path string, table, n int) {
	t.Helper()
	sqlAt(t, path, "DELETE FROM events WHERE table_no = ? AND seq > ?", table, n)
	for _, rows := range []string{"hands", "seats", "actions", "blinds", "pots"} {
		sqlAt(t, path, "DELETE FROM "+rows+" WHERE table_no = ? AND hand > (SELECT count(*) FROM events WHERE table_no = ? AND line LIKE 'hand %')", table, table)
	}
	sqlAt(t, path, "DELETE FROM figures WHERE table_no = ?", table)
	sqlAt(t, path, "UPDATE tables SET state = ?, upload = NULL WHERE table_no = ?", sessiondb.ToPlay, table)
}

// logOf is the text of table's log.
func logOf(t *testing.T, path string, table int) (lines []string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT line FROM events WHERE table_no = ? ORDER BY seq", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, s)
	}
	return lines
}
