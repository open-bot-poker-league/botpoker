package arena

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/wasmshape"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// tick is how often the wall-clock deadlines are checked: wasmtime's epoch
// advances once a tick, and a deadline is a count of ticks.
const tick = 10 * time.Millisecond

// stall is how long the ticker may go without a tick before the process
// counts as having stood still (a frozen process, a computer that slept):
// a hundred ticks, far more than a busy computer costs it, and a fifth of a
// decision's time.
const stall = time.Second

// stoodStill is when the last stall ended, since epochStart; 0 for none.
var stoodStill atomic.Int64

// stalledSince is whether a stall ended after from.
func stalledSince(from time.Time) bool {
	at := time.Duration(stoodStill.Load())
	return at > 0 && at > from.Sub(epochStart)
}

// StoodStillSince is whether this process stood still for a while after
// from. A stall that has just ended counts before the ticker has seen it.
func StoodStillSince(from time.Time) bool {
	return stalledSince(from) || time.Since(epochStart)-time.Duration(epochSeen.Load())*tick > stall
}

// The epoch counts whole ticks of wall-clock time since epochStart. The
// ticker raises it to that count, catching up after a stall, and never
// past it, so the epoch reaches k no sooner than k ticks after epochStart.
// epochSeen follows the engine's epoch, raised after it, so it is never
// above it.
var (
	epochStart = time.Now()
	epochSeen  atomic.Uint64
)

// runtime is the one wasmtime engine and WASI linker every bot shares.
type runtime struct {
	engine *wasmtime.Engine
	linker *wasmtime.Linker
}

// engineSettings names the settings engineConfig gives the engine, in a
// compile cache's key (CacheCompiles): change one, change the other.
// wasmtime refuses to load code compiled with other settings for most of
// them, but not all (Cranelift's optimization level, for one): for a
// setting it doesn't check, this list is the only guard.
var engineSettings = []string{"consume-fuel", "epoch-interruption", "relaxed-simd-deterministic", "no-gc"}

// engineConfig is the settings every bot's engine has.
func engineConfig() *wasmtime.Config {
	cfg := wasmtime.NewConfig()
	cfg.SetConsumeFuel(true)
	cfg.SetEpochInterruption(true)
	cfg.SetWasmRelaxedSIMDDeterministic(true) // the same answers on every machine
	cfg.SetGCSupport(false)                   // a second memory, which Limits.MemoryBytes doesn't count (errCollected)
	return cfg
}

var shared = sync.OnceValues(func() (*runtime, error) {
	e := wasmtime.NewEngineWithConfig(engineConfig())
	l := wasmtime.NewLinker(e)
	if err := defineImports(l); err != nil {
		return nil, err
	}
	go func() {
		last := time.Since(epochStart)
		for range time.Tick(tick) {
			now := time.Since(epochStart)
			if now-last > stall {
				stoodStill.Store(int64(now)) // before the epoch stops a bot for it
			}
			last = now
			catchUp(&epochSeen, now, e.IncrementEpoch)
		}
	}()
	return &runtime{engine: e, linker: l}, nil
})

// catchUp raises the epoch, through inc, to the whole ticks in since, and
// never past them; seen counts the raises, each after its inc.
func catchUp(seen *atomic.Uint64, since time.Duration, inc func()) {
	for want := uint64(since / tick); seen.Load() < want; {
		inc()
		seen.Add(1)
	}
}

// deadlineTicks is the ticks to wait, from an epoch of at least seen, until
// the epoch reaches its first count at or past from+d (from and the
// result's wall times measured since epochStart), for
// Store.SetEpochDeadline: the engine reaches it no sooner than d after
// from, and about a tick later at most, unless the ticker stalls.
//
// Counting ticks from the engine's epoch, as d's ticks plus one, could
// stop a bot early: a tick the ticker had yet to deliver, under load,
// counted as a whole tick passed (a 100 ms deadline stopped at 98 ms).
func deadlineTicks(from, d time.Duration, seen uint64) uint64 {
	at := uint64((from + d + tick - 1) / tick)
	if at <= seen {
		return 1
	}
	return at - seen
}

// Program is a compiled bot module, checked against the ABI. One Program
// starts any number of Bots, concurrently.
type Program struct {
	module *wasmtime.Module
	sha256 string
	code   atomic.Int64 // CodeBytes, once it is known
}

// SHA256 is the module's sha256, in hex: what plays, for a record.
func (p *Program) SHA256() string { return p.sha256 }

// MemoryMinimum is the linear memory the module's exported memory starts
// with, in bytes (0 if it exports none): a limit below it fails every
// start.
func (p *Program) MemoryMinimum() uint64 {
	for _, e := range p.module.Exports() {
		if e.Name() == "memory" {
			if m := e.Type().MemoryType(); m != nil {
				return m.Minimum() * 64 << 10
			}
		}
	}
	return 0
}

