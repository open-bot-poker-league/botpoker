package play

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// game is a session's file, and what is played there.
type game struct {
	path  string
	specs []Spec
}

func newGame(t *testing.T, specs ...Spec) *game {
	return &game{filepath.Join(t.TempDir(), "s.sqlite"), specs}
}

// went is how a run of Tables went.
type went struct {
	Result
	done map[int]TableResult
	log  string
	db   string
	err  error
}

// play plays g's tables, or goes on with them, with o's settings. at, if given,
// sees each piece of the run log before it is written.
func (g *game) play(t *testing.T, ctx context.Context, o TablesOptions, out openOutput, at func(string)) went {
	t.Helper()
	var log bytes.Buffer // the run writes it one piece at a time
	var done doneTables
	o.Log = writer(func(p []byte) (int, error) {
		if at != nil {
			at(string(p))
		}
		return log.Write(p)
	})
	if out != nil {
		o.OutputDir = t.TempDir()
	}
	r, err := tablesAt(t, g.path, ctx, g.specs, o, done.add, out)
	return went{r, done.got, log.String(), g.path, err}
}

// again is play with no settings.
func (g *game) again(t *testing.T) went {
	t.Helper()
	return g.play(t, t.Context(), TablesOptions{}, nil, nil)
}

// whenItWrites is an output file for every Own bot, with at called as one
// writes.
func whenItWrites(at func() error) openOutput {
	return func(string) (io.WriteCloser, error) {
		return closer{writer(func(p []byte) (int, error) {
			if len(p) > 1 { // waits
				return len(p), nil
			}
			return len(p), at()
		})}, nil
	}
}

// stands checks how sp's table of w stands, by its Result, by whether it was
// reported as done, and by the file. saved is -1 for any number of hands.
func (w went) stands(t *testing.T, name string, sp Spec, want sessiondb.State, saved, tries int, why string) {
	t.Helper()
	i := slices.IndexFunc(w.Tables, func(tr TableResult) bool { return tr.Table == sp.Table })
	if i < 0 {
		t.Fatalf("%s: table %d is not in the Result", name, sp.Table)
	}
	tr := w.Tables[i]
	if _, done := w.done[sp.Table]; tr.State != want || done != (want == sessiondb.Finished) || !strings.Contains(tr.Why, why) || why == "" && tr.Why != "" || saved >= 0 && tr.Saved != saved {
		t.Errorf("%s: table %d is %q (%q), done %t, %d hands saved; want %q (%q), %d", name, sp.Table, tr.State, tr.Why, done, tr.Saved, want, why, saved)
	}
	if want != sessiondb.Finished && why != "" && !strings.Contains(w.log, tr.Why) {
		t.Errorf("%s: the run log doesn't say why table %d is %s:\n%s", name, sp.Table, want, w.log)
	}
	if _, after, _ := strings.Cut(w.log, tr.Why); want == sessiondb.ToPlay && why != "" {
		line, _, _ := strings.Cut(after, "\n")
		if n := strings.Count(tr.Why+line, "blamed"); n != 1 {
			t.Errorf("%s: the run log says %d times that no bot is blamed: %s%s", name, n, tr.Why, line)
		}
	}
	hands, used := 0, 0
	for _, l := range logOf(t, w.db, sp.Table) {
		switch kind, _, _ := strings.Cut(l, " "); kind {
		case "hand":
			hands++
		case "try":
			used++
		case "stopped":
			used--
		}
	}
	for _, q := range []string{"SELECT count(*) FROM hands WHERE table_no = %d", "SELECT count(DISTINCT hand) FROM seats WHERE table_no = %d"} {
		if n := count(t, w.db, fmt.Sprintf(q, sp.Table)); n != hands {
			t.Errorf("%s: table %d has %d hands in its log and %d by %q", name, sp.Table, hands, n, q)
		}
	}
	state := count(t, w.db, fmt.Sprintf("SELECT count(*) FROM tables WHERE table_no = %d AND state = '%s'", sp.Table, want))
	if state != 1 || hands != tr.Saved || used != tries || want == sessiondb.Finished && hands != sp.Hands {
		t.Errorf("%s: table %d is %s after %d hands; in the file: %d such, %d hands, %d tries of %d", name, sp.Table, want, tr.Saved, state, hands, used, tries)
	}
}

// same checks that table n went in got as in want: one that wasn't cut off, say.
func same(t *testing.T, name string, n int, got, want went) {
	t.Helper()
	sameTable(t, name, n, got.done[n], want.done[n])
	if !slices.Equal(dump(t, got.db, n), dump(t, want.db, n)) {
		t.Errorf("%s: table %d has other rows", name, n)
	}
}

func sameTable(t *testing.T, name string, n int, a, b TableResult) {
	t.Helper()
	if a.Table != n || !reflect.DeepEqual(a, b) {
		t.Errorf("%s: table %d:\n%+v\nand figures %+v\nwant\n%+v\nand %+v", name, n, a.Seats, a.Figures, b.Seats, b.Figures)
	}
}

// sameButStop is same for a table on which the coach's bot, the challenger,
// has a saved stop: it isn't asked that decision again, so the reading of its
// fuel lacks, and nothing else does.
func sameButStop(t *testing.T, name string, n int, got, want went) {
	t.Helper()
	a, b := got.done[n], want.done[n]
	if a.Seats[0].Fault == "" || !lacksOne(a.Figures.Fuel, b.Figures.Fuel) {
		t.Errorf("%s: table %d, stop %q: fuel %+v, want one reading less than %+v", name, n, a.Seats[0].Fault, a.Figures.Fuel.Summary(), b.Figures.Fuel.Summary())
	}
	f := *a.Figures
	f.Fuel, a.Figures = b.Figures.Fuel, &f
	sameTable(t, name, n, a, b)
	if !slices.Equal(dump(t, got.db, n), dump(t, want.db, n)) {
		t.Errorf("%s: table %d has other rows", name, n)
	}
}

