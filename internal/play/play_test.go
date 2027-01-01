package play

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/bothelper"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// built builds a bot once per test run: a Starter Bot's package or an
// arena test guest, as a .wasm file.
var built = struct {
	sync.Mutex
	path map[string]string
	dir  string
}{path: map[string]string{}}

func wasm(t *testing.T, pkg string) string {
	t.Helper()
	built.Lock()
	defer built.Unlock()
	if p, ok := built.path[pkg]; ok {
		return p
	}
	if built.dir == "" {
		d, err := os.MkdirTemp("", "play-test-")
		if err != nil {
			t.Fatal(err)
		}
		built.dir = d
	}
	b, err := arena.Build(pkg, testtier.GuestBuildFlags...)
	if err != nil {
		t.Fatalf("%s: %v", pkg, err)
	}
	p := filepath.Join(built.dir, strings.ReplaceAll(pkg, "/", "_")+".wasm")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	built.path[pkg] = p
	return p
}

func TestMain(m *testing.M) {
	bothelper.Serve() // first: a helper has the variables of what started it
	if os.Getenv(fullChild) != "" {
		fullDisk()
		return
	}
	arena.CacheCompiles(testtier.CompileCache())
	testsqlite.Unflushed()
	code := testtier.Main(m)
	if built.dir != "" {
		os.RemoveAll(built.dir)
	}
	os.Exit(code)
}

// Most tests here run in parallel. Those that don't (Go runs them first, one
// at a time) look for this process's children, which would be other tests'
// too, set the environment, or change or count what all tables share.

const perch = "../../starterbots/perch"

// perches is a table of Perch, seat i labelled perch-<a+i>; its first seat
// is challenger instead if given.
func perches(t *testing.T, challenger string) []Seat {
	seats := make([]Seat, Seats)
	for i := range seats {
		seats[i] = Seat{Label: "perch-" + string(rune('a'+i)), Fingerprint: fp("fp" + string(rune('a'+i))), WasmPath: wasm(t, perch)}
	}
	if challenger != "" {
		seats[0] = Seat{Label: "challenger", Fingerprint: fp("fpx"), WasmPath: wasm(t, challenger), Own: true}
	}
	return seats
}

