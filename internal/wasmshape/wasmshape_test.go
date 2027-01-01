package wasmshape_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/wasmshape"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// leb is n as an unsigned LEB128.
func leb(n int) []byte {
	var b []byte
	for {
		c := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

func section(id byte, payload []byte) []byte {
	return append(append([]byte{id}, leb(len(payload))...), payload...)
}

// module is a valid module of functions () -> (), one a size, each that
// many bytes: no locals, nops, end.
func module(sizes ...int) []byte {
	types := section(1, []byte{1, 0x60, 0, 0})
	funcs := leb(len(sizes))
	code := leb(len(sizes))
	for _, n := range sizes {
		funcs = append(funcs, 0)
		body := append([]byte{0}, bytes.Repeat([]byte{0x01}, n-2)...)
		body = append(body, 0x0b)
		code = append(append(code, leb(n)...), body...)
	}
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, types...)
	out = append(out, section(3, funcs)...)
	out = append(out, section(0, append([]byte{4}, "note"...))...) // a custom section between
	return append(out, section(10, code)...)
}

// many is n functions of size bytes each.
func many(n, size int) []int {
	s := make([]int, n)
	for i := range s {
		s[i] = size
	}
	return s
}

// streamed checks wasm written a few bytes at a time, as the server
// reads an upload.
func streamed(wasm []byte, step int) error {
	var c wasmshape.Checker
	for i := 0; i < len(wasm); i += step {
		if _, err := c.Write(wasm[i:min(i+step, len(wasm))]); err != nil {
			break
		}
	}
	return c.Close()
}

// withGlobals is a valid module of n i64 globals.
func withGlobals(n int) []byte {
	b := append(leb(n), bytes.Repeat([]byte{0x7e, 1, 0x42, 0, 0x0b}, n)...)
	return append([]byte("\x00asm\x01\x00\x00\x00"), section(6, b)...)
}

// withElements is a valid module whose element section is of this size, in
// passive segments of up to 100 null references, 3 bytes each, and one of
// functions, a byte each.
func withElements(size int) []byte {
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, section(1, []byte{1, 0x60, 0, 0})...)
	out = append(out, section(3, []byte{1, 0})...)
	nulls := append([]byte{5, 0x70, 100}, bytes.Repeat([]byte{0xd0, 0x70, 0x0b}, 100)...)
	n := (size - 500) / len(nulls)
	b := append(leb(n+1), bytes.Repeat(nulls, n)...)
	rest := size - len(b) - 4 // its flags, its kind and its two-byte count
	b = append(append(append(b, 1, 0), leb(rest)...), make([]byte, rest)...)
	out = append(out, section(9, b)...)
	return append(out, section(10, []byte{1, 2, 0, 0x0b})...)
}

// withImports is a valid module of n imported functions.
func withImports(n int) []byte {
	b := append(leb(n), bytes.Repeat([]byte{1, 'a', 1, 'b', 0, 0}, n)...)
	out := append([]byte("\x00asm\x01\x00\x00\x00"), section(1, []byte{1, 0x60, 0, 0})...)
	return append(out, section(2, b)...)
}

// The imports count, the globals, and the bytes of the element section, whole
// or streamed.
func TestGlobalsAndElements(t *testing.T) {
	imported := []byte("\x00asm\x01\x00\x00\x00\x02\x08\x01\x01a\x01b\x03\x7e\x00") // one global, the host's
	for _, c := range []struct {
		name string
		wasm []byte
		over string
	}{
		{"globals at the cap", withGlobals(limits.Globals), ""},
		{"a global over", withGlobals(limits.Globals + 1), "the module has 10001 global variables, over the limit of 10000"},
		{"no globals", withGlobals(0), ""},
		{"imports at the cap", withImports(limits.Imports), ""},
		{"an import over", withImports(limits.Imports + 1), "the module has 1001 imports, over the limit of 1000"},
		{"an imported global", imported, ""}, // package arena refuses it: a bot imports functions only
		{"elements at the cap", withElements(limits.ElementBytes), ""},
		{"a byte over", withElements(limits.ElementBytes + 1), "the module has 262145 bytes of element segments, which fill its function table, over the limit of 262144"},
	} {
		if err := wasmtime.ModuleValidate(wasmtime.NewEngine(), c.wasm); err != nil {
			t.Errorf("%s: not a valid module: %v", c.name, err)
		}
		for _, step := range []int{len(c.wasm), 1, 4093} {
			err := streamed(c.wasm, step)
			var o *wasmshape.OverLimit
			if c.over == "" && err != nil || c.over != "" && (!errors.As(err, &o) || !strings.Contains(err.Error(), c.over)) {
				t.Errorf("%s (step %d): %v, want %q", c.name, step, err, c.over)
			}
		}
	}
	for name, wasm := range map[string]string{
		"a count cut short":         "\x00asm\x01\x00\x00\x00\x06\x01\x80",
		"an import count cut short": "\x00asm\x01\x00\x00\x00\x02\x01\x80",
		"a count too long":          "\x00asm\x01\x00\x00\x00\x06\x06\x80\x80\x80\x80\x80\x01",
		"it ends in a count":        "\x00asm\x01\x00\x00\x00\x06\x02\x80",
	} {
		for _, step := range []int{len(wasm), 1} {
			if err := streamed([]byte(wasm), step); !errors.Is(err, wasmshape.ErrMalformed) {
				t.Errorf("%s (step %d): %v", name, step, err)
			}
		}
	}
	if err := streamed([]byte("\x00asm\x01\x00\x00\x00\x06\x01\x80\x00\x00"), 1); !errors.Is(err, wasmshape.ErrMalformed) {
		t.Errorf("a count that runs past its section: %v", err)
	}
}

