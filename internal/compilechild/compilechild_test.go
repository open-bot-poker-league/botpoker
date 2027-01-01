package compilechild

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmgen"
)

func TestMain(m *testing.M) {
	if began := os.Getenv(sleeperEnv); began != "" && os.Getenv(env) != "" {
		sleep(began)
	}
	if file := os.Getenv(tellerEnv); file != "" && os.Getenv(env) != "" {
		tells(file, tellerEnv)
	}
	Serve() // the children these tests start: this binary, run again
	if child := os.Getenv(parentEnv); child != "" {
		beParent(child)
	}
	os.Exit(testtier.Main(m))
}

// parentEnv makes this binary a parent that compiles with the child it
// names, for a test to kill.
const parentEnv = "OBPL_TEST_PARENT"

func beParent(child string) {
	executable = func() (string, error) { return child, nil }
	CompileWithin(context.Background(), []byte("\x00asm\x01\x00\x00\x00"), Limits{Time: time.Minute, Memory: limits.CompileMemory, Threads: 1, Compiled: limits.CompiledBytes})
	os.Exit(0)
}

// sleeperEnv makes this binary, started as a child, one that never compiles:
// it makes the file named, and after half a minute writes there that it ends.
const sleeperEnv = "OBPL_TEST_SLEEPER"

// tellerEnv makes this binary, started as a child, write to the file
// named, before it compiles, what tells says.
const tellerEnv = "OBPL_TEST_TELLER"

// tells writes to file, for a test, which of two facts hold of this process's
// environment: that it names the token, and that it has mark.
func tells(file, mark string) {
	var found []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, credentials.TokenEnv) {
			found = append(found, "token")
		}
		if name == mark && value == file {
			found = append(found, "marker")
		}
	}
	os.WriteFile(file, []byte(strings.Join(found, " ")), 0o600)
}

func sleep(began string) {
	if err := os.WriteFile(began, nil, 0o644); err != nil {
		os.Exit(failed)
	}
	time.Sleep(30 * time.Second)
	os.WriteFile(began, []byte("ended"), 0o644)
	os.Exit(failed)
}

func example(t *testing.T) []byte {
	t.Helper()
	wasm, err := arena.Build("../../sdk/example")
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}

// A bot compiled in a child is the bot compiled here: the same module,
// and it loads and answers the host's ABI check.
func TestABotCompiledInAChildRuns(t *testing.T) {
	wasm := example(t)
	p, err := Compile(context.Background(), wasm)
	if err != nil {
		t.Fatal(err)
	}
	here, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	if p.SHA256() != here.SHA256() || p.MemoryMinimum() != here.MemoryMinimum() {
		t.Fatalf("child %s %d, here %s %d", p.SHA256(), p.MemoryMinimum(), here.SHA256(), here.MemoryMinimum())
	}
	if _, f, err := p.CheckABI(arena.Limits{}, nil); err != nil || f != nil {
		t.Fatalf("%v %v", err, f)
	}
}

// What the arena refuses, the child refuses with the arena's own words;
// a module past the limits on its shape is refused before any child
// starts.
func TestRefusalsAreTheArenas(t *testing.T) {
	for name, wasm := range map[string][]byte{
		"no exports":                     []byte("\x00asm\x01\x00\x00\x00"),
		"a type of the collected memory": append([]byte("\x00asm\x01\x00\x00\x00"), 1, 4, 1, 0x5e, 0x78, 0),
		"invalid code":                   append([]byte("\x00asm\x01\x00\x00\x00"), 10, 4, 1, 2, 0, 0xff),
	} {
		_, want := arena.Compile(wasm)
		_, got := Compile(context.Background(), wasm)
		if want == nil || got == nil || got.Error() != want.Error() {
			t.Errorf("%s: child %v; here %v", name, got, want)
		}
	}
	began := time.Now()
	_, err := CompileWithin(context.Background(), wasmgen.ManyFunctions(limits.Functions+1), Limits{Time: time.Nanosecond}) // no child could start in that
	if err == nil || !strings.Contains(err.Error(), "functions, over the limit") || time.Since(began) > time.Second {
		t.Fatalf("%v after %v", err, time.Since(began))
	}
}