// fp is a fingerprint made up from name.
func fp(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// one is a run of one table.
func one(seats []Seat) [][]Seat { return [][]Seat{seats} }

func count(t *testing.T, path, q string) int {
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

// writer is an io.Writer from a func, for a run log that acts.
type writer func([]byte) (int, error)

func (f writer) Write(p []byte) (int, error) { return f(p) }

// A table plays its hands, every one in the database, the seats' chips sum
// to nothing, and the run log says how it went every 1,000 hands.
func TestOneTable(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	db := filepath.Join(t.TempDir(), "hands.sqlite")
	var log bytes.Buffer
	r, err := playAt(t, db, context.Background(), one(perches(t, "")), Options{Hands: 2000, Seed: 7, Log: &log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Hands != 2000 || r.Stopped != "" || r.Seed != 7 || len(r.Seats) != Seats || len(r.Tables) != 1 {
		t.Fatalf("result %+v", r)
	}
	var sum int64
	for i, s := range r.Seats {
		if s.Hands != 2000 || s.Fault != "" || s.Fingerprint != fp("fp"+string(rune('a'+i))) || s.SE2 <= 0 || s.SE2 > 1000 {
			t.Errorf("seat %d: %+v", i, s)
		}
		if want := float64(s.Chips) / 2000 * 100 / session.BigBlind; math.Abs(s.BB100-want) > 1e-9 {
			t.Errorf("seat %d: bb/100 %v, want %v", i, s.BB100, want)
		}
		if ts := r.Tables[0].Seats[i]; ts.Chips != s.Chips || ts.Hands != s.Hands {
			t.Errorf("seat %d: %+v over the run, %+v at its table", i, s, ts)
		}
		sum += s.Chips
	}
	if sum != 0 {
		t.Errorf("the seats' chips sum to %d", sum)
	}
	if n := count(t, db, "SELECT count(*) FROM hands"); n != 2000 {
		t.Errorf("%d hands in the database", n)
	}
	if n := count(t, db, "SELECT count(*) FROM seats"); n != 2000*Seats {
		t.Errorf("%d seats in the database", n)
	}
	if n := count(t, db, "SELECT sum(net) FROM seats"); n != 0 {
		t.Errorf("the database's nets sum to %d", n)
	}
	if n := count(t, db, "SELECT count(*) FROM chairs JOIN bots ON bot = n WHERE n = 0 AND name = 'perch-a'"); n != 1 {
		t.Errorf("%d challenger entries", n)
	}
	if n := count(t, db, "SELECT count(*) FROM tables WHERE state = 'finished'"); n != 1 {
		t.Errorf("%d tables are finished", n)
	}
	if !strings.HasPrefix(log.String(), "table 1: perch-a, perch-b, perch-c, perch-d, perch-e, perch-f\n") {
		t.Errorf("run log:\n%s", log.String())
	}
	if got := strings.Count(log.String(), " hands  perch-a "); got != 2 {
		t.Errorf("%d progress lines:\n%s", got, log.String())
	}
}

// Six tables, each leaving one of six opponents out, split the hands
// (the remainder to the first tables); a bot at several tables is one
// result, its hands and chips over all of them.
func TestSixTables(t *testing.T) {
	t.Parallel()
	fish := perches(t, "")
	fish = append(fish, Seat{Label: "perch-g", Fingerprint: fp("fpg"), WasmPath: wasm(t, perch)})
	challenger, opponents := fish[0], fish[1:]
	challenger.Own = true
	var tables [][]Seat
	for out := range opponents {
		seats := []Seat{challenger}
		for i, o := range opponents {
			if i != out {
				seats = append(seats, o)
			}
		}
		tables = append(tables, seats)
	}
	db := filepath.Join(t.TempDir(), "hands.sqlite")
	r, err := playAt(t, db, context.Background(), tables, Options{Hands: 64, Seed: 9}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Hands != 64 || r.Stopped != "" || len(r.Tables) != 6 || len(r.Seats) != 7 {
		t.Fatalf("result %+v", r)
	}
	// The healthy challenger has one guest call per action, and no other
	// seat contributes (even when its module bytes are identical).
	wantCalls := count(t, db, "SELECT count(*) FROM actions WHERE chair = 0")
	if f := r.Fuel; f == nil || f.Decisions != uint64(wantCalls) || f.Mean <= 0 || f.P99 > f.Max {
		t.Fatalf("merged challenger fuel: %+v; want %d guest calls", f, wantCalls)
	}
	for i, tr := range r.Tables {
		want := 10
		if i < 4 {
			want = 11
		}
		if tr.Table != i+1 || tr.Hands != want {
			t.Errorf("table %+v, want %d hands", tr, want)
		}
		if n := count(t, db, "SELECT count(*) FROM hands WHERE table_no = "+string(rune('1'+i))); n != want {
			t.Errorf("table %d: %d hands in the database", i+1, n)
		}
	}
	var sum int64
	for _, s := range r.Seats {
		sum += s.Chips
		want := 64
		for out, o := range opponents { // each opponent sits out one table
			if o.Label == s.Label {
				want -= r.Tables[out].Hands
			}
		}
		if s.Hands != want {
			t.Errorf("%s: %d hands, want %d", s.Label, s.Hands, want)
		}
	}
	if sum != 0 {
		t.Errorf("the bots' chips sum to %d", sum)
	}
	if n := count(t, db, "SELECT count(*) FROM chairs"); n != 36 {
		t.Errorf("%d chairs", n)
	}
}

// One seed deals the same run twice: the same chips, seat by seat.
func TestSeedReplays(t *testing.T) {
	t.Parallel()
	var rs [2]Result
	for i := range rs {
		r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), [][]Seat{perches(t, ""), perches(t, "")}, Options{Hands: 120, Seed: 11}, nil)
		if err != nil {
			t.Fatal(err)
		}
		rs[i] = r
	}
	if !reflect.DeepEqual(rs[0].Seats, rs[1].Seats) || !reflect.DeepEqual(rs[0].Tables, rs[1].Tables) {
		t.Errorf("%+v\nthen\n%+v", rs[0], rs[1])
	}
	if rs[0].Tables[0].Seats[0].Chips == rs[0].Tables[1].Seats[0].Chips {
		t.Errorf("two tables dealt alike: %+v", rs[0].Tables)
	}
	r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), one(perches(t, "")), Options{Hands: 1}, nil)
	if err != nil || r.Seed == 0 {
		t.Fatalf("seed 0 played seed %d: %v", r.Seed, err)
	}
}

// A challenger that faults stops the run: its result says why, the run log
// says it the hand it happens, and it is not an error.
func TestChallengerFault(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), one(perches(t, "../arena/testdata/guests/exit")), Options{Hands: 500, Seed: 3, Log: &log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stopped != "fault" || r.Seats[0].Fault == "" || r.Hands >= 500 || r.Fuel == nil {
		t.Fatalf("result %+v", r)
	}
	if !strings.Contains(log.String(), "challenger stopped: ") {
		t.Errorf("run log:\n%s", log.String())
	}
}

// A defender that faults stops the run too, after its hand: every table.
func TestDefenderFault(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[3] = Seat{Label: "exits", Fingerprint: fp("exits"), WasmPath: wasm(t, "../arena/testdata/guests/exit")}
	db := filepath.Join(t.TempDir(), "h.sqlite")
	r, err := playAt(t, db, context.Background(), [][]Seat{seats, perches(t, "")}, Options{Hands: 2000, Seed: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stopped != "fault" || r.Seats[3].Label != "exits" || r.Seats[3].Fault == "" || r.Seats[0].Fault != "" || r.Hands >= 1000 {
		t.Fatalf("result %+v", r)
	}
	if n := count(t, db, "SELECT count(*) FROM hands"); n != r.Hands {
		t.Errorf("%d hands in the database, %d played", n, r.Hands)
	}
}

// A bot whose module faults while it loads ends the run at the first table
// that seats it, before any later bot is loaded: Play's error says which
// bot, whether it is the challenger, and why, and the log says it once.
func TestStartFault(t *testing.T) {
	t.Parallel()
	bad := Seat{Label: "no start", Fingerprint: fp("no start"), WasmPath: wasm(t, "../arena/testdata/guests/ctorerr"), Own: true, Memory: session.SeatMemory()}
	for _, c := range []struct {
		listed  int // its place in the list: 0 is the challenger
		shuffle bool
	}{{0, false}, {3, false}, {0, true}, {3, true}} {
		tables := [][]Seat{perches(t, ""), perches(t, ""), perches(t, "")}
		for _, seats := range tables {
			seats[c.listed] = bad
		}
		seed := uint64(7)
		if c.shuffle {
			seed = shuffledSeed(1, c.listed)
		}
		var log bytes.Buffer
		r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), tables, Options{Hands: 6, Seed: seed, ShuffleSeats: c.shuffle, Log: &log}, nil)
		var seat *SeatError
		var start *StartError
		if !errors.Is(err, ErrBot) || !errors.As(err, &seat) || !errors.As(err, &start) {
			t.Fatalf("%+v: %v, result %+v", c, err, r)
		}
		if seat.Table != 1 || seat.Seat != bad || seat.Challenger != (c.listed == 0) || start.Fault.Kind != arena.FaultStart || !strings.Contains(err.Error(), "no table file") {
			t.Errorf("%+v: %v at table %d, challenger %v", c, err, seat.Table, seat.Challenger)
		}
		if n := strings.Count(log.String(), "no start did not start: "); n != 1 || strings.Contains(log.String(), "table 2") {
			t.Errorf("%+v: said %d times:\n%s", c, n, log.String())
		}
	}
}

// shuffledSeed is a run seed that, at each of the first tables, seats
// neither the challenger nor the bot listed at listed in chair 0 or in
// the chair of its place in the list.
func shuffledSeed(tables, listed int) uint64 {
	for seed := uint64(1); ; seed++ {
		ok := true
		for n := 1; n <= tables; n++ {
			chairs := seatChairs(seed, n, Seats)
			ok = ok && chairs[0] != 0 && chairs[listed] != listed && chairs[listed] != 0
		}
		if ok {
			return seed
		}
	}
}

// Ctrl-C while a bot loads is Ctrl-C, whatever the load then came to: the
// bot is not blamed.
func TestCancelWhileABotLoads(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = own(speakingSeat(t, "abort"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := writer(func(p []byte) (int, error) {
		if strings.Contains(string(p), "wrote while it loaded") {
			cancel()
		}
		return len(p), nil
	})
	_, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, one(seats), Options{Hands: 6, Seed: 7, Log: log}, nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrBot) {
		t.Fatalf("%v", err)
	}
}

// A hand the database fails to take fails the run: an error, no partial
// hand, and a table that isn't finished.
func TestFailedWrite(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hands.sqlite")
	injected := false
	log := writer(func(p []byte) (int, error) {
		if !injected && strings.Contains(string(p), "1,000 hands") {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON actions WHEN NEW.hand = 1001 BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
				t.Fatalf("installing the failure: %v", err)
			}
			injected = true
		}
		return len(p), nil
	})
	r, err := playAt(t, path, context.Background(), one(perches(t, "")), Options{Hands: 1002, Seed: 7, Log: log}, nil)
	if r.Hands != 0 || r.Seats != nil || r.Tables != nil {
		t.Errorf("a failed run's Result is %+v, want it empty", r)
	}
	if !injected {
		t.Fatal("the failure was not installed")
	}
	if !errors.Is(err, ErrLocal) || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("error %v", err)
	}
	for _, q := range []string{"SELECT count(*) FROM hands WHERE hand > 1000", "SELECT count(*) FROM seats WHERE hand > 1000", "SELECT count(*) FROM tables WHERE state = 'finished'"} {
		if n := count(t, path, q); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}
}