// Tables, numbered by the caller, that are cut off go on to the same end in
// another run: the stop of the coach's bot, saved and not asked for again, is in
// the run's Results, its Health and its log, as if it had come now.
func TestTablesGoOn(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = Seat{Label: "mine", Fingerprint: fp("mine"), WasmPath: bot(t, "", "unreachable"), Own: true}
	seats[3].Unavailable = "it can't be had"
	g := newGame(t, Spec{Table: 3, Seed: 6, Hands: 60, Seats: seats}, Spec{Table: 12, Seed: 5, Hands: 60, Seats: seats})
	want := g.again(t)
	stop := want.done[12].Seats[0].Fault
	if want.err != nil || stop == "" || len(want.done) != 2 || want.Hands != 120 {
		t.Fatalf("%q, %d hands, %v", stop, want.Hands, want.err)
	}
	figuresOK(t, "whole", want.db, want.Result)
	for _, sp := range g.specs {
		want.stands(t, "whole", sp, sessiondb.Finished, 60, 1, "")
	}
	if n := strings.Count(want.log, "mine stopped: "+stop); n != 2 {
		t.Errorf("the run log says %d times that it stopped:\n%s", n, want.log)
	}
	if s := want.Seats[0].Health.Stops; len(s) != 2 || s[0].Table != 3 || s[1].Table != 12 {
		t.Errorf("its stops, by table: %+v", s)
	}
	lines := map[int][]string{3: logOf(t, g.path, 3), 12: logOf(t, g.path, 12)}
	wantRows := map[int][]string{3: dump(t, g.path, 3), 12: dump(t, g.path, 12)}
	whole := kept(t, g.path)
	at := slices.IndexFunc(lines[12], func(l string) bool { return strings.HasPrefix(l, "fault ") })
	for _, n := range []int{at, at + 1, at + 2, len(lines[12]) - 1} {
		name := fmt.Sprint("cut at ", n)
		whole()
		for table := range lines {
			cutLog(t, g.path, table, min(n, len(lines[table])-1))
		}
		got := g.again(t)
		if got.err != nil || got.Hands != 120 || !reflect.DeepEqual(got.Seats, want.Seats) {
			t.Errorf("%s: %d hands, %v\n%+v\nwant\n%+v", name, got.Hands, got.err, got.Seats, want.Seats)
		}
		tries := 2 // a try for the hands still to play
		if n == at {
			tries++ // that one free start, to judge the stop, is used, and the stop isn't saved
		}
		got.stands(t, name, g.specs[1], sessiondb.Finished, 60, tries, "")
		if n == at {
			sameTable(t, name, 12, got.done[12], want.done[12])
		} else {
			sameButStop(t, name, 12, got, want)
		}
		for table, rows := range wantRows {
			sameRows(t, name, dump(t, g.path, table), rows)
		}
		figuresOK(t, name, got.db, got.Result)
	}
}

// A bot that a log says didn't load isn't loaded again: a stand-in plays from
// the first hand, for the same reason.
func TestASavedLoadFailure(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[2] = own(speakingSeat(t, "abort"))
	g := newGame(t, Spec{Table: 4, Seed: 5, Hands: 30, Seats: seats})
	g.logged(t, 0, func(l *tablelog.Log) (err error) {
		for c := 0; c < 3 && err == nil; c++ {
			if _, _, err = l.Load(c); err != nil {
				break
			}
			if c < 2 {
				err = l.Loaded(c, tablelog.Cost{})
			} else {
				err = l.LoadFailed(c, "deadline", "too slow")
			}
		}
		return err
	})
	got := g.again(t)
	got.stands(t, "load", g.specs[0], sessiondb.Finished, 30, 2, "")
	s := got.done[4].Seats[2]
	if s.FaultKind != "deadline" || !strings.Contains(s.Fault, "too slow") || s.Hands != 0 || strings.Contains(got.log, "wrote while it loaded") || got.Seats[2].Fault != s.Fault || len(got.Seats[2].Health.Stops) != 1 {
		t.Errorf("%+v\n%s", got.Seats[2], got.log)
	}
}

