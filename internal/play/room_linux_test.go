package play

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

const mib = 1 << 20

// allowed is seats, each bot given n MiB.
func allowed(seats []Seat, n uint64) []Seat {
	for i := range seats {
		seats[i].Memory = n * mib
	}
	return seats
}

func free(n *atomic.Uint64) func() (room.Memory, error) {
	return func() (room.Memory, error) { return room.Memory{Free: n.Load(), Total: 4096 * mib}, nil }
}

// With the memory for one table, one plays at a time, and all are played. A
// table given up as it loads, or played to its end, makes room for the next.
func TestTablesWaitForMemory(t *testing.T) {
	t.Parallel()
	var n atomic.Uint64
	n.Store(500 * mib) // one bot's process and 7 x 32 MiB, and less than a second table wants
	var specs []Spec
	for i := range 3 {
		specs = append(specs, Spec{Seed: uint64(20 + i), Hands: 40, Seats: allowed(perches(t, ""), 32)})
	}
	spoilt := allowed(perches(t, ""), 32)
	spoilt[2].WasmPath = filepath.Join(t.TempDir(), "none.wasm")
	specs = append([]Spec{{Seed: 5, Hands: 40, Seats: spoilt}}, specs...)
	// The first table played keeps its room until the next has asked for some,
	// which may be long after it has played: the third time memory is read.
	reads, asked := 0, make(chan struct{})
	memory := func() (room.Memory, error) {
		if reads++; reads == 3 {
			close(asked)
		}
		return free(&n)()
	}
	var log bytes.Buffer
	var done doneTables
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), specs, TablesOptions{Log: &log, Memory: memory}, func(tr TableResult) { <-asked; done.add(tr) }, nil)
	if err != nil || len(done.got) != 3 || r.Tables[0].Why == "" || r.Stopped != "" || r.NoRoom != nil {
		t.Errorf("%d done, stopped %q, %v, %v", len(done.got), r.Stopped, r.NoRoom, err)
	}
	if s := log.String(); !strings.Contains(s, "Playing 1 at a time for now") || strings.Contains(s, "Playing 2") {
		t.Errorf("the log:\n%s", s)
	}
}

// If there is no longer the memory for even one table, the run stops, and
// what was played stands.
func TestNoMemoryForTheNextTable(t *testing.T) {
	testtier.Push(t) // as TestTablesWaitForAnotherRun, but for tables side by side: it waits 4 s
	t.Parallel()
	var n atomic.Uint64
	n.Store(500 * mib)
	var specs []Spec
	for i := range 3 {
		specs = append(specs, Spec{Seed: uint64(20 + i), Hands: 40, Seats: allowed(perches(t, ""), 32)})
	}
	var done doneTables
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), specs, TablesOptions{Memory: free(&n)}, func(tr TableResult) {
		n.Store(100 * mib)
		done.add(tr)
	}, nil)
	if err != nil || len(done.got) != 1 || r.Hands != 40 || r.Stopped != "memory" || r.NoRoom == nil || r.NoRoom.Free != 100*mib {
		t.Errorf("%d done, %d hands, stopped %q, %v, %v", len(done.got), r.Hands, r.Stopped, r.NoRoom, err)
	}
	for _, s := range r.Seats {
		if s.Fault != "" {
			t.Errorf("%s is at fault: %s", s.Label, s.Fault)
		}
	}
}

// writes is start for a bot that takes n MiB as it loads and writes to
// them all.
func writes(n int) string {
	return fmt.Sprintf(`(drop (memory.grow (i32.const %d))) (memory.fill (i32.const 131072) (i32.const 1) (i32.const %d))`, n*16, n*mib)
}

// What the bots of a table under way use already is not kept for them
// again: a second table starts beside one whose bots have taken theirs.
func TestMemoryInUseIsNotKeptTwice(t *testing.T) {
	t.Parallel()
	path := bot(t, writes(100), "")
	seats := allowed(perches(t, ""), 104)
	for i := range seats {
		seats[i].WasmPath = path
	}
	var n atomic.Uint64
	n.Store(1600 * mib) // 1376 are wanted for the second table; 1976 if the first used nothing
	specs := []Spec{{Seed: 5, Hands: 600, Seats: seats}, {Seed: 6, Hands: 30, Seats: seats}}
	var log bytes.Buffer
	var done doneTables
	if _, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), specs, TablesOptions{Log: &log, Memory: free(&n)}, done.add, nil); err != nil {
		t.Fatal(err)
	}
	if len(done.got) != 2 || strings.Contains(log.String(), "short of memory") {
		t.Errorf("%d done; the log:\n%s", len(done.got), log.String())
	}
}

// A bot plays with the memory it is given: one that wants more stops there,
// as at its limit, and at the check too. A bot that is Unavailable is
// counted for nothing.
func TestABotIsGivenItsMemory(t *testing.T) {
	t.Parallel()
	const grow = `(if (i32.eq (memory.grow (i32.const 480)) (i32.const -1)) (then unreachable))` // 30 MiB
	for _, c := range []struct {
		memory uint64
		kind   arena.FaultKind
	}{{64, ""}, {40, arena.FaultMemory}} {
		seats := allowed(perches(t, ""), 32)
		seats[1] = Seat{Label: "b", Fingerprint: fp("b"), WasmPath: bot(t, writes(30), grow), Memory: c.memory * mib}
		seats[2] = Seat{Label: "c", Fingerprint: fp("c"), Unavailable: "gone"}
		var n atomic.Uint64
		n.Store((c.memory + 4*32 + c.memory + 2*48 + 16 + 48) * mib)
		var done doneTables
		r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 60, Seats: seats}}, TablesOptions{Memory: free(&n)}, done.add, nil)
		if err != nil || len(done.got) != 1 {
			t.Fatalf("%d MiB: %+v, %v", c.memory, r, err)
		}
		if k := done.got[1].Seats[1].FaultKind; k != string(c.kind) {
			t.Errorf("%d MiB: it stopped by %q, %s", c.memory, k, done.got[1].Seats[1].Fault)
		}
		if err := Check(t.Context(), Seat{Label: "b", WasmPath: bot(t, writes(50)+`(if (i32.lt_u (memory.size) (i32.const 700)) (then unreachable))`, ""), Memory: c.memory * mib}); (err == nil) != (c.memory == 64) {
			t.Errorf("%d MiB, checked: %v", c.memory, err)
		}
	}
}

// The Gate is told how much compiled code each bot has.
func TestAsksForTheCode(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")[:2]
	seats[1].WasmPath = filepath.Join(t.TempDir(), "none.wasm")
	seats[1].Fingerprint += "x"
	r := &run{}
	asked, _ := r.asks(t.Context(), &table{seats: seats, order: []int{0, 1}})
	m, err := r.module(t.Context(), seats[0])
	if err != nil {
		t.Fatal(err)
	}
	_, code, _, err := m.Parts()
	if err != nil || len(asked) != 2 || asked[0].Code != uint64(len(code)) || len(code) < 1<<20 || asked[1].Code != 0 {
		t.Errorf("%+v, want %d bytes of code, %v", asked, len(code), err)
	}
}
