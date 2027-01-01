package play

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// dump is every row a table of a hand database holds about hands, its
// table number left out, one string per row in key order.
func dump(t *testing.T, path string, table int) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows []string
	for _, q := range []string{
		"SELECT hand, button, board, showdown, returned_chair, returned_amount FROM hands WHERE table_no = ? ORDER BY hand",
		"SELECT hand, chair, entry, name, cards, start, stack, off, put, won, net, folded, all_in FROM seats WHERE table_no = ? ORDER BY hand, chair",
		`SELECT hand, n, street, chair, kind, "to", cost, all_in FROM actions WHERE table_no = ? ORDER BY hand, n`,
		"SELECT hand, chair, amount FROM blinds WHERE table_no = ? ORDER BY hand, chair",
		"SELECT hand, n, amount, eligible FROM pots WHERE table_no = ? ORDER BY hand, n",
		"SELECT chair, bot FROM chairs WHERE table_no = ? ORDER BY chair",
	} {
		rs, err := db.Query(q, table)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		cols, _ := rs.Columns()
		for rs.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rs.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, q[:20]+fmt.Sprint(vals...))
		}
		rs.Close()
	}
	return rows
}

func sameRows(t *testing.T, what string, a, b []string) {
	t.Helper()
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("%s: %d rows and %d", what, len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("%s: row %d: %s, then %s", what, i, a[i], b[i])
		}
	}
}

// netsOK checks that a table's nets have a row per hand, each adding up to 0.
func netsOK(t *testing.T, tr TableResult) {
	t.Helper()
	if len(tr.Nets) != tr.Hands {
		t.Fatalf("table %d: %d rows of nets for %d hands", tr.Table, len(tr.Nets), tr.Hands)
	}
	for h, row := range tr.Nets {
		sum := 0
		for _, n := range row {
			sum += n
		}
		if len(row) != Seats || sum != 0 {
			t.Fatalf("table %d, hand %d: nets %v", tr.Table, h+1, row)
		}
	}
}

// done collects what Tables' done is given, by table.
type doneTables struct {
	sync.Mutex
	got map[int]TableResult
}

func (d *doneTables) add(tr TableResult) {
	d.Lock()
	defer d.Unlock()
	if d.got == nil {
		d.got = map[int]TableResult{}
	}
	if _, ok := d.got[tr.Table]; ok {
		panic(fmt.Sprintf("table %d done twice", tr.Table))
	}
	d.got[tr.Table] = tr
}

