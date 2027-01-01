package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// A run's play.Result becomes results.json's seats, defenders (in the
// order they first sit) and tables, each listing its bots in seat order.
func TestSeatsAndTables(t *testing.T) {
	seat := func(fp string) play.SeatResult {
		return play.SeatResult{Fingerprint: fp, Label: "bot " + fp, Hands: 10, Chips: 5, BB100: 2.5, SE2: 1}
	}
	res := play.Result{
		Seats: []play.SeatResult{seat("a"), seat("b"), seat("c")},
		Tables: []play.TableResult{
			{Table: 1, Hands: 6, Seats: []play.SeatResult{seat("a"), seat("b"), seat("c")}},
			{Table: 2, Hands: 4, Seats: []play.SeatResult{seat("a"), seat("c"), seat("b")}},
		},
	}
	res.Seats[1].Fault = "over its fuel"
	res.Seats[0].Health = &health.Health{Decisions: 9, Errors: 2}
	seats, defenders, tables := seatsAndTables(res)
	if len(seats) != 3 || seats[0].Fingerprint != "a" || seats[1].Fault != "over its fuel" || seats[2].BB100 != 2.5 || seats[2].Label != "bot c" {
		t.Fatalf("seats %+v", seats)
	}
	if seats[0].Health != res.Seats[0].Health || seats[1].Health != nil {
		t.Errorf("health %+v and %+v", seats[0].Health, seats[1].Health)
	}
	if !reflect.DeepEqual(defenders, []string{"b", "c"}) {
		t.Fatalf("defenders %v", defenders)
	}
	want := []report.Table{{Table: 1, Hands: 6, Bots: []string{"a", "b", "c"}}, {Table: 2, Hands: 4, Bots: []string{"a", "c", "b"}}}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("tables %+v", tables)
	}
}

// Play's errors: Ctrl-C while the bots compiled 130, a local file 4, a
// bot that can't be seated 1, anything else botpoker's own mistake, 2,
// saying so. (A Starter Bot that can't be seated, 3, is
// TestStarterSeatErrors.)
func TestPlayExit(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"local":    {fmt.Errorf("x: %w", play.ErrLocal), exitLocal},
		"bot":      {fmt.Errorf("x: %w", play.ErrBot), exitBot},
		"internal": {errors.New("play: no tables"), exitUsage},
	} {
		code, err := playExit(c.err)
		if code != c.want || !errors.Is(err, c.err) || (c.want == exitUsage) != strings.Contains(err.Error(), "internal botpoker error") {
			t.Errorf("%s: %d %v", name, code, err)
		}
	}
	if code, err := playExit(fmt.Errorf("x: %w", context.Canceled)); code != exitInterrupted || err.Error() != "stopped by Ctrl-C" {
		t.Errorf("cancelled: %d %v", code, err)
	}
}

// report.Finish's errors: results that fail its check are botpoker's own
// mistake, 2, saying so; results.json not written, 4.
func TestFinishExit(t *testing.T) {
	invalid := (&report.Results{Kind: "none"}).Check()
	if code, err := finishExit(invalid); code != exitUsage || !errors.Is(err, report.ErrInvalid) ||
		!strings.Contains(err.Error(), "internal botpoker error") {
		t.Errorf("a failed check: %d %v", code, err)
	}
	write := &fs.PathError{Op: "write", Path: "results.json", Err: fs.ErrPermission}
	if code, err := finishExit(write); code != exitLocal || err != write {
		t.Errorf("a failed write: %d %v", code, err)
	}
}

// The client's errors: a file this computer could not write (a failed
// rename included) 4, the server 3.
func TestFetchExit(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"unreachable": {fmt.Errorf("x: %w", client.ErrUnreachable), exitNetwork},
		"refused":     {errors.New("server said 500"), exitNetwork},
		"write":       {&fs.PathError{Op: "write", Path: "x", Err: fs.ErrPermission}, exitLocal},
		"rename":      {&os.LinkError{Op: "rename", Old: "a", New: "b", Err: fs.ErrPermission}, exitLocal},
	} {
		if got, _ := fetchExit(context.Background(), c.err, c.err); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	// Ctrl-C: the client reports the dropped request as unreachable.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, shown := fetchExit(ctx, fmt.Errorf("x: %w", client.ErrUnreachable), errors.New("start the server")); got != exitInterrupted || shown.Error() != "stopped by Ctrl-C" {
		t.Errorf("cancelled: %d, %v", got, shown)
	}
}