// logged tells the log of g's ith table something, as a run would that is cut
// off then.
func (g *game) logged(t *testing.T, i int, do func(*tablelog.Log) error) {
	t.Helper()
	bots, tables := seatsOf(g.specs)
	db, err := sessiondb.Open(g.path)
	if errors.Is(err, os.ErrNotExist) {
		if db, err = sessiondb.Create(g.path, sessiondb.Session{}); err == nil {
			err = db.Prepare(PlayFormat, rows(bots), tables)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, _, plan, err := db.Plan()
	if err != nil {
		t.Fatal(err)
	}
	for j := range bots {
		bots[j].Memory = session.SeatMemory()
	}
	tb := (&run{db: db, cfg: runConfig{standUp: true}, totals: map[string]*total{}, log: io.Discard}).newTable(plan[i], bots)
	if err := do(tb.log); err != nil {
		t.Fatal(err)
	}
}

// useTries leaves n tries used at g's ith table, each cut off as a bot loaded.
func (g *game) useTries(t *testing.T, i, n int) {
	t.Helper()
	for range n {
		g.logged(t, i, func(l *tablelog.Log) error { _, _, err := l.Load(0); return err })
	}
}

// A log that can't be trusted sets its own table aside alone, before any bot
// loads, wherever it is in the list. It is left as it is.
func TestABadLog(t *testing.T) {
	t.Parallel()
	spoil := []string{"UPDATE events SET line = 'loaded 1' WHERE table_no = ?", "UPDATE tables SET seed = '99' WHERE table_no = ?"}
	for at := range 3 {
		g := newGame(t)
		for n := 1; n <= 3; n++ {
			g.specs = append(g.specs, Spec{Table: n, Seed: uint64(4 + n), Hands: 30, Seats: perches(t, "")})
		}
		g.useTries(t, at, 1)
		sqlAt(t, g.path, spoil[at%2], at+1)
		before := logOf(t, g.path, at+1)
		got := g.again(t)
		if got.err != nil || got.Stopped != "" || got.Hands != 60 {
			t.Fatalf("%d hands, stopped %q, %v", got.Hands, got.Stopped, got.err)
		}
		for i, sp := range g.specs {
			if i != at {
				got.stands(t, "beside it", sp, sessiondb.Finished, 30, 1, "")
			}
		}
		tr := got.Tables[at]
		if tr.State != sessiondb.SetAside || !strings.Contains(tr.Why, "the table's log is damaged") || !slices.Equal(logOf(t, g.path, at+1), before) {
			t.Errorf("table %d is %s (%s)", at+1, tr.State, tr.Why)
		}
		if strings.Contains(got.log, fmt.Sprintf("table %d: ", at+1)) || strings.Index(got.log, fmt.Sprintf("table %d is set aside", at+1)) != 0 {
			t.Errorf("it was seated, or said late:\n%s", got.log)
		}
	}
}

// A session of another PlayFormat isn't played, and every one before this names
// the botpoker that can finish it.
func TestOtherFormats(t *testing.T) {
	for n := 1; n < PlayFormat; n++ {
		if lastWith[n] == "" {
			t.Errorf("no version for %d", n)
		}
	}
	defer func(m map[int]string) { lastWith = m }(maps.Clone(lastWith))
	lastWith[7] = "9.8.7"
	if OtherFormat(PlayFormat) != "" || !strings.Contains(OtherFormat(7), "botpoker 9.8.7 can finish it") || !strings.Contains(OtherFormat(8), "a newer version") {
		t.Errorf("%q, %q", OtherFormat(PlayFormat), OtherFormat(7))
	}
	if !strings.Contains(OtherFormat(1), "botpoker 0.6.1 can finish it") {
		t.Errorf("the first: %q", OtherFormat(1))
	}
	g := newGame(t, Spec{Table: 1, Seed: 5, Hands: 30, Seats: perches(t, "")})
	g.useTries(t, 0, 1)
	for _, other := range []int{1, 8} {
		sqlAt(t, g.path, fmt.Sprintf("UPDATE session SET play_format = %d", other))
		if got := g.again(t); got.err == nil || len(got.Tables) != 0 || len(logOf(t, g.path, 1)) != 1 {
			t.Errorf("format %d: %+v, %v", other, got.Tables, got.err)
		}
	}
}

// A table that comes out differently waits, and is set aside the second time.
func TestATableThatPlaysDifferently(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[4].Label = "another"
	g := newGame(t, Spec{Table: 2, Seed: 5, Hands: 60, Seats: seats}, Spec{Table: 5, Seed: 6, Hands: 60, Seats: perches(t, "")})
	g.again(t)
	cutLog(t, g.path, 2, 30)
	cutLog(t, g.path, 5, 30)
	same := seats[4].WasmPath
	seats[4].WasmPath = bot(t, "", "") // it only folds
	got := g.again(t)
	got.stands(t, "once", g.specs[0], sessiondb.ToPlay, -1, 1, "the table played differently from what was saved")
	if why := got.Tables[0].Why; why != tablelog.ErrDiffers.Error() {
		t.Errorf("it says more than is known: %s", why)
	}
	got.stands(t, "once", g.specs[1], sessiondb.Finished, 60, 2, "")
	const why = "its saved hands came out differently each time they were played again. Usually that is because a bot doesn't play the same way twice, though this computer can be the cause too"
	got = g.again(t)
	got.stands(t, "twice", g.specs[0], sessiondb.SetAside, -1, 1, why)

	// Cut off just before that was saved: the log alone says that it's lost.
	sqlAt(t, g.path, "UPDATE tables SET state = ?, why = '' WHERE table_no = 2", sessiondb.ToPlay)
	seats[4].WasmPath = same
	got = g.again(t)
	got.stands(t, "cut off", g.specs[0], sessiondb.SetAside, -1, 1, why)
	if strings.Contains(got.log, "table 2: ") {
		t.Errorf("its bots were seated:\n%s", got.log)
	}
}

// A table that this computer can't play waits, gives up its place and is not
// begun again in the same run. A file that is gone uses no try. A stop that
// can't be judged does, and if that was the last one the table is set aside at once.
func TestATableThatWaits(t *testing.T) {
	t.Parallel()
	gone, traps := perches(t, ""), perches(t, "")
	gone[2].WasmPath = filepath.Join(t.TempDir(), "none.wasm")
	traps[2] = Seat{Label: "traps", Fingerprint: fp("traps"), WasmPath: bot(t, "unreachable", "")} // it did load when it was checked
	g := newGame(t, Spec{Table: 1, Seed: 5, Hands: 30, Seats: gone}, Spec{Table: 2, Seed: 6, Hands: 30, Seats: traps},
		Spec{Table: 3, Seed: 7, Hands: 30, Seats: traps}, Spec{Table: 4, Seed: 8, Hands: 30, Seats: perches(t, "")})
	g.useTries(t, 0, 2)
	g.useTries(t, 2, 2)
	got := g.play(t, t.Context(), TablesOptions{Parallel: 1}, nil, nil)
	if got.err != nil || got.Stopped != "" {
		t.Fatalf("%q, %v", got.Stopped, got.err)
	}
	got.stands(t, "waits", g.specs[0], sessiondb.ToPlay, 0, 2, "perch-c loaded when it was checked, but not now: ")
	got.stands(t, "waits", g.specs[1], sessiondb.ToPlay, 0, 1, "traps started when it was checked, but not now: ")
	got.stands(t, "waits", g.specs[2], sessiondb.SetAside, 0, 3, "it has no tries left, and the last ended so: traps started when")
	got.stands(t, "waits", g.specs[3], sessiondb.Finished, 30, 1, "")
	for _, s := range got.Seats {
		if s.Fault != "" {
			t.Errorf("%s is blamed: %s", s.Label, s.Fault)
		}
	}
}

// A bot whose process is killed in a replay is started again and uses no try,
// as nothing it is asked there is new. In new hands it uses one.
func TestAProcessKilledAtATable(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	seats := perches(t, "")
	seats[1] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", says+waits), Own: true}
	g := newGame(t, Spec{Table: 2, Seed: 5, Hands: 60, Seats: seats})
	want := g.again(t)
	rows, whole := dump(t, g.path, 2), kept(t, g.path)
	for _, c := range []struct {
		name       string
		cut, tries int
	}{{"new hands", 0, 2}, {"a replay", 60, 2}} { // the second lacks its last hands, which need a try
		whole()
		cutLog(t, g.path, 2, c.cut)
		kills := 0
		got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error {
			if kills++; kills > 1 { // the bot started again writes it again
				return nil
			}
			pids := children(t)
			return syscall.Kill(pids[len(pids)-1], syscall.SIGKILL) // x's, the last one started
		}), nil)
		if got.err != nil || kills != 2 {
			t.Fatalf("%s: %d kills, %v\n%s", c.name, kills, got.err, got.log)
		}
		got.stands(t, c.name, g.specs[0], sessiondb.Finished, 60, c.tries, "")
		sameTable(t, c.name, 2, got.done[2], want.done[2])
		sameRows(t, c.name, dump(t, g.path, 2), rows)
	}
}