// Every cap admits a module at it and refuses one past it, naming the
// cap, the module's number and where the limits are written; the same
// whether the module is checked whole or streamed a byte at a time.
func TestTheCaps(t *testing.T) {
	big := int(limits.CodeBytes / limits.FunctionBytes)
	// The code section is the function count, then each function's size
	// and bytes: last makes it exactly limits.CodeBytes.
	last := limits.CodeBytes - len(leb(big)) - big*len(leb(limits.FunctionBytes)) - (big-1)*limits.FunctionBytes
	for _, c := range []struct {
		name  string
		sizes []int
		over  string
	}{
		{"functions at the cap", many(limits.Functions, 3), ""},
		{"a function over", many(limits.Functions+1, 3), "the module has 50001 functions, over the limit of 50000"},
		{"a function at the cap", []int{limits.FunctionBytes}, ""},
		{"a byte over", []int{limits.FunctionBytes + 1}, "the module has a function of 262145 bytes, over the limit of 262144 bytes in one function"},
		// the code section holds its function count and each size too
		{"code at the cap", append(many(big-1, limits.FunctionBytes), last), ""},
		{"code a byte over", append(many(big-1, limits.FunctionBytes), last+1), "the module has 16777217 bytes of code, over the limit of 16777216"},
	} {
		wasm := module(c.sizes...)
		for _, step := range []int{len(wasm), 1, 4093} {
			err := streamed(wasm, step)
			var o *wasmshape.OverLimit
			switch {
			case c.over == "" && err != nil:
				t.Errorf("%s (step %d): %v", c.name, step, err)
			case c.over != "" && (!errors.As(err, &o) || !bytes.Contains([]byte(err.Error()), []byte(c.over)) ||
				!bytes.Contains([]byte(err.Error()), []byte("docs/runtime.md"))):
				t.Errorf("%s (step %d): %v, want %q", c.name, step, err, c.over)
			}
		}
	}
}

// withLocals is a valid module of n functions () -> (), each declaring
// per i64 locals and doing nothing.
func withLocals(n, per int) []byte {
	types := section(1, []byte{1, 0x60, 0, 0})
	funcs := leb(n)
	code := leb(n)
	body := append(append([]byte{1}, leb(per)...), 0x7e, 0x0b)
	for range n {
		funcs = append(funcs, 0)
		code = append(append(code, leb(len(body))...), body...)
	}
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, types...)
	out = append(out, section(3, funcs)...)
	return append(out, section(10, code)...)
}

// The locals the functions declare count, all together: at the limit
// passes, one more is refused, whole or streamed. Declaring locals costs
// the compiler with no code to show for it: 50,000 functions of 50,000
// locals each are 500 KB and minutes of CPU.
func TestTheLocalsLimit(t *testing.T) {
	per := 50_000
	n := limits.Locals / per
	for _, c := range []struct {
		wasm []byte
		over string
	}{
		{withLocals(n, per), ""},
		{withLocals(n+1, per), "the module declares 1050000 local variables, over the limit of 1000000 in all"},
		{withLocals(50_000, 50_000), "local variables, over the limit of 1000000 in all"},
	} {
		for _, step := range []int{len(c.wasm), 1, 4093} {
			err := streamed(c.wasm, step)
			var o *wasmshape.OverLimit
			switch {
			case c.over == "" && err != nil:
				t.Errorf("at the limit (step %d): %v", step, err)
			case c.over != "" && (!errors.As(err, &o) || o.What != wasmshape.Locals || !strings.Contains(err.Error(), c.over)):
				t.Errorf("over (step %d): %v, want %q", step, err, c.over)
			}
		}
	}
	// A (ref ...) local's heap type is read past, and its count counts.
	for _, ref := range []byte{0x63, 0x64} { // (ref null ht), (ref ht)
		code := append([]byte("\x00asm\x01\x00\x00\x00"), section(10, []byte{1, 8, 2, 1, ref, 0x70, 2, 0x7f, 0x01, 0x0b})...)
		if err := wasmshape.Check(code); err != nil {
			t.Errorf("a ref local (%#x): %v", ref, err)
		}
	}
	// A heap type read as a count would declare a million locals.
	typed := append([]byte("\x00asm\x01\x00\x00\x00"), section(10, []byte{1, 9, 2, 1, 0x64, 0xc0, 0x84, 0x3d, 1, 0x7f, 0x0b})...)
	if err := wasmshape.Check(typed); err != nil {
		t.Errorf("a (ref $t) local with a 3-byte type index: %v", err)
	}
	// A function that is all locals ends where its size says: framing
	// doesn't ask for code (the compiler does).
	allLocals := append([]byte("\x00asm\x01\x00\x00\x00"), section(10, []byte{1, 3, 1, 5, 0x7f})...)
	if err := wasmshape.Check(allLocals); err != nil {
		t.Errorf("a function of locals only: %v", err)
	}
}

