package botcheck

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// A bot built the way the SDK says (wasmbot.Register, -buildmode=c-shared)
// passes; a module that is valid wasm but not a bot, bytes that are not wasm, and a module the host would refuse at
// load (a version it does not speak, a buffer outside memory, a trap in
// bot_abi) are refused with a one-line reason.
func TestCheck(t *testing.T) {
	wasm, err := arena.Build("../../sdk/example", testtier.GuestBuildFlags...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), wasm); err != nil {
		t.Errorf("the SDK example: %v", err)
	}
	for _, c := range []struct {
		name   string
		wasm   []byte
		reason string
	}{
		{"the empty module", []byte("\x00asm\x01\x00\x00\x00"), "the module does not export "}, // valid, no ABI
		{"nothing", nil, "not a valid WebAssembly module: "},
		{"MZ", []byte("MZ"), "not a valid WebAssembly module: "},
		{"bad section", []byte("\x00asm\x01\x00\x00\x00\x01\xff"), "not a valid WebAssembly module: "},
		{"version 1", guest(t, "(i32.const 1)", 0), "ABI version 1; this host speaks "},
		{"version 3", guest(t, "(i32.const 3)", 0), "ABI version 3; this host speaks "},
		{"version 0", guest(t, "(i32.const 0)", 0), "ABI version 0; this host speaks "},
		{"bot_abi traps", guest(t, "unreachable", 0), "wasm trap: "},
		{"buffer outside memory", guest(t, "(i32.const 2)", 0x10001), "the buffer at 0x10001 is not inside memory"},
	} {
		_, err := Check(context.Background(), c.wasm)
		if err == nil || errors.As(err, new(*Failed)) || !strings.HasPrefix(err.Error(), c.reason) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: %T %v, want the module refused: %q...", c.name, err, err, c.reason)
		}
	}
}

// A module checked and then played compiles once: the check's program is
// the one a session gets for the same bytes.
func TestCheckCompilesForTheSession(t *testing.T) {
	wasm, err := arena.Build("../../sdk/example", testtier.GuestBuildFlags...)
	if err != nil {
		t.Fatal(err)
	}
	checked, err := Check(context.Background(), wasm)
	if err != nil {
		t.Fatal(err)
	}
	played, err := session.Compile(context.Background(), wasm)
	if err != nil || played != checked {
		t.Fatalf("the session's program %p, %v; the check's %p", played, err, checked)
	}
}

// Check keeps no module it refuses after compiling it: asking for the
// module again compiles it anew. (One that passes is kept: above.)
func TestCheckKeepsNoModuleItRefuses(t *testing.T) {
	wasm := guest(t, "unreachable", 0)
	before, err := session.Compile(context.Background(), wasm)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), wasm); err == nil {
		t.Fatal("a module whose bot_abi traps passed")
	}
	if after, err := session.Compile(context.Background(), wasm); err != nil || after == before {
		t.Fatalf("the refused module was kept (%v)", err)
	}
}

// A rules bot (a rule file and the SDK's engine, built with the file
// embedded) passes the check. One whose
// rule file has mistakes passes it too but will not start: measuring it
// refuses it, naming every mistake and its line.
func TestRulesBot(t *testing.T) {
	wasm, err := arena.Build("../../starterbots/bass", testtier.GuestBuildFlags...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), wasm); err != nil {
		t.Fatalf("the rules bot: %v", err)
	}
	if wasm, err = arena.Build("../../sdk/rules/testdata/badbook", testtier.GuestBuildFlags...); err != nil {
		t.Fatal(err)
	}
	p, err := Check(context.Background(), wasm)
	if err != nil {
		t.Fatalf("the bad book: %v at the load-time check", err)
	}
	_, _, err = session.Measure(context.Background(), p, "", "")
	var refused *session.Refused
	if !errors.As(err, &refused) {
		t.Fatalf("the bad book: %v; want refused", err)
	}
	want := []string{
		`it would not start: book.yaml:3:22: rule "open": position: "BUTTON" is not a word for it`,
		`book.yaml:4:11: rule "open": row "limp": "limp" is not an action`,
	}
	got := strings.Split(err.Error(), "\n")
	if len(got) != len(want) || !strings.HasPrefix(got[0], want[0]) || !strings.HasPrefix(got[1], want[1]) {
		t.Errorf("the bad book's refusal:\n%v\nwant lines starting\n%s", err, strings.Join(want, "\n"))
	}
}

// guest is a module with every export the ABI asks for, whose bot_abi
// runs abi and whose buffer is at buffer.
func guest(t *testing.T, abi string, buffer int) []byte {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(guestWat(abi, buffer))
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}