// Compile checks and compiles a bot module, in this process. It is
// rejected if its code is past the limits on its shape (CheckShape),
// before anything compiles it; if it is not valid wasm; if it imports
// anything but the WASI preview 1 functions; or if it does not export
// what the ABI asks (package abi). Nothing bounds the compile's time or
// memory here: for a module from anyone else, compile it in a process
// of its own (package compilechild). In a test binary that called
// CacheCompiles, a module compiled before is taken back from the cache.
func Compile(wasm []byte) (*Program, error) {
	if c := cache.Load(); c != nil {
		return c.compile(wasm)
	}
	m, err := compile(wasm)
	if err != nil {
		return nil, err
	}
	return program(wasm, m), nil
}

// CheckShape refuses a module whose code is past the limits on its
// shape (package wasmshape), as Compile would, without compiling it.
func CheckShape(wasm []byte) error {
	if err := wasmshape.Check(wasm); errors.Is(err, wasmshape.ErrMalformed) {
		return fmt.Errorf("arena: not a valid WebAssembly module: %w", err)
	} else if err != nil {
		return fmt.Errorf("arena: %w", err)
	}
	return nil
}

// CompileSerialized is Compile's work for a process that compiles a
// module for another (package compilechild): the module checked and
// compiled, as bytes Deserialize takes back in a process with this
// build of the arena. Its error is ErrNoMemory (errors.Is) if the system
// refused it memory.
func CompileSerialized(wasm []byte) ([]byte, error) {
	m, err := compile(wasm)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	b, err := serialize(m)
	if refusedCompile(err) {
		return nil, fmt.Errorf("arena: compiling the module: %w", ErrNoMemory)
	}
	return b, err
}

// refusedCompile is whether err, the compiler's, is the system refusing it
// memory. That ends the text then; before the end, a text may quote the module.
func refusedCompile(err error) bool {
	if err == nil {
		return false
	}
	text := strings.TrimSpace(err.Error())
	last := text[max(0, strings.LastIndexByte(text, '(')):]
	return strings.IndexByte(last, ')') == len(last)-1 && noMemory(errors.New(last)) || compilerStarved.MatchString(text)
}

// compilerStarved is how the compiler says it where it has no error of the
// system's.
var compilerStarved = regexp.MustCompile(`(^|\n|: )out of memory \(failed to allocate \d+ bytes\)$`)

// Deserialize is the program of wasm from what CompileSerialized made of
// it. b must come from CompileSerialized in this build, and is trusted:
// it is machine code.
func Deserialize(wasm, b []byte) (*Program, error) {
	sum := sha256.Sum256(wasm)
	return DeserializeAs(hex.EncodeToString(sum[:]), b)
}

// Serialize is p as Deserialize takes it back.
func (p *Program) Serialize() ([]byte, error) {
	b, err := p.module.Serialize()
	if err == nil {
		p.code.Store(int64(len(b)))
	}
	return b, err
}

// CodeBytes is the size of the compiled module: what Serialize gives. It is
// known at once for a program that was deserialized, as botpoker's are.
func (p *Program) CodeBytes() (uint64, error) {
	if p.code.Load() == 0 {
		if _, err := p.Serialize(); err != nil {
			return 0, err
		}
	}
	return uint64(p.code.Load()), nil
}

// ErrNoMemory is a compiled module that this computer has no memory to load.
var ErrNoMemory = errors.New("this computer has too little free memory to load the compiled bot")

// notLoaded is err, the runtime's, of a compiled module that would not load:
// ErrNoMemory if that is the system refusing it memory.
func notLoaded(err error) error {
	if noMemory(err) {
		return ErrNoMemory
	}
	return fmt.Errorf("arena: the compiled module would not load: %w", err)
}

// NoProcess is this computer refusing to start a process, for want of memory, a
// process or a thread. Err is the system's error.
type NoProcess struct{ Err error }

func (e *NoProcess) Error() string { return e.Err.Error() }
func (e *NoProcess) Unwrap() error { return e.Err }

// StartError is err, from the start of a process, as a *NoProcess if it is one.
// It goes by the error itself, never by its text. Only the start knows: the
// same error of a file, say, is no want of memory.
func StartError(err error) error {
	if errors.Is(err, syscall.EAGAIN) || slices.ContainsFunc(memoryCodes(), func(n int) bool { return errors.Is(err, syscall.Errno(n)) }) {
		return &NoProcess{err}
	}
	return err
}

// Refused is whether err is this computer refusing memory for a bot
// (ErrNoMemory), or a process for one (NoProcess).
func Refused(err error) bool {
	return errors.Is(err, ErrNoMemory) || errors.As(err, new(*NoProcess))
}

// noMemory is whether err, the runtime's, is the system refusing it memory. Such
// an error has only a text.
func noMemory(err error) bool {
	return slices.ContainsFunc(memoryCodes(), func(n int) bool { return strings.Contains(err.Error(), fmt.Sprintf("%s%d)", systemError, n)) })
}

// memoryCodes are the system's error numbers for memory it refuses.
func memoryCodes() []int {
	if goruntime.GOOS == "windows" {
		return []int{8, 14, 1455} // not enough memory, out of memory, paging file too small
	}
	return []int{12} // ENOMEM
}