// A Spec's table is dealt from its own seed: Play's table at a seed is the
// Tables table given Play's seed for it, hand for hand, and a table played
// second among others is the same table played alone, nets too.
func TestTablesOwnSeeds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := playAt(t, filepath.Join(dir, "play.sqlite"), context.Background(), one(perches(t, "")), Options{Hands: 60, Seed: 7}, nil); err != nil {
		t.Fatal(err)
	}
	var alone doneTables
	r, err := tablesAt(t, filepath.Join(dir, "alone.sqlite"), context.Background(), []Spec{{Seed: tableSeed(7, 1), Hands: 60, Seats: perches(t, "")}}, TablesOptions{}, alone.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Hands != 60 || r.Seed != 0 || r.Stopped != "" || len(alone.got) != 1 {
		t.Fatalf("result %+v, done %d", r, len(alone.got))
	}
	sameRows(t, "Play and Tables", dump(t, filepath.Join(dir, "play.sqlite"), 1), dump(t, filepath.Join(dir, "alone.sqlite"), 1))

	var three doneTables
	specs := []Spec{{Seed: 11, Hands: 30, Seats: perches(t, "")}, {Seed: tableSeed(7, 1), Hands: 60, Seats: perches(t, "")}, {Seed: 12, Hands: 50, Seats: perches(t, "")}}
	r, err = tablesAt(t, filepath.Join(dir, "three.sqlite"), context.Background(), specs, TablesOptions{Parallel: 2}, three.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Hands != 140 || len(three.got) != 3 || len(r.Tables) != 3 {
		t.Fatalf("result %+v, done %d", r, len(three.got))
	}
	sameRows(t, "alone and second of three", dump(t, filepath.Join(dir, "alone.sqlite"), 1), dump(t, filepath.Join(dir, "three.sqlite"), 2))
	a, b := alone.got[1], three.got[2]
	// The hand lines name their table, so the digests differ.
	if a.Digest == b.Digest || len(a.Digest) != 64 || a.Seed != b.Seed || fmt.Sprint(a.Nets) != fmt.Sprint(b.Nets) {
		t.Fatalf("alone %s seed %d, second of three %s seed %d", a.Digest, a.Seed, b.Digest, b.Seed)
	}
	if three.got[1].Digest == b.Digest || three.got[1].Hands != 30 || three.got[3].Hands != 50 {
		t.Fatalf("tables 1 and 3: %+v %+v", three.got[1].Hands, three.got[3].Hands)
	}
	for n, tr := range three.got {
		netsOK(t, tr)
		for c := range Seats {
			sum := int64(0)
			for _, row := range tr.Nets {
				sum += int64(row[c])
			}
			if sum != tr.Seats[c].Chips {
				t.Fatalf("table %d chair %d: nets sum to %d, seat says %d", n, c, sum, tr.Seats[c].Chips)
			}
		}
	}
}

// A bot that faults stands up for a stand-in at its own table, which plays
// all its hands; the other tables play on untouched. The challenger too:
// its chair's nets go on with the stand-in's.
func TestFaultStopsOnlyItsTable(t *testing.T) {
	t.Parallel()
	for _, chair := range []int{3, 0} {
		t.Run(fmt.Sprint("chair ", chair), func(t *testing.T) {
			exits := Seat{Label: "exits", Fingerprint: fp("fpe"), WasmPath: wasm(t, "../arena/testdata/guests/exit"), Own: chair == 0}
			seats := func(fault bool) []Seat {
				s := perches(t, "")
				if chair == 0 {
					s[0] = exits // the challenger is the same at every table
				}
				if fault && chair != 0 {
					s[chair] = exits
				}
				return s
			}
			var log bytes.Buffer
			var done doneTables
			db := filepath.Join(t.TempDir(), "h.sqlite")
			r, err := tablesAt(t, db, context.Background(), []Spec{{Seed: 3, Hands: 80, Seats: seats(true)}, {Seed: 4, Hands: 60, Seats: seats(false)}}, TablesOptions{Log: &log}, done.add, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.Hands != 140 || r.Stopped != "" || len(done.got) != 2 {
				t.Fatalf("result %+v, done %d", r, len(done.got))
			}
			f := done.got[1].Seats[chair]
			if f.Fault == "" || f.FaultKind != "exit" || f.Hands < 1 || f.Hands >= 80 {
				t.Fatalf("faulted seat %+v", f)
			}
			if n := count(t, db, fmt.Sprintf("SELECT count(*) FROM seats WHERE table_no = 1 AND chair = %d AND name = '(empty)'", chair)); n != 80-f.Hands {
				t.Errorf("the stand-in played %d hands, want %d", n, 80-f.Hands)
			}
			if n := count(t, db, "SELECT count(*) FROM hands"); n != 140 {
				t.Errorf("%d hands in the database", n)
			}
			for _, tr := range done.got {
				netsOK(t, tr)
			}
			if chair != 0 {
				if g := done.got[2].Seats[chair]; g.Fault != "" || g.Hands != 60 {
					t.Fatalf("table 2's seat %+v", g)
				}
			}
			if !strings.Contains(log.String(), "exits stopped: ") || !strings.Contains(log.String(), "to the table's end") {
				t.Errorf("run log:\n%s", log.String())
			}
		})
	}
}

// A seat that is Unavailable is never loaded: a stand-in plays its chair from the first hand, and its result
// says why.
func TestNotLoadedSitsOut(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[2] = Seat{Label: "gone", Fingerprint: fp("fpg"), Unavailable: "its files could not be downloaded"}
	var log bytes.Buffer
	var done doneTables
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), []Spec{{Seed: 5, Hands: 60, Seats: seats}}, TablesOptions{Log: &log}, done.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := done.got[1]
	if r.Hands != 60 || len(done.got) != 1 || tr.Hands != 60 {
		t.Fatalf("result %+v", r)
	}
	if g := tr.Seats[2]; g.Hands != 0 || g.FaultKind != string(FaultNotLoaded) || !strings.Contains(g.Fault, "could not be downloaded") {
		t.Errorf("unavailable seat %+v", g)
	}
	netsOK(t, tr)
	if !strings.Contains(log.String(), "table 1: gone sits out (its files could not be downloaded)") {
		t.Errorf("run log:\n%s", log.String())
	}
}

// A bot that doesn't load or start at a table, though it did when it was
// checked, is not at fault, and no stand-in plays for it: that table is
// given up, whoever's bot it is, and the others play on.
func TestFilesThatNoLongerLoadGiveUpTheTable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.wasm")
	if err := os.WriteFile(junk, []byte("not a module"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]Seat{
		"missing":      {WasmPath: filepath.Join(dir, "none.wasm")},
		"changed":      {WasmPath: junk},
		"your own":     {WasmPath: junk, Own: true},
		"no start":     {WasmPath: wasm(t, "../arena/testdata/guests/ctorerr")},
		"data missing": {WasmPath: perches(t, "")[0].WasmPath, DataDir: filepath.Join(dir, "none")},
	} {
		bad.Label, bad.Fingerprint = "spoilt", fp("spoilt")
		first, second := perches(t, ""), perches(t, "")
		first[2] = bad
		var log bytes.Buffer
		var done doneTables
		r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: first}, {Seed: 6, Hands: 30, Seats: second}}, TablesOptions{OutputDir: t.TempDir(), Log: &log}, done.add, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := done.got[2]; !ok || len(done.got) != 1 || r.Tables[1].Hands != 30 || r.Tables[1].Why != "" {
			t.Errorf("%s: finished %+v", name, done.got)
		}
		if a := r.Tables[0].Why; r.Tables[0].Hands != 0 || !strings.HasPrefix(a, "spoilt ") || !strings.Contains(a, "ed when it was checked, but not now: ") || !strings.Contains(log.String(), "table 1 waits: "+a+". No bot is blamed, and another run can finish it.\n") {
			t.Errorf("%s: aside %q, run log:\n%s", name, a, log.String())
		}
	}
}