// A table whose tries are used and that lacks only its last hand, where a bot
// stopped, is played again as that may need no try. If it does, the table is
// set aside, though its log, opened anew, can't tell.
func TestTheLastHandNeedsATry(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); ; seed++ {
		if seed > 30 {
			t.Fatal("no table where a bot acts after that stop")
		}
		seats := perches(t, "")
		seats[1] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", "unreachable")}
		sp := Spec{Table: 6, Seed: seed, Hands: 60, Seats: seats}
		var hand int
		if _, err := fmt.Sscanf(newGame(t, sp).again(t).done[6].Seats[1].Fault, "trap at decision 3 (hand %d)", &hand); err != nil {
			t.Fatal(err)
		}
		sp.Hands = hand
		g := newGame(t, sp)
		g.useTries(t, 0, 2)
		g.again(t).stands(t, "whole", g.specs[0], sessiondb.Finished, hand, 3, "")
		cutLog(t, g.path, 6, len(logOf(t, g.path, 6))-1)
		got := g.again(t)
		if len(got.done) == 1 {
			got.stands(t, "no try needed", g.specs[0], sessiondb.Finished, hand, 3, "")
			continue
		}
		if tr := got.Tables[0]; tr.State != sessiondb.SetAside || !strings.HasPrefix(tr.Why, "it has no tries left. A table has 3 tries. It uses one up when ") || tr.Saved != hand-1 {
			t.Errorf("%q (%q), %d hands saved", tr.State, tr.Why, tr.Saved)
		}
		return
	}
}

// Two tables use their last try in one run, one as this computer refused the
// bot's process memory and one as that was killed. Only the first says so: in
// this run and as it is saved.
func TestATableThatMemoryCostATry(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	var specs []Spec
	for i, start := range []string{"", "(global.set $i (i32.const 0))"} { // not the same bot: each has its process
		seats := perches(t, "")
		x := "x" + strconv.Itoa(i)
		seats[1] = Seat{Label: x, Fingerprint: fp(x), WasmPath: bot(t, start, says+waits), Own: true}
		specs = append(specs, Spec{Table: 2 + i, Seed: 5, Hands: 60, Seats: seats})
	}
	g := newGame(t, specs...)
	g.useTries(t, 0, 2)
	g.useTries(t, 1, 2)
	stops := 0
	got := g.play(t, t.Context(), TablesOptions{Parallel: 1}, whenItWrites(func() error {
		pids := children(t)
		pid := pids[len(pids)-1] // the last one started
		if stops++; stops == 1 {
			// What Go's runtime says there, just before it ends the process:
			// one that is really refused memory says so only nearly always.
			if err := os.WriteFile(fmt.Sprintf("/proc/%d/fd/2", pid), []byte("fatal error: runtime: cannot allocate memory\n"), 0); err != nil {
				return err
			}
			return syscall.Kill(pid, syscall.SIGSEGV)
		}
		return syscall.Kill(pid, syscall.SIGKILL)
	}), nil)
	if got.err != nil || stops != 2 {
		t.Fatalf("%d stops, %v\n%s", stops, got.err, got.log)
	}
	for i, refused := range []bool{true, false} {
		got.stands(t, "set aside", g.specs[i], sessiondb.SetAside, -1, 3, "it has no tries left")
		why := got.Tables[i].Why
		if NoneToSpare(why) != refused {
			t.Errorf("table %d: %q\n%s", 2+i, why, got.log)
		}
		if n := count(t, g.path, fmt.Sprintf("SELECT count(*) FROM tables WHERE table_no = %d AND why LIKE '%%%s%%'", 2+i, noneToSpare)); (n == 1) != refused {
			t.Errorf("table %d: saved with it: %d", 2+i, n)
		}
	}
	got.blamesNobody(t, "set aside")
}

