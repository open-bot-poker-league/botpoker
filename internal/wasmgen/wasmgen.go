// Package wasmgen builds WebAssembly modules for the tests: some that show
// what a compile can cost, valid and cheap to build, and costly to compile;
// and a bot that costs next to nothing.
package wasmgen

import (
	"encoding/binary"
	"sync"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// Dice is a bot of a few hundred bytes that checks, calls, folds or raises by
// the numbers it is given (State.Rand). A bot built with Go is about 10 MB once
// compiled, and each process that plays it is sent all of that: a test that
// isn't about its bots plays this one.
var Dice = sync.OnceValues(func() ([]byte, error) {
	return wasmtime.Wat2Wasm(`(module
		(import "bot" "rand" (func $rand (param i32 i32) (result i32)))
		(memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (local $r i32)
			(drop (call $rand (i32.const 80000) (i32.const 1)))
			(local.set $r (i32.and (i32.load (i32.const 80000)) (i32.const 15)))
			(if (i32.and (i32.eqz (local.get $r)) (i32.ne (i32.load (i32.const 64)) (i32.const 0))) ;; Legal.MaxTo
				(then (return (i64.or (i64.const 0x300000000) (i64.load32_u (i32.const 60)))))) ;; raise to Legal.MinTo
			(if (i32.load (i32.const 52)) (then (return (i64.const 0x100000000)))) ;; Legal.Check
			(select (i64.const 0x200000000) (i64.const 0) (i32.and (local.get $r) (i32.const 1)))))`) // call or fold
})

func section(id byte, payload []byte) []byte {
	return append(binary.AppendUvarint([]byte{id}, uint64(len(payload))), payload...)
}

// ManyFunctions is a module of n functions () -> (), each a nop: 4 bytes
// of code a function, and about 100 us of CPU and 6 KB of memory each to
// compile.
func ManyFunctions(n int) []byte {
	funcs := binary.AppendUvarint(nil, uint64(n))
	code := binary.AppendUvarint(nil, uint64(n))
	for range n {
		funcs = append(funcs, 0)
		code = append(code, 3, 0, 0x01, 0x0b) // no locals; nop; end
	}
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, section(1, []byte{1, 0x60, 0, 0})...)
	out = append(out, section(3, funcs)...)
	return append(out, section(10, code)...)
}

// SlowToCompile is a module of 261 KB, within every limit on a module's
// shape, that takes many seconds of CPU and most of a GB to compile: one
// function of 255 KB that is call_indirect after call_indirect.
func SlowToCompile() []byte {
	body := []byte{0} // no locals
	for len(body) < 255<<10-8 {
		body = append(body, 0x41, 0x00, 0x11, 0x00, 0x00) // i32.const 0; call_indirect (type 0) (table 0)
	}
	body = append(body, 0x0b)
	code := append(binary.AppendUvarint([]byte{2, 2, 0, 0x0b}, uint64(len(body))), body...)
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, section(1, []byte{1, 0x60, 0, 0})...)
	out = append(out, section(3, []byte{2, 0, 0})...)
	out = append(out, section(4, []byte{1, 0x70, 0, 1})...)             // a table of one funcref
	out = append(out, section(9, []byte{1, 0, 0x41, 0, 0x0b, 1, 0})...) // holding the first function
	return append(out, section(10, code)...)
}