// guestWat is guest's module as text.
func guestWat(abi string, buffer int) string {
	return fmt.Sprintf(`(module
		(memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) %s)
		(func (export "bot_buffer") (result i32) (i32.const %d))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (i64.const 0x100000000)))`, abi, buffer)
}

// -data-bytes: a module that starts with more memory than the data leaves
// is refused, saying so (TooLittleMemory); one page less data and it fits.
// None of the module runs: one whose bot_abi traps, or never returns,
// still gets its answer at once. Bytes that are not wasm are botcheck's
// failure, not a refusal.
func TestFitsBeside(t *testing.T) {
	const page = 64 << 10
	for _, c := range []struct {
		abi     string
		data    uint64
		refused bool
	}{
		{"(i32.const 2)", session.SeatMemory() - 59*page, true},
		{"(i32.const 2)", session.SeatMemory() - 60*page, false},
		{"unreachable", session.SeatMemory() - 60*page, false},
		{"(loop (br 0)) (i32.const 2)", session.SeatMemory() - 59*page, true},
	} {
		wasm, err := wasmtime.Wat2Wasm(strings.Replace(guestWat(c.abi, 0), `(memory (export "memory") 2)`, `(memory (export "memory") 60)`, 1))
		if err != nil {
			t.Fatal(err)
		}
		refused, err := FitsBeside(context.Background(), wasm, c.data)
		if err != nil || c.refused != (refused != "") || c.refused && refused != session.TooLittleMemory(c.data, 60*page) {
			t.Errorf("abi %s, %d bytes of data: %q, %v", c.abi, c.data, refused, err)
		}
	}
	if refused, err := FitsBeside(context.Background(), []byte("MZ"), 0); err == nil || refused != "" {
		t.Errorf("not wasm: %q, %v", refused, err)
	}
}

// A module may export bot_state_layout, answering any number: one the
// host does not know, such as 99 from a module built for a later host,
// passes, and the host sends it the latest layout it knows
// (abi.Layout). One exported as another type, or that traps, is refused.
func TestCheckStateLayout(t *testing.T) {
	with := func(export string) []byte {
		t.Helper()
		wat := strings.Replace(guestWat("(i32.const 2)", 0), `(func (export "_initialize"))`, `(func (export "_initialize")) `+export, 1)
		wasm, err := wasmtime.Wat2Wasm(wat)
		if err != nil {
			t.Fatal(err)
		}
		return wasm
	}
	for _, answer := range []string{"99", "0", "-7"} {
		if _, err := Check(context.Background(), with(`(func (export "bot_state_layout") (result i32) (i32.const `+answer+`))`)); err != nil {
			t.Errorf("bot_state_layout answering %s: %v", answer, err)
		}
	}
	for _, c := range []struct{ export, reason string }{
		{`(func (export "bot_state_layout") (result i64) (i64.const 3))`, "the module exports bot_state_layout as () -> (i64), want () -> (i32)"},
		{`(func (export "bot_state_layout") (result i32) unreachable)`, "wasm trap: "},
	} {
		if _, err := Check(context.Background(), with(c.export)); err == nil || !strings.HasPrefix(err.Error(), c.reason) {
			t.Errorf("%s: %v, want %q...", c.export, err, c.reason)
		}
	}
}

// A compile that this computer fails at is a check that failed, not a module
// refused. So is a load that the host fails at.
func TestACheckThatFailsSaysSo(t *testing.T) {
	broken := &fs.PathError{Op: "compile", Path: "this program", Err: errors.New("too many open files")}
	session.CompileWith(func(context.Context, []byte) (*arena.Program, error) { return nil, broken })
	defer session.CompileWith(func(_ context.Context, w []byte) (*arena.Program, error) { return arena.Compile(w) })
	var failed *Failed
	if _, err := Check(t.Context(), []byte("a bot")); !errors.As(err, &failed) || !errors.Is(err, broken) {
		t.Errorf("%T %v", err, err)
	}
	empty := new(arena.Program) // the host panics as it loads it
	if _, f, err := empty.CheckABI(arena.Limits{}, nil); err != nil || f == nil || f.Kind != arena.FaultHost {
		t.Fatalf("the empty program: %v, %v", f, err)
	}
	session.CompileWith(func(context.Context, []byte) (*arena.Program, error) { return empty, nil })
	failed = nil
	if _, err := Check(t.Context(), []byte("a bot")); !errors.As(err, &failed) {
		t.Errorf("the host's failure: %T %v", err, err)
	}
	failed = nil
	session.CompileWith(func(_ context.Context, w []byte) (*arena.Program, error) { return arena.Compile(w) })
	if _, err := Check(t.Context(), []byte("a bot")); err == nil || errors.As(err, &failed) {
		t.Errorf("not a module: %T %v", err, err)
	}
}