// So does a table whose last try went to a process that this computer wouldn't
// start.
func TestATableWithoutAProcess(t *testing.T) {
	if testtier.Apart(t) { // it limits its user's processes
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("the limit isn't for root")
	}
	seats := perches(t, "")
	seats[1] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", says+waits), Own: true}
	g := newGame(t, Spec{Table: 2, Seed: 5, Hands: 60, Seats: seats})
	g.useTries(t, 0, 1)
	const nproc = 6 // RLIMIT_NPROC, which syscall doesn't name
	var was syscall.Rlimit
	if err := syscall.Getrlimit(nproc, &was); err != nil {
		t.Fatal(err)
	}
	got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error {
		pids := children(t)
		if err := syscall.Setrlimit(nproc, &syscall.Rlimit{Cur: 1, Max: was.Max}); err != nil {
			return err
		}
		return syscall.Kill(pids[len(pids)-1], syscall.SIGKILL)
	}), nil)
	if err := syscall.Setrlimit(nproc, &was); err != nil {
		t.Fatal(err)
	}
	got.stands(t, "no process", g.specs[0], sessiondb.SetAside, -1, 3, "could not be started again: start a process for a bot: ")
	if why := got.Tables[0].Why; !NoneToSpare(why) {
		t.Errorf("%s", why)
	}
	got.blamesNobody(t, "no process")
}

// says writes a byte.
const says = `(i32.store (i32.const 200) (i32.const 131000)) (i32.store (i32.const 204) (i32.const 1))
	(drop (call $write (i32.const 1) (i32.const 200) (i32.const 1) (i32.const 208)))`

// waits has the bot wait until botpoker is done with what says wrote: it writes
// 2 MiB, 64 KiB at a time, more than the pipe and botpoker's reader hold. A pipe
// holds 16 pages of memory: 64 KiB where a page is 4 KiB, and 1 MiB where it is
// 64 KiB, as on some arm64 computers. So a test that kills the bot as says
// writes always does so before the call it writes in has ended, however slow the
// computer. A loop that only takes a while does not.
const waits = `(i32.store (i32.const 200) (i32.const 0)) (i32.store (i32.const 204) (i32.const 65536))
	(loop $l (drop (call $write (i32.const 1) (i32.const 200) (i32.const 1) (i32.const 208)))
		(global.set $i (i32.add (global.get $i) (i32.const 1))) (br_if $l (i32.lt_u (global.get $i) (i32.const 32))))
	(global.set $i (i32.const 0))`

// Ctrl-C gives a table its try back, but for one that comes as whose doing a
// stop was is being judged: then the try stays used, nobody is blamed and
// nothing of the stop is saved. Either way another run ends the table as if it
// had never been stopped.
func TestCtrlCAtATableWithALog(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		seat, tries  int
		start, third string
		first        bool // cancelled at once
	}{
		"before the loads":           {first: true},
		"as the first bot loads":     {seat: 0, start: says},
		"as the last bot loads":      {seat: 5, start: says},
		"as a load's stop is judged": {seat: 2, start: says + " unreachable", tries: 1},
		"in a hand":                  {seat: 1, third: says},
		"as a stop is judged":        {seat: 1, third: says + " unreachable", tries: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			seats := perches(t, "")
			seats[c.seat] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, c.start, c.third), Own: true}
			if c.seat != 0 {
				seats[0].Own = false
			}
			g := newGame(t, Spec{Table: 7, Seed: 5, Hands: 30, Seats: seats}, Spec{Table: 8, Seed: 6, Hands: 30, Seats: perchesWith(t, seats[0])})
			want := newGame(t, g.specs...).again(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			got := g.play(t, ctx, TablesOptions{Parallel: 1}, whenItWrites(func() error { cancel(); return nil }), func(s string) {
				if c.first && strings.HasPrefix(s, "table 7: ") {
					cancel()
				}
			})
			if got.err != nil || got.Stopped != "cancelled" {
				t.Fatalf("stopped %q, %v", got.Stopped, got.err)
			}
			got.stands(t, name, g.specs[0], sessiondb.ToPlay, -1, c.tries, "")
			got.stands(t, name, g.specs[1], sessiondb.ToPlay, 0, 0, "")
			if hands := got.Tables[0].Saved; (hands > 0) != (name == "in a hand") && name != "as a stop is judged" || strings.Contains(got.log, " waits") {
				t.Errorf("%s: %d hands; the log:\n%s", name, hands, got.log)
			}
			for _, s := range got.Seats {
				if s.Fault != "" {
					t.Errorf("%s: %s is blamed: %s", name, s.Label, s.Fault)
				}
			}
			if slices.ContainsFunc(logOf(t, g.path, 7), func(l string) bool { return strings.HasPrefix(l, "fault ") }) {
				t.Errorf("%s: a fault is saved", name)
			}
			again := g.again(t)
			again.stands(t, name+", again", g.specs[1], sessiondb.Finished, 30, 1, "")
			if c.start == says+" unreachable" { // never the bot's, as it did load when it was checked
				again.stands(t, name+", again", g.specs[0], sessiondb.ToPlay, 0, 2, "x started when it was checked, but not now: ")
				return
			}
			again.stands(t, name+", again", g.specs[0], sessiondb.Finished, 30, c.tries+1, "")
			same(t, name, 7, again, want)
		})
	}
}

