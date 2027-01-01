package arena

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/wasmgen"
	"github.com/open-bot-poker-league/botpoker/internal/wasmshape"
)

// A module past a cap on what it may cost to compile is refused before
// anything compiles it, naming the cap: a million functions in 4 MB,
// which would take seconds of the machine's every core and gigabytes to
// compile, is refused at once.
func TestCompileRefusesAModulePastACapBeforeCompiling(t *testing.T) {
	t.Parallel()
	began := time.Now()
	_, err := Compile(wasmgen.ManyFunctions(1_000_000))
	var over *wasmshape.OverLimit
	if !errors.As(err, &over) || over.Limit != limits.Functions || !strings.HasPrefix(err.Error(), "arena: the module has ") {
		t.Fatalf("%v", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("refusing it took %v", took)
	}
	// Bytes that are not a module's framing say so, as wasmtime would.
	if _, err := Compile([]byte("\x00asm\x01\x00\x00\x00\x0a\x7f")); err == nil || !strings.HasPrefix(err.Error(), "arena: not a valid WebAssembly module: ") {
		t.Fatalf("%v", err)
	}
}
