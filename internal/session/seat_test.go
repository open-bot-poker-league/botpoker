package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// sparseData is a folder holding one file of n bytes (sparse: it takes no
// disk), as a bot's data.
func sparseData(t *testing.T, n int64) arena.Files {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "weights"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(n), f.Close()); err != nil {
		t.Fatal(err)
	}
	data, err := dataFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// grower is a module that, as it starts, grows its memory (2 pages)
// by pages more, and traps if it cannot.
func grower(t *testing.T, pages uint64) *arena.Program {
	return growerActing(t, pages, "(i64.const 0)")
}

// growerActing is grower whose every decision is act.
func growerActing(t *testing.T, pages uint64, act string) *arena.Program {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64)
			(if (i32.eq (memory.grow (i32.const ` + fmt.Sprint(pages) + `)) (i32.const -1)) (then unreachable))
			(i64.const 0))
		(func (export "bot_act") (param i32) (result i64) ` + act + `))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A seat holds a bot's memory and its data together: with 300 MiB of data
// a bot may grow to exactly the seat less that, and not a page more, at
// any reservation that asks for more; with data that fills the seat it is
// not seated at all.
func TestASeatHoldsMemoryAndDataTogether(t *testing.T) {
	t.Parallel()
	const page = 64 << 10
	data := sparseData(t, 300<<20)
	most := MemoryFor(300 << 20)
	if most != SeatMemory()-300<<20 || most%page != 0 {
		t.Fatalf("MemoryFor(300 MiB) = %d", most)
	}
	for _, c := range []struct {
		pages  uint64
		memory uint64 // the reservation asked for (0: all the seat holds)
		fits   bool
	}{
		{most/page - 2, 0, true},
		{most/page - 1, 0, false},
		{most/page - 2, SeatMemory(), true}, // a reservation of the whole seat is held to what the data leaves
		{most/page - 1, SeatMemory(), false},
		{(most-page)/page - 2, most - page, true}, // a smaller reservation stands
		{(most-page)/page - 1, most - page, false},
	} {
		b, err := SeatWithin(grower(t, c.pages), data, c.memory)
		if err != nil {
			t.Fatal(err)
		}
		f := b.Report().Fault
		b.Close()
		if mem := b.Report().MemoryBytes; c.fits != (f == nil) || c.fits && mem != (c.pages+2)*page {
			t.Errorf("%d pages, reservation %d MiB: fault %v, memory %d", c.pages, c.memory>>20, f, mem)
		}
	}
	var big *DataTooLarge
	if _, err := SeatWithin(grower(t, 0), sparseData(t, int64(SeatMemory())), 0); !errors.As(err, &big) || big.Bytes != SeatMemory() {
		t.Errorf("data of a whole seat: %v", err)
	}
	if n, err := DataBytes(data); n != 300<<20 || err != nil {
		t.Errorf("DataBytes: %d, %v", n, err)
	}
}

// What a seat allows a bot given its budget is what limits.MemoryLimit says,
// by which the server checks a returned table.
func TestASeatAllowsTheMemoryLimit(t *testing.T) {
	for _, peak := range []int64{0, 1 << 20, 100 << 20, 900 << 20} {
		for _, data := range []int64{0, 1, 300 << 20, 1<<30 - 1} {
			got, err := allowed(limits.MemoryBudget(peak), uint64(data))
			if want := limits.MemoryLimit(peak, data); err != nil || got != want {
				t.Errorf("a peak of %d beside %d of data: %d, %v; want %d", peak, data, got, err, want)
			}
		}
	}
}