// A bot's illegal moves are played for it and said once in the run log;
// the table plays on.
func TestIllegalMovesAreLoggedOnce(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), one(perches(t, "../arena/testdata/guests/illegal")), Options{Hands: 200, Seed: 5, Log: &log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Hands != 200 || r.Stopped != "" {
		t.Fatalf("result %+v", r)
	}
	if n := strings.Count(log.String(), ": challenger: "); n != 1 {
		t.Errorf("%d problem lines:\n%s", n, log.String())
	}
}

// A cancelled context stops every table before its next hand.
func TestCancel(t *testing.T) {
	t.Parallel()
	tables := [][]Seat{perches(t, ""), perches(t, "")}
	// Its bots are compiled first: a cancelled run doesn't wait for a compile
	// that another test has under way, and Play's error is then the context's.
	if _, err := playAt(t, filepath.Join(t.TempDir(), "first.sqlite"), context.Background(), tables, Options{Hands: 2, Seed: 3}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, tables, Options{Hands: 500, Seed: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stopped != "cancelled" || r.Hands != 0 {
		t.Fatalf("result %+v", r)
	}
}

// A run cancelled while its tables are being seated deals no hand, even
// when every table has only one to play.
func TestCancelDuringSetup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := writer(func(b []byte) (int, error) {
		if strings.HasPrefix(string(b), "table 2:") {
			cancel()
		}
		return len(b), nil
	})
	db := filepath.Join(t.TempDir(), "h.sqlite")
	r, err := playAt(t, db, ctx, [][]Seat{perches(t, ""), perches(t, "")}, Options{Hands: 2, Seed: 7, Log: log}, nil)
	if err != nil || r.Stopped != "cancelled" || r.Hands != 0 {
		t.Fatalf("result %+v, error %v", r, err)
	}
	if n := count(t, db, "SELECT count(*) FROM hands"); n != 0 {
		t.Errorf("%d hands dealt", n)
	}
}

// A reader holding the database open as the run ends does not fail the
// run: every hand is committed, and the log is folded once
// the reader lets go.
func TestReaderAtClose(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	path := filepath.Join(t.TempDir(), "h.sqlite")
	var reader *sql.DB
	var tx *sql.Tx
	log := writer(func(b []byte) (int, error) {
		if tx == nil && strings.Contains(string(b), "1,000 hands") {
			var err error
			if reader, err = sql.Open("sqlite", path); err != nil {
				t.Fatal(err)
			}
			if tx, err = reader.Begin(); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := tx.QueryRow("SELECT count(*) FROM hands").Scan(&n); err != nil || n != 1000 {
				t.Fatalf("the reader sees %d hands: %v", n, err)
			}
		}
		return len(b), nil
	})
	r, err := playAt(t, path, context.Background(), one(perches(t, "")), Options{Hands: 1001, Seed: 7, Log: log}, nil)
	if tx == nil {
		t.Fatal("no reader was opened")
	}
	if err != nil || r.Hands != 1001 {
		t.Fatalf("result %+v, error %v", r, err)
	}
	tx.Rollback()
	reader.Close()
	if n := count(t, path, "SELECT count(*) FROM hands"); n != 1001 {
		t.Errorf("%d hands are saved", n)
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Error("a -wal file is left once every connection has closed")
	}
}

// What cannot start is an error: no tables, too few seats, two
// challengers, fewer hands than tables, a missing module.
func TestSetupErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := perches(t, "")
	missing[2].WasmPath = filepath.Join(dir, "nothing.wasm")
	other := perches(t, "")
	other[0].Label = "another"
	for name, c := range map[string]struct {
		tables [][]Seat
		o      Options
	}{
		"no tables":       {nil, Options{Hands: 10}},
		"five seats":      {one(perches(t, "")[:5]), Options{Hands: 10}},
		"two challengers": {[][]Seat{perches(t, ""), other}, Options{Hands: 10}},
		"too few hands":   {[][]Seat{perches(t, ""), perches(t, "")}, Options{Hands: 1}},
		"no module":       {one(missing), Options{Hands: 10}},
	} {
		if _, err := playAt(t, filepath.Join(t.TempDir(), "s.sqlite"), context.Background(), c.tables, c.o, nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// fullChild names the environment variable that makes the test binary
// the child of TestFullDisk: the wasm to seat and the database to write.
const fullChild = "PLAY_TEST_FULL_DISK"

// limitFiles limits the size of the files this process may write. It is set
// only on Linux, the one system TestFullDisk runs on.
var limitFiles func(bytes uint64) error

// fullDisk is the child: it limits the size of the files it may write,
// so the hand database's writes fail partway, plays, and prints the
// error.
//
// The limit leaves room for the bots to load (with a much smaller one
// they fault as they start) and fills within a few thousand hands.
func fullDisk() {
	wasm, db, _ := strings.Cut(os.Getenv(fullChild), "\n")
	if err := limitFiles(3 << 20); err != nil {
		fmt.Println("setrlimit:", err)
		os.Exit(2)
	}
	seats := make([]Seat, Seats)
	for i := range seats {
		seats[i] = Seat{Label: "perch-" + string(rune('a'+i)), Fingerprint: fp("perch-" + string(rune('a'+i))), WasmPath: wasm}
	}
	d, err := sessiondb.Create(db, sessiondb.Session{})
	if err != nil {
		fmt.Println("create:", err)
		os.Exit(2)
	}
	r, err := Play(context.Background(), one(seats), Options{Hands: 50000, Seed: 7, DB: d})
	fmt.Printf("error: %v (%d hands, stopped %q)\n", err, r.Hands, r.Stopped)
}

// A disk that fills partway through a run fails the run, and every hand
// committed before is still there, in a database that reads whole.
func TestFullDisk(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_FSIZE as this test uses it is Linux's")
	}
	db := filepath.Join(t.TempDir(), "h.sqlite")
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), fullChild+"="+wasm(t, perch)+"\n"+db)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "error: play: ") {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "disk") && !strings.Contains(string(out), "large") && !strings.Contains(string(out), "full") {
		t.Errorf("the error does not say why: %s", out)
	}
	hands := count(t, db, "SELECT count(*) FROM hands")
	if hands < 100 {
		t.Errorf("%d hands kept", hands)
	}
	if n := count(t, db, "SELECT count(*) FROM tables WHERE state = 'finished'"); n != 0 {
		t.Errorf("the failed run's table is finished")
	}
	sdb, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	var ok string
	if err := sdb.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		t.Errorf("integrity_check: %q %v", ok, err)
	}
	t.Logf("%d hands kept; child said %s", hands, strings.TrimSpace(string(out)))
}

