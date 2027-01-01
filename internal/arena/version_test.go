package arena

import (
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// A module of another ABI version, such as 1 (the retired heads-up
// layout), fails to load with a reason that says what to do.
func TestOtherVersionRefused(t *testing.T) {
	p, err := Compile(watModule(t, 1, 0, checkReply, ""))
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if f := b.Report().Fault; f == nil || f.Kind != FaultABI || f.Decision != 0 || !strings.Contains(f.Detail, "ABI version 1") || !strings.Contains(f.Detail, "rebuild") {
		t.Fatalf("a version 1 module: fault %v", f)
	}
}

// A module with the ABI's old names (it imports obgl.rand and exports
// obgl_*) is refused at compile, with a reason naming the import, and
// without one, naming the exports it lacks.
func TestOldNamesRefused(t *testing.T) {
	exports := `(memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "obgl_abi") (result i32) (i32.const 2))
		(func (export "obgl_buffer") (result i32) (i32.const 0))
		(func (export "obgl_start") (result i64) (i64.const 0))
		(func (export "obgl_act") (param i32) (result i64) (i64.const 0x100000000))`
	for wat, want := range map[string]string{
		`(module (import "obgl" "rand" (func (param i32 i32) (result i32))) ` + exports + `)`: "the module imports obgl.rand; a bot may import only WASI preview 1 (wasi_snapshot_preview1) and bot.rand",
		`(module ` + exports + `)`: "the module does not export bot_abi, bot_act, bot_buffer, bot_start",
	} {
		wasm, err := wasmtime.Wat2Wasm(wat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Compile(wasm); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("old names: %v, want %q", err, want)
		}
	}
}

// At a two-seat table a guest sees Button and Seats as a native bot does:
// the seats guest replies with an error where they disagree with the rest
// of the State.
func TestTwoSeatGuestSeesSeats(t *testing.T) {
	b, err := guest(t, "seats").Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := playTable([]sdk.Bot{b, raiser{}}, 200, 1); err != nil {
		t.Fatal(err)
	}
	if r := b.Report(); r.Fault != nil || r.Decisions == 0 || r.Played != r.Decisions {
		t.Fatalf("%d of %d decisions played, first error %q, fault %v", r.Played, r.Decisions, r.FirstError, r.Fault)
	}
}

// CheckABI stops where Start would for the ABI: a version 1 module is
// refused, a version 2 one passes. It reads no further than the buffer: a
// module whose bot_start traps (a bot that needs data it is not given)
// passes, where Start faults it.
func TestCheckABI(t *testing.T) {
	p, err := Compile(watModule(t, 1, 0, checkReply, ""))
	if err != nil {
		t.Fatal(err)
	}
	if v, f, err := p.CheckABI(Limits{}, nil); err != nil || v != 1 || f == nil || f.Kind != FaultABI {
		t.Fatalf("version 1: version %d, %v, %v", v, f, err)
	}
	p2, err := Compile(watModule(t, abi.Version, 0, checkReply, ""))
	if err != nil {
		t.Fatal(err)
	}
	if v, f, err := p2.CheckABI(Limits{}, nil); err != nil || v != abi.Version || f != nil {
		t.Fatalf("version %d: version %d, %v, %v", abi.Version, v, f, err)
	}
	p, err = Compile(watModuleStart(t, "unreachable"))
	if err != nil {
		t.Fatal(err)
	}
	if _, f, err := p.CheckABI(Limits{}, nil); err != nil || f != nil {
		t.Fatalf("a trap in bot_start, checked: %v, %v", f, err)
	}
	b, err := p.Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if f := b.Report().Fault; f == nil || f.Kind != FaultTrap {
		t.Fatalf("a trap in bot_start, started: fault %v", f)
	}
}

// watModuleStart is a module whose bot_start runs start.
func watModuleStart(t *testing.T, start string) []byte {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module
		(memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) ` + start + `)
		(func (export "bot_act") (param i32) (result i64) (i64.const 0x100000000)))`)
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}