// A played run: the challenger's fault 1, another's 3, an interrupt 130.
func TestRunExit(t *testing.T) {
	seats := func(fault int) []play.SeatResult {
		s := make([]play.SeatResult, 6)
		if fault >= 0 {
			s[fault].Fault = "trap"
		}
		return s
	}
	for _, c := range []struct {
		res  play.Result
		want int
	}{
		{play.Result{Seats: seats(-1)}, exitOK},
		{play.Result{Seats: seats(0), Stopped: "fault"}, exitBot},
		{play.Result{Seats: seats(3), Stopped: "fault"}, exitNetwork},
		{play.Result{Seats: seats(-1), Stopped: "cancelled"}, exitInterrupted},
	} {
		if got := runExit(c.res); got != c.want {
			t.Errorf("%+v: %d, want %d", c.res.Stopped, got, c.want)
		}
	}
}

// A bot whose module file can't be read is this computer's failure, 4,
// whichever seat it is in: ErrLocal comes before the seat.
func TestPlayExitSeatErrorLocal(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	for _, i := range []int{0, 3} {
		seats := make([]play.Seat, 6)
		for k := range seats {
			seats[k] = play.Seat{Label: fmt.Sprintf("b%d", k), Fingerprint: strings.Repeat(fmt.Sprint(k), 64), WasmPath: wasm}
		}
		seats[i].WasmPath = t.TempDir() + "/none.wasm"
		_, err := playRun(t.Context(), state.RunDir{DB: t.TempDir() + "/s.sqlite"}, [][]play.Seat{seats}, play.Options{Hands: 6})
		var se *play.SeatError
		if !errors.As(err, &se) || se.Challenger != (i == 0) {
			t.Fatalf("seat %d: %v", i+1, err)
		}
		if code, _ := playExit(err); code != exitLocal {
			t.Errorf("seat %d: %d, want %d", i+1, code, exitLocal)
		}
	}
}

// What the process of a coach's own bot wrote as it crashed is shown.
func TestNotedShowsWhatTheProcessWrote(t *testing.T) {
	err := noted(&play.StartError{Fault: &arena.Fault{Kind: arena.FaultCrash, Detail: "why"}, Local: "one\ntwo"})
	if !strings.Contains(err.Error(), "why (one two)") {
		t.Error(err)
	}
}

// Only a timeout says nothing about a bot's memory: league then doesn't
// put its stop down to the memory it may use.
func TestTimedOut(t *testing.T) {
	for _, k := range []arena.FaultKind{arena.FaultDeadline, arena.FaultMemory, arena.FaultStart, arena.FaultCrash} {
		err := fmt.Errorf("%w: %w", play.ErrBot, &play.StartError{Fault: &arena.Fault{Kind: k}})
		if timedOut(err) != (k == arena.FaultDeadline) {
			t.Errorf("%s: %t", k, timedOut(err))
		}
	}
	if timedOut(errors.New("its memory minimum is too high")) {
		t.Error("an error that is no stop")
	}
}

// A bot that did not start is the coach's (1) or an opponent's (3), and
// the error says whose. One stopped by the clock, or by botpoker's own
// failure, is not put down to the bot alone.
func TestPlayExitSaysWhoseBotDidNotStart(t *testing.T) {
	for _, c := range []struct {
		kind       arena.FaultKind
		challenger bool
		code       int
		want, not  string
	}{
		{arena.FaultStart, true, exitBot, "your bot would not load", "busy"},
		{arena.FaultDeadline, true, exitBot, "a busy or sleeping computer can cause this too. Try again before you change your bot.", "Your bot is not the problem"},
		{arena.FaultHost, true, exitBot, "a failure in botpoker, not in the bot", "busy"},
		{arena.FaultStart, false, exitNetwork, "Your bot is not the problem", "your bot would not load"},
		{arena.FaultDeadline, false, exitNetwork, "a busy or sleeping computer can cause this too. Try again.", "change your bot"},
		{arena.FaultCrash, false, exitNetwork, "Please report it", "your bot would not load"},
	} {
		err := &play.SeatError{Table: 1, Seat: play.Seat{Label: "b"}, Challenger: c.challenger,
			Err: fmt.Errorf("%w: %w", play.ErrBot, &play.StartError{Fault: &arena.Fault{Kind: c.kind, Detail: "why"}})}
		code, shown := playExit(err)
		if code != c.code || !strings.Contains(shown.Error(), c.want) || strings.Contains(shown.Error(), c.not) || !strings.Contains(shown.Error(), "why") {
			t.Errorf("%s, challenger %v: %d %v", c.kind, c.challenger, code, shown)
		}
	}
}