// The modules built here are valid wasm: what the caps admit compiles.
func TestTheTestModulesAreValid(t *testing.T) {
	e := wasmtime.NewEngine()
	for _, sizes := range [][]int{{3}, {5, 100, 3}, many(1000, 3)} {
		if err := wasmtime.ModuleValidate(e, module(sizes...)); err != nil {
			t.Fatalf("%v: %v", sizes, err)
		}
	}
	if err := wasmtime.ModuleValidate(e, withLocals(3, 50_000)); err != nil {
		t.Fatalf("locals: %v", err)
	}
}

// A real bot passes, whole or streamed in any pieces.
func TestARealBotPasses(t *testing.T) {
	wasm, err := arena.Build("../../sdk/example")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []int{len(wasm), 1, 7, 4096} {
		if err := streamed(wasm, step); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
	}
}

// Bytes that are not a module's framing are ErrMalformed: every cut of a
// real module short of its end (which wasmtime refuses too), a wrong
// header, and sizes that do not add up.
func TestMalformed(t *testing.T) {
	good := module(5, 9, 3)
	// A cut where a section ends leaves whole sections: framed, if not
	// valid. Anywhere else it ends inside one.
	ends := map[int]bool{8: true}
	for at := 8; at < len(good); {
		size, n := 0, 0
		for shift := 0; ; shift += 7 {
			b := good[at+1+n]
			n++
			size |= int(b&0x7f) << shift
			if b < 0x80 {
				break
			}
		}
		at += 1 + n + size
		ends[at] = true
	}
	e := wasmtime.NewEngine()
	for cut := 0; cut < len(good); cut++ {
		if err := wasmshape.Check(good[:cut]); ends[cut] != (err == nil) || (err != nil && !errors.Is(err, wasmshape.ErrMalformed)) {
			t.Errorf("cut at %d of %d (a section's end: %v): %v", cut, len(good), ends[cut], err)
		}
		if !ends[cut] && wasmtime.ModuleValidate(e, good[:cut]) == nil {
			t.Errorf("wasmtime takes the cut at %d", cut)
		}
	}
	code := func(payload ...byte) []byte {
		return append([]byte("\x00asm\x01\x00\x00\x00"), section(10, payload)...)
	}
	for name, wasm := range map[string][]byte{
		"MZ":                             []byte("MZ\x90\x00\x03\x00\x00\x00"),
		"version 2":                      []byte("\x00asm\x02\x00\x00\x00"),
		"a section past the end":         append([]byte("\x00asm\x01\x00\x00\x00"), 1, 0x7f, 0),
		"a function past its section":    code(1, 9, 0, 0x0b),
		"bytes after the functions":      code(1, 2, 0, 0x0b, 0x01),
		"fewer functions than said":      code(2, 2, 0, 0x0b),
		"an empty code section":          code(),
		"a function of no bytes":         code(1, 0),
		"a 33-bit size":                  append([]byte("\x00asm\x01\x00\x00\x00"), 0, 0x80, 0x80, 0x80, 0x80, 0x10),
		"locals past the function's end": code(1, 3, 1, 0x80, 0x80),
		"a heap type of 6 bytes":         code(1, 10, 1, 1, 0x63, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00, 0x0b),
		"a six-byte size":                append([]byte("\x00asm\x01\x00\x00\x00"), 0, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00),
	} {
		if err := wasmshape.Check(wasm); !errors.Is(err, wasmshape.ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A function one byte longer than what is left of its section is
	// refused as that, not later as a section its functions don't fill.
	if err := wasmshape.Check(append(code(1, 3, 0, 0x0b), 0, 1, 0)); err == nil || !strings.Contains(err.Error(), "a function runs past the code section's end") {
		t.Errorf("a function a byte past its section: %v", err)
	}
	if err := wasmshape.Check([]byte("\x00asm\x01\x00\x00\x00")); err != nil {
		t.Errorf("the empty module: %v", err)
	}
}
