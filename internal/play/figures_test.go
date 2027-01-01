package play

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/fuel"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// figuresOK checks the figures saved with each of r's tables in the file db: they
// add up to r's fuel, and to the health of each of the coach's own bots. It returns
// the scores of db's hands.
func figuresOK(t *testing.T, name, db string, r Result) scores.Scores {
	t.Helper()
	tables := slices.SortedFunc(slices.Values(r.Tables), func(a, b TableResult) int { return a.Table - b.Table })
	bots := make([][]string, tables[len(tables)-1].Table)
	bot := func(s SeatResult) string { return s.Label + s.Fingerprint }
	var meter fuel.Meter
	all := map[string]*health.Health{}
	for _, s := range r.Seats {
		if s.Health != nil {
			all[bot(s)] = &health.Health{}
		}
	}
	for _, tr := range tables {
		for _, s := range tr.Seats {
			bots[tr.Table-1] = append(bots[tr.Table-1], s.Fingerprint)
		}
		hands, f := savedFigures(t, db, tr.Table)
		if f == nil || f.Format != FiguresFormat || hands != tr.Saved || hands != tr.Hands {
			t.Fatalf("%s: table %d: %+v of %d hands, not of %d", name, tr.Table, f, hands, tr.Hands)
		}
		if f.Fuel != nil {
			meter.Merge(f.Fuel)
		}
		for i, h := range f.Health {
			// The bot's own count of its decisions is kept apart from the meter.
			if i == slices.IndexFunc(tr.Seats, func(s SeatResult) bool { return bot(s) == bot(r.Seats[0]) }) && f.Fuel != nil && h.Stops == nil {
				n := uint64(0)
				if x := f.Fuel.Summary(); x != nil {
					n = x.Decisions
				}
				if n != uint64(h.Decisions) {
					t.Errorf("%s: table %d: fuel of %d decisions, and the bot made %d", name, tr.Table, n, h.Decisions)
				}
			}
			sum := all[bot(tr.Seats[i])]
			if sum == nil {
				t.Fatalf("%s: table %d, chair %d: health of a bot that isn't the coach's", name, tr.Table, i)
			}
			first := ""
			if h.FirstFailed != nil {
				first = h.FirstFailed.Reason
			}
			sum.Add(tr.Table, h.Decisions, h.Errors, h.Illegal, first)
			for _, s := range h.Stops {
				sum.Stop(s.Table, s.Kind, s.Reason)
			}
		}
	}
	if !reflect.DeepEqual(meter.Summary(), r.Fuel) {
		t.Errorf("%s: fuel %+v, want %+v", name, meter.Summary(), r.Fuel)
	}
	for _, s := range r.Seats {
		if h := all[bot(s)]; !reflect.DeepEqual(h, s.Health) {
			t.Errorf("%s: %s: health %+v, want %+v", name, s.Label, h, s.Health)
		}
	}
	got, err := tally.Read(db, bots)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return got
}

