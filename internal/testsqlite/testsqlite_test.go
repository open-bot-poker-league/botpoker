package testsqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// In the commit tier a database is never flushed, whatever it is told; in the
// others it does as it is told. How long it waits for a lock stays as its
// address says.
func TestUnflushed(t *testing.T) {
	Unflushed()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "a.sqlite"))+"?_pragma=busy_timeout(7000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	want := 2 // FULL
	if testtier.Commit() {
		want = 0 // OFF
	}
	wait := 0
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&wait); err != nil || wait != 7000 {
		t.Errorf("busy_timeout %d, not 7000: %v", wait, err)
	}
	for range 2 {
		got := -1
		if _, err := db.Exec("PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS t (a)"); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("PRAGMA synchronous").Scan(&got); err != nil || got != want {
			t.Errorf("synchronous %d, not %d: %v", got, want, err)
		}
	}
}
