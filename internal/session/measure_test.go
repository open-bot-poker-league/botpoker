package session

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// A bot that plays the check's table is measured, the same each time; one
// that stops is measured up to then; one that will not start, or runs out of memory, is
// refused. A bot's data is mounted as it is in a
// session (without it, tgen will not start).
func TestMeasure(t *testing.T) {
	// Not parallel: it measures how long a bot takes.
	testtier.Push(t)
	tgen := program(t, "tgen")
	m, why, err := Measure(context.Background(), tgen, "", "testdata/guests/tgen/animals/badger")
	peak := m.Peak
	if err != nil || why != "" || peak == 0 || peak >= SeatMemory() {
		t.Fatalf("badger: peak %d, why %q, err %v", peak, why, err)
	}
	if m.Decision <= 0 || m.Decision >= time.Second {
		t.Errorf("badger: %v a decision, on average", m.Decision)
	}
	if again, _, _ := Measure(context.Background(), tgen, "", "testdata/guests/tgen/animals/badger"); again.Peak != peak {
		t.Errorf("badger measured %d, then %d", peak, again.Peak)
	}
	var refused *Refused
	if m, why, err := Measure(context.Background(), tgen, "", ""); !errors.As(err, &refused) || m != (Measurement{}) || why != "" || !strings.Contains(refused.Reason, "config.json") {
		t.Errorf("tgen without its data: %+v, why %q, err %v; want refused, naming the file it could not open", m, why, err)
	}
	// A bot that starts and then stops (here, a trap) is not refused: it
	// is measured up to then.
	if m, why, err := Measure(context.Background(), program(t, "recurse"), "", ""); err != nil || m.Peak == 0 || m.Short || m.Stopped != arena.FaultTrap || !strings.Contains(why, "stopped in the check (trap:") {
		t.Errorf("recurse: %+v, why %q, err %v", m, why, err)
	}
	// One that stops near its memory limit saying it ran out is refused,
	// the reason naming what a table gives it.
	if m, why, err := Measure(context.Background(), program(t, "membomb"), "", ""); !errors.As(err, &refused) || m != (Measurement{}) || why != "" ||
		refused.Reason != OutOfMemory(0) || !strings.HasPrefix(refused.Reason, "it stopped near its memory limit in the check, saying it ran out of memory") {
		t.Errorf("membomb: %+v, why %q, err %v", m, why, err)
	}
	if _, _, err := Measure(context.Background(), tgen, "", "no/such/dir"); err == nil {
		t.Error("measured with data that is not there")
	}
	t.Logf("badger's peak: %d MiB, %v a decision", peak>>20, m.Decision)
}

// countdown is a context whose Err is nil for its first n calls and
// context.Canceled after: a Ctrl-C at a known point of a table.
type countdown struct {
	context.Context
	n     int32
	asked atomic.Int32
}

func (c *countdown) Err() error {
	if c.asked.Add(1) > c.n {
		return context.Canceled
	}
	return nil
}

// A Ctrl-C during the check's table stops it before its next hand, and
// Measure says it was stopped: it doesn't play the rest of the table.
func TestMeasureStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx := &countdown{Context: context.Background(), n: 10}
	caller := program(t, "caller")
	_, why, err := Measure(ctx, caller, "", "")
	// Asked at the start and before the deal (nil), before hands 2 to 9
	// (nil), before hand 10 (stop), then once more as the table ends.
	if !errors.Is(err, context.Canceled) || why != "" || ctx.asked.Load() != 12 {
		t.Fatalf("why %q, err %v, asked %d times", why, err, ctx.asked.Load())
	}
}

// A Ctrl-C before the check's table deals stops Measure before any hand:
// at its start, nothing seated; once the table is seated, before Play
// (whose Stop is asked only from hand 2).
func TestMeasureCancelledBeforeTheTable(t *testing.T) {
	t.Parallel()
	caller := program(t, "caller")
	for n, asked := range map[int32]int32{0: 1, 1: 2} {
		ctx := &countdown{Context: context.Background(), n: n}
		if _, why, err := Measure(ctx, caller, "", ""); !errors.Is(err, context.Canceled) || why != "" || ctx.asked.Load() != asked {
			t.Errorf("cancelled after %d asks: why %q, err %v, asked %d times, want %d", n, why, err, ctx.asked.Load(), asked)
		}
	}
}

// The check's table names each chair's bot, as a run would: the bot by its
// fingerprint, each copy by one of its own. A guest that reads the chairs
// stops at any other table.
func TestMeasureNamesTheChairs(t *testing.T) {
	t.Parallel()
	named := program(t, "named")
	if m, why, err := Measure(context.Background(), named, strings.Repeat("a", 64), ""); err != nil || why != "" || m.Stops != 0 {
		t.Fatalf("named: %+v, why %q, err %v", m, why, err)
	}
	if _, why, err := Measure(context.Background(), named, "", ""); err != nil || !strings.Contains(why, "exit code 1") {
		t.Fatalf("its own chair unnamed: why %q, err %v", why, err)
	}
}

