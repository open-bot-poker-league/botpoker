package arena

import (
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// LastError is of the last decision alone, though the Report keeps the first.
func TestLastError(t *testing.T) {
	t.Parallel()
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2) (global $n (mut i32) (i32.const 0))
		(data (i32.const 100000) "odd") (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2)) (func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(if (i32.eq (global.get $n) (i32.const 4)) (then unreachable))
			(if (i32.eq (global.get $n) (i32.const 2)) (then (return (i64.const 0x100000000))))
			(memory.copy (i32.const 0) (i32.const 100000) (i32.const 3)) (i64.const 0x8000000000000003)))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for i, want := range []string{"odd", "", "odd", ""} {
		b.Act(sdk.State{Hand: 1, Seats: make([]sdk.SeatState, 6), Legal: sdk.Legal{Check: true}})
		if got := b.LastError(); got != want {
			t.Errorf("decision %d: %q, want %q", i+1, got, want)
		}
	}
	if b.Fault() == nil || b.Report().FirstError == "" {
		t.Errorf("%+v", b.Report())
	}
}