// Tables plays at most Parallel tables at once: a table is seated only
// once all but Parallel-1 of those before it are done.
func TestTablesParallel(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var done doneTables
	finished := 0
	var bad []string
	log := writer(func(p []byte) (int, error) {
		var n int
		if _, err := fmt.Sscanf(string(p), "table %d: ", &n); err == nil && !strings.Contains(string(p), "hand") {
			mu.Lock()
			if finished < n-2 {
				bad = append(bad, fmt.Sprintf("table %d seated with %d done", n, finished))
			}
			mu.Unlock()
		}
		return len(p), nil
	})
	specs := make([]Spec, 6)
	for i := range specs {
		specs[i] = Spec{Seed: uint64(20 + i), Hands: 40, Seats: perches(t, "")}
	}
	_, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), specs, TablesOptions{Log: log, Parallel: 2}, func(tr TableResult) {
		done.add(tr)
		mu.Lock()
		finished++
		mu.Unlock()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 || len(done.got) != 6 {
		t.Fatalf("%v; %d done", bad, len(done.got))
	}
}

// A cancelled run starts no more tables and stops those under way before
// their next hand; done is called only for tables that played all their
// hands.
func TestTablesCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var done doneTables
	// Table 1 is dealing before table 2 is seated, so table 2's end cuts
	// it in the middle: a cut table is never done.
	specs := []Spec{{Seed: 1, Hands: 100000, Seats: perches(t, "")}, {Seed: 2, Hands: 60, Seats: perches(t, "")}, {Seed: 3, Hands: 20, Seats: perches(t, "")}}
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, specs, TablesOptions{Parallel: 2}, func(tr TableResult) {
		done.add(tr)
		cancel()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tables) != 3 || r.Tables[0].Hands == 0 || r.Tables[0].Hands >= 100000 {
		t.Fatalf("table 1 was not cut in its play: %+v", r.Tables)
	}
	if r.Stopped != "cancelled" || len(done.got) != 1 || done.got[2].Hands != 60 {
		t.Fatalf("result %+v, done %v", r.Stopped, len(done.got))
	}
}