// perchesWith is a table of Perch with challenger.
func perchesWith(t *testing.T, challenger Seat) []Seat {
	return append([]Seat{challenger}, perches(t, "")[1:]...)
}

// Ctrl-C at a table's third try, as a stop is judged, is its end.
func TestCtrlCAtTheLastTry(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", says+" unreachable"), Own: true}
	g := newGame(t, Spec{Table: 7, Seed: 5, Hands: 60, Seats: seats})
	g.useTries(t, 0, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got := g.play(t, ctx, TablesOptions{}, whenItWrites(func() error { cancel(); return nil }), nil)
	got.stands(t, "last try", g.specs[0], sessiondb.SetAside, -1, 3, "it has no tries left")
}

// With no memory for the next table, those not begun wait, as they are.
func TestTablesWaitForAnotherRun(t *testing.T) {
	t.Parallel()
	var n atomic.Uint64
	n.Store(500 * mib)
	g := newGame(t)
	for i := range 3 {
		g.specs = append(g.specs, Spec{Table: i + 1, Seed: uint64(20 + i), Hands: 40, Seats: allowed(perches(t, ""), 32)})
	}
	got := g.play(t, t.Context(), TablesOptions{Memory: free(&n), Parallel: 1}, nil, func(s string) {
		if strings.HasPrefix(s, "table 1: ") {
			n.Store(100 * mib)
		}
	})
	if got.err != nil || got.Stopped != "memory" || got.NoRoom == nil || got.NoRoom.Free != 100*mib || got.Hands != 40 {
		t.Fatalf("stopped %q after %d hands, %v, %v", got.Stopped, got.Hands, got.NoRoom, got.err)
	}
	for _, s := range got.Seats {
		if s.Fault != "" {
			t.Errorf("%s is at fault: %s", s.Label, s.Fault)
		}
	}
	got.stands(t, "memory", g.specs[0], sessiondb.Finished, 40, 1, "")
	got.stands(t, "memory", g.specs[1], sessiondb.ToPlay, 0, 0, "")
	got.stands(t, "memory", g.specs[2], sessiondb.ToPlay, 0, 0, "")
}

// A write to the session's file that fails ends the run: no more tables start,
// and one under way stops. Another run goes on from what is saved.
func TestAFailedWrite(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, where          string
		saved, tries, second int // table 2's hands and tries, and its tries at the end
	}{
		{"its first line", "TRUE", 0, 0, 1},
		{"a hand", "NEW.line LIKE 'hand 20 %'", 19, 1, 2},
		{"the last hand", "NEW.line LIKE 'hand 60 %'", 59, 1, 2},
	} {
		g := newGame(t)
		for n := 1; n <= 3; n++ {
			g.specs = append(g.specs, Spec{Table: n, Seed: uint64(4 + n), Hands: 60, Seats: perches(t, "")})
		}
		got := g.play(t, t.Context(), TablesOptions{Parallel: 1}, nil, func(s string) {
			if strings.HasPrefix(s, "table 1: ") {
				failFrom(t, g.path, 2, c.where)
			}
		})
		if !errors.Is(got.err, ErrLocal) || !strings.Contains(got.err.Error(), "injected") || got.Hands != 0 || got.Seats != nil {
			t.Fatalf("%s: %+v, %v", c.name, got.Seats, got.err)
		}
		got.stands(t, c.name, g.specs[0], sessiondb.Finished, 60, 1, "")
		got.stands(t, c.name, g.specs[1], sessiondb.ToPlay, c.saved, c.tries, got.Tables[1].Why)
		got.stands(t, c.name, g.specs[2], sessiondb.ToPlay, 0, 0, "")
		sqlAt(t, g.path, "DROP TRIGGER fail")
		again := g.again(t)
		again.stands(t, c.name+", after it", g.specs[1], sessiondb.Finished, 60, c.second, "")
		again.stands(t, c.name+", after it", g.specs[2], sessiondb.Finished, 60, 1, "")
	}
}

// blamesNobody checks that no bot has a fault, in the Result or the run log.
func (w went) blamesNobody(t *testing.T, name string) {
	t.Helper()
	seats := slices.Clone(w.Seats)
	for _, tr := range w.Tables {
		seats = append(seats, tr.Seats...)
	}
	for _, s := range seats {
		if s.Fault != "" || s.FaultKind != "" || s.Health != nil && len(s.Health.Stops) > 0 {
			t.Errorf("%s: %s is blamed: %q", name, s.Label, s.Fault)
		}
	}
	if strings.Contains(w.log, " stopped: ") || strings.Contains(w.log, "is played for it") {
		t.Errorf("%s: the run log blames a bot:\n%s", name, w.log)
	}
}