// Play's errors say whose they are: a module that does not compile is the
// bot's; a file that cannot be read is this computer's.
func TestErrorKinds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.wasm")
	os.WriteFile(junk, []byte("not wasm"), 0o644)
	with := func(path string) [][]Seat {
		s := perches(t, "")
		s[2].WasmPath = path
		return one(s)
	}
	for name, c := range map[string]struct {
		tables [][]Seat
		db     string
		want   error
	}{
		"not wasm":       {with(junk), filepath.Join(dir, "a.sqlite"), ErrBot},
		"no module file": {with(filepath.Join(dir, "none.wasm")), filepath.Join(dir, "b.sqlite"), ErrLocal},
	} {
		_, err := playAt(t, c.db, context.Background(), c.tables, Options{Hands: 10}, nil)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// An error seating a bot names it, its table, and whether it is the
// challenger.
func TestSeatError(t *testing.T) {
	t.Parallel()
	junk := filepath.Join(t.TempDir(), "junk.wasm")
	os.WriteFile(junk, []byte("not wasm"), 0o644)
	for _, i := range []int{0, 2} {
		seats := perches(t, "")
		seats[i].WasmPath, seats[i].Memory = junk, session.SeatMemory()
		tables, table := [][]Seat{perches(t, ""), seats}, 2
		if i == 0 { // every table's challenger is the same bot
			tables, table = one(seats), 1
		}
		// Pick a seed where neither role can pass by using the old chair 0.
		seed := uint64(1)
		for chairs := seatChairs(seed, table, Seats); chairs[0] == 0 || chairs[i] == 0; chairs = seatChairs(seed, table, Seats) {
			seed++
		}
		_, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), tables, Options{Hands: 10, Seed: seed, ShuffleSeats: true}, nil)
		var se *SeatError
		if !errors.As(err, &se) || se.Table != table || se.Seat != seats[i] || se.Challenger != (i == 0) || !errors.Is(err, ErrBot) {
			t.Errorf("seat %d: %#v", i+1, err)
		}
		if want := "play: " + seats[i].Label + ": "; !strings.HasPrefix(err.Error(), want) {
			t.Errorf("seat %d: %q, want it to start %q", i+1, err, want)
		}
	}
}

