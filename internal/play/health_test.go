package play

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/health"
)

// ownFirst is a table of Perch whose first seat is the coach's own bot: the
// arena guest of that name, or a Perch if there is none.
func ownFirst(t *testing.T, guest string) []Seat {
	if guest != "" {
		return perches(t, "../arena/testdata/guests/"+guest)
	}
	seats := perches(t, "")
	seats[0].Own = true
	return seats
}

// The coach's bot's failed decisions and stops are counted over every
// table, with their first reason; a pool bot has no Health.
func TestHealth(t *testing.T) {
	t.Parallel()
	spec := func(seed uint64, own string) Spec { return Spec{Seed: seed, Hands: 40, Seats: ownFirst(t, own)} }
	run := func(own string) Result {
		t.Helper()
		r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), []Spec{spec(3, own), spec(4, own)}, TablesOptions{}, nil, nil)
		if err != nil || r.Hands != 80 {
			t.Fatalf("%v, %d hands", err, r.Hands)
		}
		for _, s := range r.Seats[1:] {
			if s.Health != nil {
				t.Errorf("a pool bot's health %+v", s.Health)
			}
		}
		return r
	}
	h := run("illegal").Seats[0].Health
	if h == nil || h.Illegal == 0 || h.Illegal != h.Decisions || h.Errors != 0 || h.FailedShare != 1 || h.FirstFailed.Table != 1 || h.FirstFailed.Reason == "" || h.Stops != nil {
		t.Errorf("illegal moves: %+v", h)
	}
	h = run("exit").Seats[0].Health
	if h == nil || h.Errors+h.Illegal != 0 || h.FirstFailed != nil || len(h.Stops) != 2 || h.Stops[0].Table != 1 || h.Stops[1].Table != 2 || h.Stops[0].Kind != string(arena.FaultExit) {
		t.Errorf("stops: %+v", h)
	}
	h = run("").Seats[0].Health
	if h == nil || h.Decisions == 0 || h.Errors+h.Illegal != 0 || h.Stops != nil {
		t.Errorf("no trouble: %+v", h)
	}
}

// With the seats shuffled the challenger's chair is not 0: its trouble is
// still its own, and an opponent's is not its.
func TestHealthWithShuffledSeats(t *testing.T) {
	t.Parallel()
	const listed = 3
	seed := shuffledSeed(2, listed)
	run := func(own, opponent string) []SeatResult {
		t.Helper()
		seats := ownFirst(t, own)
		if opponent != "" {
			seats[listed] = Seat{Label: opponent, Fingerprint: fp(opponent), WasmPath: wasm(t, "../arena/testdata/guests/"+opponent)}
		}
		r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), [][]Seat{seats, seats}, Options{Hands: 40, Seed: seed, ShuffleSeats: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range r.Seats[1:] {
			if s.Health != nil {
				t.Errorf("a pool bot's health %+v", s.Health)
			}
		}
		return r.Seats
	}
	if s := run("exit", ""); s[0].Fault == "" || s[0].Health == nil || len(s[0].Health.Stops) == 0 || s[0].Health.Stops[0].Kind != string(arena.FaultExit) {
		t.Errorf("your bot stopped: %+v, %+v", s[0], s[0].Health)
	}
	if h := run("illegal", "")[0].Health; h == nil || h.Decisions == 0 || h.Illegal != h.Decisions || h.Stops != nil {
		t.Errorf("your bot's illegal moves: %+v", h)
	}
	for _, bad := range []string{"exit", "illegal"} {
		s := run("", bad)
		if h := s[0].Health; h == nil || h.Decisions == 0 || h.Errors+h.Illegal+len(h.Stops) != 0 || s[0].Fault != "" || (s[listed].Fault != "") != (bad == "exit") {
			t.Errorf("an opponent's %s: %+v, your bot's health %+v", bad, s[listed], h)
		}
	}
}

// An opponent's stop is never the coach's bot's, whose chair ends with it.
func TestHealthWhenAnOpponentStops(t *testing.T) {
	t.Parallel()
	seats := perches(t, "../arena/testdata/guests/steady")
	seats[3] = Seat{Label: "exits", Fingerprint: fp("exits"), WasmPath: wasm(t, "../arena/testdata/guests/exit")}
	r, err := playAt(t, filepath.Join(t.TempDir(), "h.sqlite"), context.Background(), one(seats), Options{Hands: 100, Seed: 3}, nil)
	if err != nil || r.Stopped != "fault" || r.Seats[3].Fault == "" {
		t.Fatalf("%v %+v", err, r)
	}
	if h := r.Seats[0].Health; h == nil || h.Errors+h.Illegal+len(h.Stops) != 0 {
		t.Errorf("%+v", h)
	}
}

// health names the kinds it treats apart by itself: they are arena's and
// play's.
func TestHealthKnowsTheKinds(t *testing.T) {
	for _, k := range []arena.FaultKind{arena.FaultDeadline, arena.FaultHost, arena.FaultCrash} {
		if health.Note(string(k)) == "" {
			t.Errorf("no note for %q", k)
		}
	}
	var h health.Health
	h.Stop(1, string(FaultNotLoaded), "x")
	if got := h.Text("Your bot", 1, ""); got[:len("Your bot could not be loaded")] != "Your bot could not be loaded" {
		t.Error(got)
	}
}