// The peak is the most any copy of the bot held, not the first's alone: a
// bot may take more in another chair than in the one it is measured in. If
// a copy stops, it is the most any held until then.
func TestMeasurePeakIsAnyCopys(t *testing.T) {
	fp := strings.Repeat("a", 64)
	m, why, err := Measure(context.Background(), program(t, "chair3grows"), fp, "") // 2 pages, and 100 more in chair 3
	if err != nil || why != "" || m.Peak != 102<<16 {
		t.Errorf("a peak of %d pages, want 102: why %q, err %v", m.Peak>>16, why, err)
	}
	m, why, err = Measure(context.Background(), program(t, "chair3stops"), fp, "")
	if err != nil || !strings.HasPrefix(why, "it stopped in the check (trap: ") || m.Stops == 0 || m.Peak != 2<<16 {
		t.Errorf("a copy stopped: peak %d, %d stops, why %q, err %v", m.Peak, m.Stops, why, err)
	}
}

// A bot that keeps notes on each opponent, by fingerprint, holds as much in
// the check as against six different bots, so the budget its peak gives it
// is enough there. A copy that replaces another is one more opponent.
func TestMeasureCountsNotesOnOpponents(t *testing.T) {
	notes, fp := program(t, "notes"), strings.Repeat("a", 64) // 2 pages, and 100 for each bot it meets
	m, why, err := Measure(context.Background(), notes, fp, "")
	if err != nil || why != "" || m.Stops != 0 || m.Peak != 602<<16 {
		t.Fatalf("a peak of %d pages, want 602: %+v, why %q, err %v", m.Peak>>16, m, why, err)
	}
	state := sdk.State{Hand: 1, Seats: make([]sdk.SeatState, measureSeats), Legal: sdk.Legal{Check: true}}
	for i := range state.Seats {
		state.Seats[i].Fingerprint = strings.Repeat(string(rune('a'+i)), 64)
	}
	bot, err := SeatWithin(notes, nil, limits.MemoryBudget(int64(m.Peak)))
	if err != nil {
		t.Fatal(err)
	}
	defer bot.Close()
	bot.Act(state)
	if r := bot.Report(); r.Fault != nil || r.MemoryBytes != m.Peak {
		t.Errorf("against five other bots: %d pages, fault %v", r.MemoryBytes>>16, r.Fault)
	}

	// All in every hand, copies bust and are replaced. With notes of one page.
	m, why, err = Measure(context.Background(), program(t, "shovingnotes"), fp, "")
	if err != nil || why != "" || m.Stops != 0 || m.Peak < 20<<16 {
		t.Errorf("a peak of %d pages with copies replaced, want 20 or more: %+v, why %q, err %v", m.Peak>>16, m, why, err)
	}
	if again, _, _ := Measure(context.Background(), program(t, "shovingnotes"), fp, ""); again.Peak != m.Peak {
		t.Errorf("a peak of %d, then %d", m.Peak, again.Peak)
	}
	t.Logf("with copies replaced: %d pages", m.Peak>>16)
}

// Measure says that a bot ran out of time whichever of its stops that was,
// and not when none was.
func TestTallyTimedOut(t *testing.T) {
	t.Parallel()
	stopped := func(act string) *arena.Bot {
		wasm, err := wasmtime.Wat2Wasm(watGuest(2, act))
		if err != nil {
			t.Fatal(err)
		}
		p, err := arena.Compile(wasm)
		if err != nil {
			t.Fatal(err)
		}
		b, err := p.Start(arena.Config{Limits: arena.Limits{DecisionFuel: 1e12, DecisionTimeout: 50 * time.Millisecond}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		b.Act(sdk.State{Hand: 1, Seats: make([]sdk.SeatState, measureSeats), Legal: sdk.Legal{Check: true}})
		return b
	}
	trap, late := stopped("unreachable"), stopped("(loop $on (br $on)) (i64.const 0)")
	for _, c := range []struct {
		sat   []*arena.Bot
		first arena.FaultKind
		want  bool
	}{
		{[]*arena.Bot{trap}, arena.FaultTrap, false},
		{[]*arena.Bot{late}, arena.FaultDeadline, true},
		{[]*arena.Bot{trap, late}, arena.FaultTrap, true},
		{[]*arena.Bot{late, trap}, arena.FaultDeadline, true},
	} {
		var m Measurement
		all := tally{sat: c.sat, spare: (*arena.Bot).Spare, said: map[*arena.Bot]*words{}}
		for _, b := range c.sat {
			all.said[b] = &words{}
			all.stop("", b)
		}
		all.count(&m)
		if m.Stopped != c.first || m.Stops != len(c.sat) || m.TimedOut != c.want {
			t.Errorf("first %s of %d stops: %+v, want timed out %v", c.first, len(c.sat), m, c.want)
		}
	}
}
