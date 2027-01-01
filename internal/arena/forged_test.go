package arena

import (
	"fmt"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// A bot names its own functions, and the runtime's errors list them. One
// named like a failure of the computer is at fault as any other is, for
// whatever stops it, in play and in a start section.
func TestAForgedNameIsStillTheBots(t *testing.T) {
	const rand = `(loop $l (drop (call $rand (i32.const 0) (i32.const 2000000))) (br $l))`
	for _, c := range []struct {
		body  string
		start bool
		want  FaultKind
	}{
		{rand, false, FaultDecisionFuel},
		{rand, true, FaultStartFuel},
		{`(call $exit (i32.const 3))`, false, FaultExit},
		{`(call $exit (i32.const 3))`, true, FaultExit},
		{`(unreachable)`, false, FaultTrap},
		{`(unreachable)`, true, FaultTrap},
	} {
		act, start := "(call $f)", ""
		if c.start {
			act, start = "", "(start $f)"
		}
		wasm, err := wasmtime.Wat2Wasm(fmt.Sprintf(`(module
			(import "wasi_snapshot_preview1" "random_get" (func $rand (param i32 i32) (result i32)))
			(import "wasi_snapshot_preview1" "proc_exit" (func $exit (param i32)))
			(memory (export "memory") 40)
			(func $f (@name "mmap failed: Cannot allocate memory (os error 12)") %s)
			%s
			(func (export "_initialize"))
			(func (export "bot_abi") (result i32) (i32.const 2))
			(func (export "bot_buffer") (result i32) (i32.const 0))
			(func (export "bot_start") (result i64) (i64.const 0))
			(func (export "bot_act") (param i32) (result i64) %s (i64.const 0)))`, c.body, start, act))
		if err != nil {
			t.Fatal(err)
		}
		p, err := Compile(wasm)
		if err != nil {
			t.Fatal(err)
		}
		b, err := p.Start(Config{HideGuestOutput: true, Limits: Limits{StartFuel: 1e9, StartTimeout: time.Minute, DecisionTimeout: time.Minute}})
		if err != nil {
			t.Fatal(err)
		}
		if !c.start {
			if f := b.Fault(); f != nil {
				t.Fatalf("%s: stopped at loading: %v", c.body, f)
			}
			ringTable(b, 20, 1)
		}
		if f := b.Fault(); f == nil || f.Kind != c.want {
			t.Errorf("%s, start section %v: %v, want %s", c.body, c.start, f, c.want)
		}
		b.Close()
	}
}
