package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// needy is a bot that takes 900 MiB at its fifth decision. Under the limit below
// one copy's fit, with room for the check's own process however many threads it
// has, and a second copy's never do. It writes nothing into them, so they cost no
// real memory. If it is refused them it writes line, and stops, or answers with
// the line as an error.
func needy(t *testing.T, line string, stops bool) string {
	t.Helper()
	then := "(call $say) unreachable"
	if !stops {
		then = "(memory.copy (i32.const 0) (i32.const 100000) (i32.const 13)) (return (i64.const 0x800000000000000d))"
	}
	wasm, err := wasmtime.Wat2Wasm(`(module
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(memory (export "memory") 2) (global $n (mut i32) (i32.const 0))
		(data (i32.const 99000) "\a0\86\01\00\40\00\00\00") (data (i32.const 100000) "` + line + `\0a")
		(func $say (drop (call $write (i32.const 2) (i32.const 99000) (i32.const 1) (i32.const 99008))))
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(if (i32.eq (global.get $n) (i32.const 5)) (then
				(if (i32.eq (memory.grow (i32.const 14400)) (i32.const -1)) (then ` + then + `))))
			(i64.shl (i64.extend_i32_u (i32.load (i32.const 52))) (i64.const 32))))`)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "needy.wasm")
	if err := os.WriteFile(path, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A computer that refuses a bot the memory for its check doesn't blame it and
// uploads nothing, --anyway or not. A bot that stops without a word may have
// stopped for another reason: that is a warning. With memory each is published.
func TestPublishWithTooLittleMemory(t *testing.T) {
	testtier.Push(t)
	if testtier.Apart(t) { // it limits the memory of the processes it starts
		return
	}
	p, _, env := setup(t)
	said, errs, silent := needy(t, "fatal error: out of memory", true), needy(t, "MemoryError: ", false), needy(t, "", true)
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &was); err != nil {
		t.Fatal(err)
	}
	limit := func(n uint64) {
		if err := syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: n, Max: was.Max}); err != nil {
			t.Fatal(err)
		}
	}
	defer limit(was.Cur)

	limit(1700 << 20)
	for name, path := range map[string]string{"said": said, "errs": errs} {
		for _, anyway := range [][]string{nil, {"--anyway"}} {
			code, _, errw := env.botpoker(append([]string{"publish", path, "--name", "Needy", "--version", "1.0.0"}, anyway...)...)
			if code != exitLocal || p.posts != 0 || strings.Contains(errw, "warning: ") {
				t.Errorf("%s %v: %d, %d uploads\n%s", name, anyway, code, p.posts, errw)
			}
			for _, want := range []string{"isn't blamed", "six copies", "Nothing was uploaded. Close other programs and publish again, or publish from a computer with more memory"} {
				if !strings.Contains(errw, want) {
					t.Errorf("%s %v: no %q in\n%s", name, anyway, want, errw)
				}
			}
		}
	}
	code, _, errw := env.botpoker("publish", silent, "--name", "Silent", "--version", "1.0.0")
	if code != exitBot || p.posts != 0 || !strings.Contains(errw, "warning: it stopped in the check (trap: ") ||
		!strings.Contains(errw, "This computer was short of memory too, which may be why. Close other programs and publish again before you use --anyway") {
		t.Errorf("silent: %d, %d uploads\n%s", code, p.posts, errw)
	}
	code, _, errw = env.botpoker("publish", silent, "--name", "Silent", "--version", "1.0.0", "--anyway")
	print, err := fingerprint.Dir(silent, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := p.bots[print.Hex]; code != exitOK || !ok || b.MemoryPeak != 0 {
		t.Errorf("silent --anyway: %d, a peak of %d\n%s", code, b.MemoryPeak, errw)
	}
	limit(was.Cur)
	for name, path := range map[string]string{"Said": said, "Errs": errs} {
		if code, _, errw := env.botpoker("publish", path, "--name", name, "--version", "1.0.0"); code != exitOK {
			t.Errorf("%s, with memory: %d\n%s", name, code, errw)
		}
	}
}