func TestLimitsBotStartsWithoutData(t *testing.T) {
	t.Parallel()
	b, err := SeatWithin(program(t, "limitsbot"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if fault := b.Report().Fault; fault != nil {
		t.Fatalf("limitsbot without data: %v", fault)
	}
}

// The limits bot keeps all its seat leaves it, less the runtime's room,
// and plays as many hands as the check there without running out: beside no data,
// and beside 300 MiB, within 32 MiB of the seat less its data.
func TestTheLimitsBotFillsItsSeat(t *testing.T) {
	// Not parallel: it fills a seat's memory, 300 MiB beside its data.
	testtier.Push(t)
	p := program(t, "limitsbot")
	for _, d := range []int64{0, 300 << 20} {
		var data fs.FS
		if d > 0 {
			data = sparseData(t, d)
		}
		bot, err := SeatWithin(p, data, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Play(Config{Seed: measureSeed, Players: append([]sdk.Bot{bot}, seats(t, "caller", "caller", "caller", "caller", "caller")...), HandCap: MeasureHands})
		r, most := bot.Report(), MemoryFor(uint64(d))
		bot.Close()
		if err != nil || r.Fault != nil || r.Decisions == 0 || r.MemoryBytes > most || r.MemoryBytes < most-32<<20 {
			t.Errorf("%d MiB of data: %d MiB of the %d MiB it may have, fault %v, err %v", d>>20, r.MemoryBytes>>20, most>>20, r.Fault, err)
		}
		t.Logf("%d MiB of data: %d MiB of the %d MiB", d>>20, r.MemoryBytes>>20, most>>20)
	}
}

// Why a bot that stopped near its memory limit saying it ran out is
// refused names its data and the memory that leaves it, never "0 MiB" of
// data it has.
func TestOutOfMemorySaysWhatATableGives(t *testing.T) {
	t.Parallel()
	const said = "it stopped near its memory limit in the check, saying it ran out of memory: "
	for data, want := range map[uint64]string{
		0:                      said + "it has the 1024 MiB a table gives a bot's memory and data together",
		300 << 20:              said + "its 300 MiB of data leave it 724 MiB of memory, of the 1024 MiB a table gives a bot's memory and data together",
		1000:                   said + "its 1 MiB of data leave it 1023 MiB of memory, of the 1024 MiB a table gives a bot's memory and data together",
		SeatMemory() - 100<<10: said + "its 1024 MiB of data leave it 0 MiB of memory, of the 1024 MiB a table gives a bot's memory and data together",
	} {
		if got := OutOfMemory(data); got != want {
			t.Errorf("OutOfMemory(%d) = %q", data, got)
		}
	}
}

// A module that starts with more memory than its data leaves it could
// start at no table: the check refuses it, saying so, before it is
// seated; one page less data and it is measured.
func TestAModuleThatStartsWithMoreThanItsDataLeavesIsRefused(t *testing.T) {
	t.Parallel()
	const page = 64 << 10
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 60) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (i64.const 0x100000000)))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil || p.MemoryMinimum() != 60*page {
		t.Fatalf("%v; minimum %d", err, p.MemoryMinimum())
	}
	for _, c := range []struct {
		data    int64
		refused bool
	}{{int64(SeatMemory() - 59*page), true}, {int64(SeatMemory() - 60*page), false}} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "w"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(filepath.Join(dir, "w"), c.data); err != nil {
			t.Fatal(err)
		}
		_, why, err := Measure(context.Background(), p, "", dir)
		var refused *Refused
		if c.refused != errors.As(err, &refused) || c.refused && refused.Reason != TooLittleMemory(uint64(c.data), 60*page) {
			t.Errorf("%d bytes of data: why %q, err %v", c.data, why, err)
		}
	}
	if got := TooLittleMemory(SeatMemory()-59*page, 60*page); got != "its module starts with 4 MiB of memory, and its 1021 MiB of data "+
		"leave it 3 MiB, of the 1024 MiB a table gives a bot's memory and data together: it could start at no table" {
		t.Errorf("TooLittleMemory: %q", got)
	}
}

// A trap near the cap that says nothing is not a refusal: the arena calls
// it a memory fault, but no runtime said it could not grow, so the bot is
// unmeasured, as one that stops. One whose runtime says it ran out
// (membomb, in TestMeasure) is refused.
func TestATrapNearTheCapIsNotARefusal(t *testing.T) {
	t.Parallel()
	const page = 64 << 10
	near := (SeatMemory()-16<<20)/page - 2 // 16 MiB under the seat: inside the arena's slack
	m, why, err := Measure(context.Background(), growerActing(t, near, "unreachable"), "", "")
	if err != nil || m.Peak != 0 || !strings.Contains(why, "stopped in the check (memory:") {
		t.Errorf("a trap near the cap: %+v, why %q, err %v; want unmeasured", m, why, err)
	}
}