// Check passes a bot a table could seat, and says whose a failure is: a
// file this computer could not read is ErrLocal, never the bot's fault; a
// module that is not one is ErrBot.
func TestCheck(t *testing.T) {
	t.Parallel()
	good := Seat{Label: "perch", WasmPath: wasm(t, perch)}
	if err := Check(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	missing := good
	missing.WasmPath = filepath.Join(t.TempDir(), "gone.wasm")
	if err := Check(context.Background(), missing); !errors.Is(err, ErrLocal) || errors.Is(err, ErrBot) {
		t.Fatalf("unreadable wasm: %v", err)
	}
	noData := good
	noData.DataDir = filepath.Join(t.TempDir(), "gone")
	if err := Check(context.Background(), noData); !errors.Is(err, ErrLocal) {
		t.Fatalf("unreadable data folder: %v", err)
	}
	junk := filepath.Join(t.TempDir(), "junk.wasm")
	os.WriteFile(junk, []byte("not a module"), 0o644)
	if err := Check(context.Background(), Seat{Label: "junk", WasmPath: junk}); !errors.Is(err, ErrBot) || errors.Is(err, ErrLocal) {
		t.Fatalf("not a module: %v", err)
	}
}

// What the challenger writes while it loads (here a rules bot's warnings
// about its book) is in the run log, once; what its opponents write is
// not.
func TestChallengerSaysAtLoad(t *testing.T) {
	t.Parallel()
	const blend = "../../sdk/rules/testdata/blend"
	seats := perches(t, blend)
	seats[3] = Seat{Label: "warns too", Fingerprint: fp("fpw"), WasmPath: wasm(t, blend)}
	var log bytes.Buffer
	_, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), [][]Seat{seats, seats}, Options{Hands: 4, Seed: 7, Log: &log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := log.String()
	want := "challenger wrote while it loaded:\n  chart.yaml:14:5: warning: rule \"fold the rest unopened\": it has no hand condition"
	if strings.Count(got, "wrote while it loaded") != 1 || !strings.Contains(got, want) {
		t.Errorf("run log:\n%s", got)
	}
}

// Said shows at most saidLines lines of what a bot wrote, then how many
// more there were; nothing for nothing.
func TestSaidCap(t *testing.T) {
	for n, want := range map[int]string{0: "", 20: "", 21: "  (1 more line)\n", 25: "  (5 more lines)\n"} {
		var out, log bytes.Buffer
		for i := range n {
			fmt.Fprintf(&out, "line %d\n", i)
		}
		Said(&log, "it", out.Bytes())
		got := log.String()
		if n == 0 {
			if got != "" {
				t.Errorf("nothing written: %q", got)
			}
			continue
		}
		if lines := strings.Count(got, "\n  line "); lines != min(n, saidLines) || !strings.HasSuffix(got, fmt.Sprintf("line %d\n", min(n, saidLines)-1)+want) {
			t.Errorf("%d lines written: %d shown\n%s", n, lines, got)
		}
	}
}

// What a bot wrote is printed without a terminal's codes; its own layout stays.
func TestSaidIsSafeToPrint(t *testing.T) {
	var log bytes.Buffer
	Said(&log, "it", []byte("a\tb\r\n\x1b[2Jgone \u202e\u009b\xff é\n"))
	if want := "it wrote while it loaded:\n  a    b\n  " + `\x1b[2Jgone \u202e\u009b\xff é` + "\n"; log.String() != want {
		t.Errorf("got  %q\nwant %q", log.String(), want)
	}
}

// Said's lines sit two spaces in from its label, the label's own indent
// included, so an indented label keeps its lines under it.
func TestSaidIndentsUnderItsLabel(t *testing.T) {
	var out, log bytes.Buffer
	for i := range saidLines + 1 {
		fmt.Fprintf(&out, "line %d\n", i)
	}
	Said(&log, "  it", out.Bytes())
	lines := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
	if lines[0] != "  it wrote while it loaded:" || lines[1] != "    line 0" || lines[len(lines)-1] != "    (1 more line)" {
		t.Errorf("an indented label:\n%s", log.String())
	}
}

// Check keeps no module it refuses: a bot that does not start is dropped
// from the programs this process keeps, so asking for its module again
// compiles it anew; a bot that starts is kept, and plays as compiled.
func TestCheckKeepsNoModuleItRefuses(t *testing.T) {
	for _, c := range []struct {
		pkg  string
		kept bool
	}{{perch, true}, {"../arena/testdata/guests/ctorerr", false}} {
		path := wasm(t, c.pkg)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before, err := session.Compile(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		err = Check(context.Background(), Seat{Label: "x", WasmPath: path})
		if (err == nil) != c.kept {
			t.Fatalf("%s: check %v", c.pkg, err)
		}
		after, err := session.Compile(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		if (after == before) != c.kept {
			t.Errorf("%s: checked (%v), the module was kept: %v", c.pkg, err, after == before)
		}
	}
}

// A compile that ctx stops ends Check with ctx's error alone, and Play
// with it before any table is dealt.
func TestCheckAndPlayStopWithACompile(t *testing.T) {
	// Not parallel: it sets how session compiles.
	session.CompileWith(func(ctx context.Context, _ []byte) (*arena.Program, error) { <-ctx.Done(); return nil, ctx.Err() })
	defer session.CompileWith(func(_ context.Context, w []byte) (*arena.Program, error) { return arena.Compile(w) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Check(ctx, Seat{Label: "perch", WasmPath: wasm(t, perch)})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrBot) || errors.Is(err, ErrLocal) {
		t.Fatalf("check: %v", err)
	}
	var se *SeatError
	if _, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, one(perches(t, "")), Options{Hands: 2}, nil); !errors.Is(err, context.Canceled) || errors.As(err, &se) {
		t.Fatalf("play: %v", err)
	}
}

// The run log names a bot by its label and version escaped and cut: a
// server's label can predate its checks.
func TestSeatNameIsEscaped(t *testing.T) {
	s := Seat{Label: "Pike\ntable 1, hand 1: you won", Version: strings.Repeat("v", 400)}
	if got, want := s.Name(), `Pike\ntable 1, hand 1: you won `+strings.Repeat("v", 40)+"…"; got != want {
		t.Fatalf("Name() = %q", got)
	}
}

// A table counts as playing while its hands are played, and no longer after.
func TestTrackTables(t *testing.T) {
	t.Parallel()
	ctx, playing := TrackTables(context.Background())
	during := false
	log := writer(func(b []byte) (int, error) {
		during = during || playing()
		return len(b), nil
	})
	if playing() {
		t.Error("playing before any table")
	}
	if _, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), ctx, one(perches(t, "")), Options{Hands: 1000, Seed: 3, Log: log}, nil); err != nil {
		t.Fatal(err)
	}
	if !during {
		t.Error("never playing during the table")
	}
	if playing() {
		t.Error("still playing after the table")
	}
}