// savedFigures are those of a table in the session's file at path, and of how
// many hands; nil if there are none.
func savedFigures(t *testing.T, path string, table int) (hands int, f *Figures) {
	t.Helper()
	db := must(sql.Open("sqlite", path))
	defer db.Close()
	var raw []byte
	err := db.QueryRow("SELECT hands, data FROM figures WHERE table_no = ?", table).Scan(&hands, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err = errors.Join(err, json.Unmarshal(raw, &f)); err != nil {
		t.Fatal(err)
	}
	return hands, f
}

// The figures saved with a run's tables are those of its result, however the
// tables went: as starter and table play them, to the end or not, and as
// league does.
func TestFiguresAreSaved(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	guest := func(name string) []Seat { return perches(t, "../arena/testdata/guests/"+name) }
	gone := func(chair int) []Seat {
		seats := perches(t, perch)
		seats[chair].Unavailable = "it can't be had"
		return seats
	}
	two := guest("illegal")
	two[4] = Seat{Label: "the coach's too", Fingerprint: fp("two"), WasmPath: wasm(t, "../arena/testdata/guests/exit"), Own: true}
	opponentExits := perches(t, perch)
	opponentExits[4] = Seat{Label: "exits", Fingerprint: fp("exits"), WasmPath: wasm(t, "../arena/testdata/guests/exit")}
	for _, c := range []struct {
		name  string
		seats []Seat
		hands int // the challenger's, at two tables; -1 for some of them
	}{
		{"whole", perches(t, ""), 300},
		{"the coach's bot", perches(t, perch), 80},
		{"illegal moves", guest("illegal"), 80},
		{"errors", guest("panic"), 80},
		{"the challenger stops", guest("exit"), -1},
		{"an opponent stops", opponentExits, -1},
		{"two of the coach's bots", two, -1},
		{"no challenger from hand 1", gone(0), 0},
		{"no opponent from hand 1", gone(3), 80},
	} {
		hands := 80
		if c.name == "whole" { // long enough for a bot to lose all its chips
			hands = 300
		}
		if c.seats[0].Unavailable == "" && c.seats[3].Unavailable == "" { // as starter and table play: a stop ends the run
			db := filepath.Join(t.TempDir(), "h.sqlite")
			r, err := playAt(t, db, context.Background(), [][]Seat{c.seats, c.seats}, Options{Hands: hands, Seed: 11, ShuffleSeats: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			s := figuresOK(t, "Play, "+c.name, db, r)
			if stopped := r.Stopped != ""; stopped != (c.hands < 0) || stopped != (r.Hands < hands) || s.Hands != r.Hands {
				t.Errorf("Play, %s: stopped %q after %d hands, %d scored", c.name, r.Stopped, r.Hands, s.Hands)
			}
		}
		db := filepath.Join(t.TempDir(), "h.sqlite")
		var done doneTables
		r, err := tablesAt(t, db, context.Background(), []Spec{{Table: 4, Seed: 3, Hands: hands / 2, Seats: c.seats}, {Table: 2, Seed: 4, Hands: hands / 2, Seats: c.seats}}, TablesOptions{}, done.add, nil)
		if err != nil {
			t.Fatal(err)
		}
		s := figuresOK(t, "Tables, "+c.name, db, r)
		if len(done.got) != 2 || r.Hands != hands || s.Hands != r.Seats[0].Hands || c.hands >= 0 && s.Hands != c.hands {
			t.Errorf("Tables, %s: %d hands, %d scored", c.name, r.Hands, s.Hands)
		}
		if n := count(t, db, "SELECT count(*) FROM seats a JOIN seats b USING (table_no, chair) WHERE b.hand = a.hand + 1 AND a.stack = 0 AND b.start > 0"); c.name == "whole" && n == 0 {
			t.Error("nobody lost all its chips and bought in again: not the case meant")
		}
	}
}

// A run cut short by Ctrl-C has the figures of the hands it dealt.
func TestFiguresOfATableCutShort(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seats := perches(t, perch)
	db := filepath.Join(t.TempDir(), "h.sqlite")
	log := writer(func(p []byte) (int, error) {
		if strings.Contains(string(p), commas(progressEvery)+" hands") {
			cancel()
		}
		return len(p), nil
	})
	r, err := playAt(t, db, ctx, one(seats), Options{Hands: 3 * progressEvery, Seed: 3, Log: log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := figuresOK(t, "cut short", db, r); s.Hands != r.Hands || r.Hands >= 3*progressEvery {
		t.Errorf("%d hands, %d scored", r.Hands, s.Hands)
	}
}

// lacksOne is whether a is b without one reading.
func lacksOne(a, b *fuel.Meter) bool {
	total := func(m *fuel.Meter) (x struct{ Readings, Total uint64 }) {
		raw, _ := json.Marshal(m)
		json.Unmarshal(raw, &x)
		return x
	}
	if a == nil || b == nil {
		return false
	}
	x, y := total(a), total(b)
	sum := *a
	sum.Add(y.Total - x.Total)
	return x.Readings+1 == y.Readings && sum == *b
}

func TestLacksOne(t *testing.T) {
	meter := func(used ...uint64) *fuel.Meter {
		m := new(fuel.Meter)
		for _, x := range used {
			m.Add(x)
		}
		return m
	}
	b := meter(1000, 2000, 5000)
	if !lacksOne(meter(1000, 2000), b) || !lacksOne(meter(2000, 5000), b) {
		t.Error("one reading less: refused")
	}
	for name, a := range map[string]*fuel.Meter{"none": meter(1000, 2000, 5000), "two": meter(5000), "another": meter(1000, 3000), "more": meter(1, 1000, 2000, 5000), "no meter": nil} {
		if lacksOne(a, b) {
			t.Errorf("%s: taken", name)
		}
	}
}

// The figures saved with a table are read by later runs, of a newer botpoker
// too. If this test fails because a name, or what a number counts, has
// changed, FiguresFormat must go up with it: else old figures read as zeros.
func TestFiguresAsJSON(t *testing.T) {
	h := new(health.Health)
	x := &Figures{Format: FiguresFormat, Fuel: new(fuel.Meter), Health: map[int]*health.Health{4: h}}
	x.Fuel.Add(70)
	h.Add(3, 9, 2, 1, "bad")
	h.Stop(3, "fuel", "ran out")
	got, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"format":1,` +
		`"fuel":{"readings":1,"total":70,"max":70,"bins":[[67,1]]},` +
		`"health":{"4":{"decisions":9,"errors":2,"illegal":1,"failed_share":0.3333333333333333,"first_failed":{"table":3,"reason":"bad"},"stops":[{"table":3,"kind":"fuel","reason":"ran out"}]}}}`
	if string(got) != want {
		t.Errorf("%s\nnot\n%s", got, want)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
