// Package testsqlite makes SQLite quick for the tests of the commit tier, and
// tells tests who holds a botpoker home folder.
package testsqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// Unflushed, in the commit tier, has every database that this process opens
// from now on written without a wait for the disk: PRAGMA synchronous is OFF,
// and a statement that sets it does nothing. Thousands of those waits were most
// of the tier's time. What they are for, a computer that loses its power, no
// test sees; that botpoker asks for the right ones is internal/sessiondb's to
// check, whose tests don't call this. The push and release tiers wait as
// botpoker does.
//
// A TestMain calls it, before any database is open.
func Unflushed() {
	if !testtier.Commit() {
		return
	}
	sqlite.RegisterConnectionHook(func(c sqlite.ExecQuerierContext, dsn string) error {
		if strings.Contains(dsn, "/league.lock?") {
			return nil // held, not written: the pragma would wait for whoever holds it
		}
		if err := unflushed(c); err != nil {
			return fmt.Errorf("testsqlite: %w", err)
		}
		return nil
	})
}

func unflushed(c sqlite.ExecQuerierContext) error {
	// This pragma reads the file, and another process may have it for a moment:
	// wait, then leave the wait as the DSN had it.
	rows, err := c.QueryContext(context.Background(), "PRAGMA busy_timeout", nil)
	if err != nil {
		return err
	}
	was := make([]driver.Value, 1)
	err = errors.Join(rows.Next(was), rows.Close())
	if err != nil {
		return err
	}
	if _, err := c.ExecContext(context.Background(), fmt.Sprintf("PRAGMA busy_timeout=5000; PRAGMA synchronous=OFF; PRAGMA busy_timeout=%d", was[0]), nil); err != nil {
		return err
	}
	a, ok := c.(sqlite.AuthorizerRegisterer)
	if !ok {
		return errors.New("this driver has no authorizer")
	}
	return a.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, name, value, _, _ string) sqlite.AuthorizerReturnCode {
		if action == sqlite.AuthPragma && strings.EqualFold(name, "synchronous") && value != "" {
			return sqlite.AuthorizerIgnore
		}
		return sqlite.AuthorizerOK
	})
}

// Locked is whether a command holds the home folder just now, so that no other
// can take it. Unlike a command it doesn't wait for the lock.
func Locked(t testing.TB, home string) bool {
	t.Helper()
	uri, err := sqlitefile.URI(filepath.Join(home, "league.lock"), "_txlock=immediate&_pragma=busy_timeout(0)")
	if err != nil {
		t.Error(err)
		return false
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Error(err)
		return false
	}
	defer db.Close()
	tx, err := db.Begin()
	if err == nil {
		_ = tx.Rollback()
		return false
	}
	var busy *sqlite.Error
	if errors.As(err, &busy) && busy.Code()&0xff == sqlite3.SQLITE_BUSY {
		return true
	}
	t.Error(err)
	return false
}