// A stop is a bot's only once its table's log holds it.
func TestAStopTheLogDoesNotTake(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[4] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", ""), Own: true}
	g := newGame(t, Spec{Table: 2, Seed: 5, Hands: 60, Seats: seats})
	g.again(t).stands(t, "whole", g.specs[0], sessiondb.Finished, 60, 1, "")
	cutLog(t, g.path, 2, 45)
	seats[4].WasmPath = bot(t, "", "unreachable") // it stops where it did not before
	got := g.again(t)
	how := ", so it isn't blamed. It stopped so: trap at decision 3 "
	got.stands(t, "a replay", g.specs[0], sessiondb.ToPlay, -1, 1, "x: it stopped, but it didn't when the table was played before, and the table played differently from what was saved"+how)
	got.blamesNobody(t, "a replay")
	got = g.again(t)
	got.stands(t, "a second one", g.specs[0], sessiondb.SetAside, -1, 1, "each time they were played again, and the last time ended so: x: it stopped, but it didn't")
	got.blamesNobody(t, "a second one")

	seats[4].WasmPath = bot(t, "", says+" unreachable")
	for at := 1; at <= 2; at++ { // as its stop is about to be judged, and once it was, as it is saved
		g = newGame(t, Spec{Table: 3, Seed: 5, Hands: 60, Seats: seats})
		n, name := 0, fmt.Sprint("a failed write, ", at)
		got = g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error {
			if n++; n == at {
				failFrom(t, g.path, 3, "TRUE")
			}
			return nil
		}), nil)
		got.stands(t, name, g.specs[0], sessiondb.ToPlay, -1, 1, "injected (1811)"+how)
		got.blamesNobody(t, name)
		if slices.Contains(logOf(t, g.path, 3), "judged 4") != (at == 2) {
			t.Errorf("%s: its log: %q", name, logOf(t, g.path, 3))
		}
	}
}

// A saved stop stays the bot's, whatever then keeps its table from its end:
// here another bot's stop, which the log doesn't take.
func TestASavedStopIsStillReported(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	t.Run("in an earlier hand", func(t *testing.T) { stopStays(t, func(x, y int) bool { return x < y }) })
	t.Run("in the same hand", func(t *testing.T) { stopStays(t, func(x, y int) bool { return x == y }) })
}

// stopStays is that at a table where x stops first, in a hand that fits the
// one that y stops in.
func stopStays(t *testing.T, fits func(x, y int) bool) {
	traps, folds := bot(t, "", "unreachable"), bot(t, "", "")
	seats := perches(t, "")
	seats[1] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: traps, Own: true}
	seats[4] = Seat{Label: "y", Fingerprint: fp("y"), WasmPath: traps, Own: true}
	sp := Spec{Table: 2, Hands: 60, Seats: seats}
	for {
		if sp.Seed++; sp.Seed > 60 {
			t.Fatal("no such table")
		}
		g := newGame(t, sp)
		g.again(t).stands(t, "both stop", sp, sessiondb.Finished, 60, 1, "")
		var hands, chairs []int
		for _, l := range logOf(t, g.path, 2) {
			if f, ok := strings.CutPrefix(l, "fault "); ok {
				var hand, chair int
				if _, err := fmt.Sscan(f, &hand, &chair); err != nil {
					t.Fatal(err)
				}
				hands, chairs = append(hands, hand), append(chairs, chair)
			}
		}
		if len(hands) != 2 {
			t.Fatalf("%d stops", len(hands))
		}
		if chairs[0] == 1 && fits(hands[0], hands[1]) {
			break
		}
	}
	check := func(name string, got went, why string) {
		t.Helper()
		got.stands(t, name, sp, sessiondb.ToPlay, -1, 1, why)
		for _, s := range append(got.Seats, got.Tables[0].Seats...) {
			if (s.Fault != "") != (s.Label == "x") {
				t.Errorf("%s: %s's fault is %q", name, s.Label, s.Fault)
			}
		}
		for _, s := range got.Seats {
			if s.Health != nil && (len(s.Health.Stops) == 1) != (s.Label == "x") {
				t.Errorf("%s: %s's stops: %v", name, s.Label, s.Health.Stops)
			}
		}
		if strings.Count(got.log, " stopped: ") != 1 || !strings.Contains(got.log, "x stopped: ") {
			t.Errorf("%s: the run log:\n%s", name, got.log)
		}
	}
	seats[4].WasmPath = folds
	g := newGame(t, sp)
	g.again(t).stands(t, "whole", sp, sessiondb.Finished, 60, 1, "")
	cutLog(t, g.path, 2, len(logOf(t, g.path, 2))-1)
	seats[4].WasmPath = traps
	check("a replay", g.again(t), "the table played differently from what was saved")

	seats[4].WasmPath = bot(t, "", says+" unreachable")
	g = newGame(t, sp)
	check("a failed write", g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error { failFrom(t, g.path, 2, "TRUE"); return nil }), nil), "injected")
}

// A failing output file ends the run and is not the table's doing: it costs no try.
func TestAnOutputFileFailsAsABotLoads(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, says, ""), Own: true}
	g := newGame(t, Spec{Table: 4, Seed: 5, Hands: 30, Seats: seats})
	for range 4 {
		got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error { return errors.New("no room") }), nil)
		if !errors.Is(got.err, ErrLocal) {
			t.Fatalf("%v", got.err)
		}
		got.stands(t, "output", g.specs[0], sessiondb.ToPlay, 0, 0, "")
	}
	g.again(t).stands(t, "after it", g.specs[0], sessiondb.Finished, 30, 1, "")
}

// The file's own trouble as a bot loads is said as that, not as the bot's.
func TestAWriteThatFailsAtALoad(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, says, ""), Own: true}
	g := newGame(t, Spec{Table: 4, Seed: 5, Hands: 30, Seats: seats})
	got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error { failFrom(t, g.path, 4, "TRUE"); return nil }), nil)
	if !errors.Is(got.err, ErrLocal) || strings.Contains(got.log, "loaded when it was checked") {
		t.Errorf("%v\n%s", got.err, got.log)
	}
	got.stands(t, "a failed write", g.specs[0], sessiondb.ToPlay, 0, 1, got.Tables[0].Why)
	got.blamesNobody(t, "a failed write")
}