// Starting is asked before each table's bots are loaded, and can end the run
// there.
func TestTablesStarting(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var done doneTables
	specs := make([]Spec, 3)
	for i := range specs {
		specs[i] = Spec{Seed: uint64(i + 1), Hands: 20, Seats: perches(t, "")}
	}
	asked := 0
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, specs, TablesOptions{Parallel: 1, Starting: func() {
		if asked++; asked == 2 {
			cancel()
		}
	}}, done.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	if asked != 2 || len(done.got) != 1 || done.got[1].Hands != 20 || len(r.Tables) != 3 || r.Tables[1].Hands != 0 || r.Tables[2].Hands != 0 || r.Stopped != "cancelled" {
		t.Errorf("asked %d times, %d tables done, of %d, stopped %q", asked, len(done.got), len(r.Tables), r.Stopped)
	}
}

// A table's digest is the SHA-256 of its hand lines, names left empty, each
// as JSON and a newline: the same table dealt by session directly gives it.
func TestTablesDigest(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	var done doneTables
	if _, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), []Spec{{Seed: 9, Hands: 25, Seats: seats}, {Seed: 10, Hands: 25, Seats: seats}}, TablesOptions{}, done.add, nil); err != nil {
		t.Fatal(err)
	}
	players := make([]sdk.Bot, Seats)
	for i, s := range seats {
		m, err := session.Load(context.Background(), s.Label, s.WasmPath, "")
		if err != nil {
			t.Fatal(err)
		}
		b, err := m.Start()
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		players[i] = b
	}
	h := sha256.New()
	if _, err := session.Play(session.Config{Seed: 10, Players: players, Challenger: 0, HandCap: 25, OnHand: func(r session.HandRecord) {
		b, err := json.Marshal(session.NewHandLine(2, r, func(int) string { return "" }))
		if err != nil {
			t.Fatal(err)
		}
		h.Write(append(b, '\n'))
	}}); err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(h.Sum(nil)); done.got[2].Digest != want {
		t.Fatalf("digest %s, want %s", done.got[2].Digest, want)
	}
}

// A failure of botpoker's own as a bot starts is never the bot's error,
// wrapped or not; any other stop there is.
func TestAHostFailureIsNotTheBots(t *testing.T) {
	t.Parallel()
	for kind, want := range map[arena.FaultKind]error{arena.FaultHost: ErrLocal, arena.FaultStart: ErrBot, arena.FaultMemory: ErrBot, arena.FaultDeadline: ErrBot} {
		if got := seatKind(fmt.Errorf("a bot: %w", &StartError{Fault: &arena.Fault{Kind: kind}})); got != want {
			t.Errorf("%s: %v", kind, got)
		}
	}
	// Found by the check before a session, it sits out as that, and not as
	// a bot that doesn't load.
	seats := perches(t, "")
	seats[2] = Seat{Label: "host", Fingerprint: fp("fph"), Unavailable: "botpoker failed", UnavailableKind: arena.FaultHost}
	var done doneTables
	if _, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: seats}}, TablesOptions{Log: io.Discard}, done.add, nil); err != nil {
		t.Fatal(err)
	}
	if g := done.got[1].Seats[2]; g.FaultKind != string(arena.FaultHost) || g.Hands != 0 {
		t.Errorf("seat %+v", g)
	}
}

// A load that stops at a table, of a bot that started when it was checked,
// is this computer's doing, but for a timeout with its files unchanged.
func TestWhoseALoadsStopIs(t *testing.T) {
	const gone = "its data file is gone"
	for _, c := range []struct {
		f    arena.Fault
		what string
		want bool
	}{
		{arena.Fault{Kind: arena.FaultDeadline}, "", false},
		{arena.Fault{Kind: arena.FaultDeadline}, gone, true},
		{arena.Fault{Kind: arena.FaultHost}, "", false},
		{arena.Fault{Kind: arena.FaultHost, Unread: true}, "", true},
		{arena.Fault{Kind: arena.FaultHost}, gone, true},
		{arena.Fault{Kind: arena.FaultTrap}, "", true},
		{arena.Fault{Kind: arena.FaultCrash}, "", true},
	} {
		if got := notTheBots(&c.f, c.what); got != c.want {
			t.Errorf("%+v, %q: %v", c.f, c.what, got)
		}
	}
}