// A compile past its time is stopped there and refused, saying so and
// naming the limit; the caller is not held past it. The child's file shows
// that, however slow the computer: a child left to its end says so there, and
// one with no file had not begun, so the next is given longer.
func TestACompilePastItsTimeIsStopped(t *testing.T) {
	wasm := example(t)
	file := filepath.Join(t.TempDir(), "began")
	t.Setenv(sleeperEnv, file)
	for limit := time.Second / 4; ; limit *= 2 {
		_, err := CompileWithin(context.Background(), wasm, Limits{Time: limit, Memory: limits.CompileMemory, Threads: 1, Compiled: limits.CompiledBytes})
		if err == nil || !strings.Contains(err.Error(), "compiling the module took longer than ") || !strings.Contains(err.Error(), "docs/runtime.md") {
			t.Fatalf("within %v: %v", limit, err)
		}
		if b, err := os.ReadFile(file); err == nil {
			if len(b) > 0 {
				t.Fatalf("with a limit of %v the child was left to its end", limit)
			}
			return
		}
	}
}

// Limits read as docs/runtime.md writes them.
func TestLimitsReadAsTheDocsWriteThem(t *testing.T) {
	for got, want := range map[string]string{
		seconds(limits.CompileSeconds * time.Second): "60 s",
		seconds(time.Millisecond):                    "0.001 s",
		bytesOf(limits.CompileMemory):                "2 GiB",
		bytesOf(256 << 20):                           "256 MiB",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// The child doesn't get the coach's token, and gets the rest of the
// environment.
func TestTheChildGetsNoToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "found")
	t.Setenv(tellerEnv, file)
	t.Setenv(credentials.TokenEnv, "a token")
	Compile(t.Context(), []byte("\x00asm\x01\x00\x00\x00")) // no bot: only the child's start matters
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "marker" {
		t.Errorf("the child's environment has %q, want only the marker", got)
	}
}

// A child that can't be started is this computer's failure, not the
// module's.
func TestAChildThatCannotStartIsThisComputers(t *testing.T) {
	wasm := example(t)
	old := executable
	executable = func() (string, error) { return "/nonexistent/botpoker", nil }
	defer func() { executable = old }()
	_, err := Compile(context.Background(), wasm)
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("%T %v", err, err)
	}
}

// A failed executable lookup gives *exec.Error even on Unix, where a
// missing absolute path normally gives *fs.PathError directly.
func TestAChildLookupFailureIsThisComputers(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	old := executable
	executable = func() (string, error) { return "obpl-missing-compile-helper", nil }
	defer func() { executable = old }()
	_, err := Compile(context.Background(), []byte("\x00asm\x01\x00\x00\x00"))
	var ee *exec.Error
	if !errors.As(err, &ee) {
		t.Fatalf("wanted a failed executable lookup, got %T %v", err, err)
	}
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("wanted a local path error, got %T %v", err, err)
	}
}

// The costly module, under its own deadline: refused at the deadline,
// not at the end of its compile.
func TestACostlyModuleIsStoppedAtTheDeadline(t *testing.T) {
	testtier.Push(t)
	wasm := wasmgen.SlowToCompile()
	if err := arena.CheckShape(wasm); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err := CompileWithin(context.Background(), wasm, Limits{Time: time.Second, Memory: limits.CompileMemory, Threads: limits.CompileThreads, Compiled: limits.CompiledBytes})
	if err == nil || !strings.Contains(err.Error(), "took longer than 1 s on this computer") {
		t.Fatalf("%v", err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("refused after %v", took)
	}
}

// On Linux, the costly module past its memory: refused as that.
func TestACostlyModuleIsStoppedAtItsMemory(t *testing.T) {
	testtier.Push(t)
	if runtime.GOOS != "linux" {
		t.Skip("only Linux enforces the memory limit")
	}
	if raceBuilt {
		// The child is this test binary, and a -race binary's
		// ThreadSanitizer maps its shadow memory as data at start: under
		// a 256 MiB RLIMIT_DATA it dies (exit 66) before compiling
		// anything. botpoker is never built with -race.
		t.Skip("a -race child can't start under a memory limit")
	}
	_, err := CompileWithin(context.Background(), wasmgen.SlowToCompile(), Limits{Time: time.Minute, Memory: 256 << 20, Threads: limits.CompileThreads, Compiled: limits.CompiledBytes})
	if err == nil || !strings.Contains(err.Error(), "needed more than 256 MiB of memory") {
		t.Fatalf("%v", err)
	}
}