// Under Play too, a load the file can't take is this computer's failure.
func TestAFailedWriteAtALoadIsNotTheBots(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, says, ""), Own: true}
	path := filepath.Join(t.TempDir(), "s.sqlite")
	_, err := playAt(t, path, t.Context(), one(seats), Options{Hands: 10, Seed: 5, OutputDir: t.TempDir()}, whenItWrites(func() error { failFrom(t, path, 1, "TRUE"); return nil }))
	if !errors.Is(err, ErrLocal) || errors.Is(err, ErrBot) || errors.As(err, new(*SeatError)) {
		t.Errorf("%#v", err)
	}
}

// Play's hands count only if all of them are saved, the last too.
func TestPlaysLastHandIsNotSaved(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s.sqlite")
	log := writer(func(p []byte) (int, error) {
		if strings.HasPrefix(string(p), "table 1: ") {
			failFrom(t, path, 1, "NEW.line LIKE 'hand 10 %'")
		}
		return len(p), nil
	})
	r, err := playAt(t, path, t.Context(), one(perches(t, "")), Options{Hands: 10, Seed: 5, Log: log}, nil)
	if !errors.Is(err, ErrLocal) || r.Hands != 0 {
		t.Errorf("%d hands, %v", r.Hands, err)
	}
}

// A finished table's upload is saved with its last hand. One that can't be made
// leaves that table to play, and no other.
func TestTheUploadIsSaved(t *testing.T) {
	t.Parallel()
	g := newGame(t, Spec{Table: 3, Seed: 5, Hands: 20, Seats: perches(t, "")}, Spec{Table: 4, Seed: 6, Hands: 20, Seats: perches(t, "")})
	bad := g.play(t, t.Context(), TablesOptions{Parallel: 1, Upload: func(tr TableResult) ([]byte, error) {
		if tr.Table == 3 {
			return nil, errors.New("no upload")
		}
		return []byte("x"), nil
	}}, nil, nil)
	if bad.err != nil {
		t.Error(bad.err)
	}
	bad.stands(t, "no upload", g.specs[0], sessiondb.ToPlay, 19, 1, "no upload")
	bad.stands(t, "after it", g.specs[1], sessiondb.Finished, 20, 1, "")
	if _, f := savedFigures(t, g.path, 3); f != nil {
		t.Error("figures of a table that is dealt again")
	}
	made := func(tr TableResult) ([]byte, error) {
		return fmt.Appendf(nil, "table %d, %d hands", tr.Table, tr.Hands), nil
	}
	g.play(t, t.Context(), TablesOptions{Upload: made}, nil, nil).stands(t, "an upload", g.specs[0], sessiondb.Finished, 20, 2, "")
	db := must(sessiondb.Open(g.path))
	defer db.Close()
	if b, err := db.Upload(3); err != nil || string(b) != "table 3, 20 hands" {
		t.Errorf("%q, %v", b, err)
	}
}

// The second replay that differs ends the table for good only once that is
// saved. If it can't be, another run may still finish it.
func TestTheLastDifferenceIsNotSaved(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	good := bot(t, "", "")
	seats[4] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: good, Own: true}
	g := newGame(t, Spec{Table: 2, Seed: 5, Hands: 60, Seats: seats})
	g.again(t)
	cutLog(t, g.path, 2, 45)
	seats[4].WasmPath = bot(t, says, "unreachable")
	g.again(t).stands(t, "once", g.specs[0], sessiondb.ToPlay, -1, 1, "played differently")
	got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error { failFrom(t, g.path, 2, "TRUE"); return nil }), nil)
	got.stands(t, "twice", g.specs[0], sessiondb.ToPlay, -1, 1, "injected")
	got.blamesNobody(t, "twice")
	sqlAt(t, g.path, "DROP TRIGGER fail")
	seats[4].WasmPath = good
	g.again(t).stands(t, "after it", g.specs[0], sessiondb.Finished, 60, 2, "")
}

// Another table's failure just as a table is about to deal costs that no try.
// Nor does a Ctrl-C at any moment around the first deal.
func TestStoppedJustBeforeTheDeal(t *testing.T) {
	t.Parallel()
	for at := range 5 {
		g := newGame(t, Spec{Table: 1, Seed: 5, Hands: 60, Seats: perches(t, "")})
		bots, tables := seatsOf(g.specs)
		db := must(sessiondb.Create(g.path, sessiondb.Session{}))
		defer db.Close()
		if err := db.Prepare(PlayFormat, rows(bots), tables); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		r := &run{log: &log, db: db, totals: map[string]*total{}, said: map[string]bool{}, cfg: runConfig{standUp: true}}
		defer r.close()
		tb := r.newTable(tables[0], bots)
		r.tables = []*table{tb}
		if err := r.seat(t.Context(), tb); err != nil {
			t.Fatal(err)
		}
		ctx := &endsAt{Context: t.Context(), left: at}
		if at == 4 {
			ctx.left, r.err = 1<<30, errors.New("another table's")
		}
		r.playTable(ctx, tb)
		went{r.result(), nil, log.String(), g.path, nil}.stands(t, fmt.Sprintf("look %d", at), g.specs[0], sessiondb.ToPlay, -1, 0, "")
	}
}

// endsAt is a context that has ended once it was looked at left times.
type endsAt struct {
	context.Context
	left int
}

func (c *endsAt) Err() error {
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}