// deserialize is the runtime's; a test sets another.
var deserialize = wasmtime.NewModuleDeserialize

// DeserializeAs is Deserialize for a process that was given the compiled
// module and the module's sha256, but not the module.
func DeserializeAs(sha string, b []byte) (*Program, error) {
	rt, err := shared()
	if err != nil {
		return nil, err
	}
	m, err := deserialize(rt.engine, b)
	if err != nil {
		return nil, notLoaded(err)
	}
	if err := checkModule(m); err != nil {
		return nil, err
	}
	p := &Program{module: m, sha256: sha}
	p.code.Store(int64(len(b)))
	return p, nil
}

// errCollected refuses a module that needs WebAssembly's garbage-collected
// memory: its structs and arrays, a host's references, or an exception to throw.
var errCollected = errors.New("arena: the module uses garbage-collected memory, external references (externref) or WebAssembly exceptions, which a bot may not use: its linear memory is the only one a table counts. Build it without them")

// newModule and serialize are the runtime's; a test sets others.
var (
	newModule = wasmtime.NewModule
	serialize = (*wasmtime.Module).Serialize
)

// compile is wasm checked (CheckShape, checkModule) and compiled.
func compile(wasm []byte) (*wasmtime.Module, error) {
	rt, err := shared()
	if err != nil {
		return nil, err
	}
	if err := CheckShape(wasm); err != nil {
		return nil, err
	}
	if err := checkTags(wasm); err != nil {
		return nil, err
	}
	m, err := newModule(rt.engine, wasm)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "gc types") {
		return nil, errCollected
	}
	if refusedCompile(err) {
		return nil, fmt.Errorf("arena: compiling the module: %w", ErrNoMemory)
	}
	if err != nil {
		return nil, fmt.Errorf("arena: not a valid WebAssembly module: %s", lines(err.Error())) // it may name the module's functions
	}
	if err := checkModule(m); err != nil {
		return nil, err
	}
	return m, nil
}

func program(wasm []byte, m *wasmtime.Module) *Program {
	sum := sha256.Sum256(wasm)
	return &Program{module: m, sha256: hex.EncodeToString(sum[:])}
}

// checkModule refuses a module that imports anything but the WASI preview
// 1 functions and the ABI's, or does not export what the ABI asks.
func checkModule(m *wasmtime.Module) error {
	for _, imp := range m.Imports() {
		name := ""
		if imp.Name() != nil {
			name = *imp.Name()
		}
		_, wasi := wasiFuncs[name]
		switch {
		case imp.Module() == wasiModule && wasi:
		case imp.Module() == abi.ImportModule && name == abi.ImportRand:
			if got := externSig(imp.Type()); got != "(i32, i32) -> (i32)" {
				return fmt.Errorf("arena: the module imports %s.%s as %s", shown(imp.Module()), shown(name), got)
			}
		default:
			return importError(imp.Module(), name)
		}
	}
	want := map[string]string{
		"memory":         "memory",
		"_initialize":    "() -> ()",
		abi.ExportABI:    "() -> (i32)",
		abi.ExportBuffer: "() -> (i32)",
		abi.ExportStart:  "() -> (i64)",
		abi.ExportAct:    "(i32) -> (i64)",
	}
	for _, exp := range m.Exports() {
		if exp.Name() == abi.ExportStateLayout {
			if got := externSig(exp.Type()); got != "() -> (i32)" {
				return fmt.Errorf("arena: the module exports %s as %s, want () -> (i32)", exp.Name(), got)
			}
		}
		if w, ok := want[exp.Name()]; ok {
			if got := externSig(exp.Type()); got != w {
				return fmt.Errorf("arena: the module exports %s as %s, want %s", exp.Name(), got, w)
			}
			delete(want, exp.Name())
		}
	}
	if len(want) > 0 {
		missing := slices.Sorted(func(yield func(string) bool) {
			for k := range want {
				if !yield(k) {
					return
				}
			}
		})
		hint := ""
		if slices.Contains(missing, "_initialize") {
			hint = " (build a Go bot with -buildmode=c-shared: see package wasmbot)"
		}
		return fmt.Errorf("arena: the module does not export %s%s", strings.Join(missing, ", "), hint)
	}
	return nil
}

// shown is a name of the module's in an error.
func shown(name string) string { return cut(oneLine(name), 100) }

// externSig is an export's type as "memory" or "(i32, i64) -> (i64)".
func externSig(t *wasmtime.ExternType) string {
	if t.MemoryType() != nil {
		return "memory"
	}
	f := t.FuncType()
	if f == nil {
		return "not a function"
	}
	list := func(vs []*wasmtime.ValType) string {
		s := make([]string, len(vs))
		for i, v := range vs {
			switch k := v.Kind(); k {
			case wasmtime.KindI32, wasmtime.KindI64, wasmtime.KindF32, wasmtime.KindF64:
				s[i] = k.String()
			default:
				s[i] = "other" // String panics on kinds it does not know (v128)
			}
		}
		return "(" + strings.Join(s, ", ") + ")"
	}
	return list(f.Params()) + " -> " + list(f.Results())
}
