// Package compilechild compiles a bot's module in a process of its own,
// so that what compiling it costs is bounded: a compile that takes longer
// than limits.CompileSeconds, or (on Linux) needs more than
// limits.CompileMemory of memory, is stopped and the module refused, and
// of the compiled module the child sends back the parent keeps no more
// than limits.CompiledBytes. The child compiles on limits.CompileThreads
// threads, so on a system that enforces no memory limit it holds no more
// than that many functions' compiles at once.
//
// This bounds resources; it does not isolate. The child is the program
// itself, run again, and the parent loads the machine code it sends back
// as its own (arena.Deserialize, which is safe only for trusted input):
// it trusts the compiler, as compiling in-process would. Nor does the
// child's time limit bound the parent's: reading the module, loading what
// the child sent and waiting for the child to end come on top.
//
// The child's main must call Serve first (as must a test binary's
// TestMain, for tests that compile this way).
package compilechild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// env marks the child, and gives it its memory limit in bytes.
const env = "OBPL_COMPILE_CHILD"

// stopEnv gives the child the time after which it stops itself
// (time.ParseDuration's form): its time limit and then stopGrace. The
// parent kills it at its time limit; this is for a parent that can't,
// having been killed itself.
const stopEnv = "OBPL_COMPILE_STOP"

// stopGrace is how much longer than its time limit a child gives itself.
const stopGrace = 5 * time.Second

// Limits are what a child's compile may take.
type Limits struct {
	Time     time.Duration
	Memory   uint64 // bytes; enforced on Linux only
	Threads  int
	Compiled int // bytes of compiled module the parent takes back
}

// Default is the limits Compile uses: those of package limits. Tests set
// others.
var Default = Limits{
	Time:     limits.CompileSeconds * time.Second,
	Memory:   limits.CompileMemory,
	Threads:  limits.CompileThreads,
	Compiled: limits.CompiledBytes,
}

// Compile is wasm's program, compiled in a child process within Default
// (arena.Compile's checks and errors, and three of its own: past the time
// limit, past the memory limit, compiled past CompiledBytes). A module
// past the limits on its shape is refused here, before any child starts.
// A failure that says nothing about the module is an *fs.PathError, this
// computer's: the child can't be started (it is out of open files, say),
// fails at its own work, is killed by something else, or sends an answer
// that does not load. If ctx ends first, the child is killed and waited
// for, and the error is ctx's.
func Compile(ctx context.Context, wasm []byte) (*arena.Program, error) {
	return CompileWithin(ctx, wasm, Default)
}

// CompileWithin is Compile within l.
func CompileWithin(ctx context.Context, wasm []byte, l Limits) (*arena.Program, error) {
	if err := arena.CheckShape(wasm); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	self, err := executable()
	if err != nil {
		return nil, local(err)
	}
	timed, cancel := context.WithTimeout(ctx, l.Time)
	defer cancel()
	cmd := exec.CommandContext(timed, self)
	cmd.Env = append(credentials.ChildEnv(), env+"="+strconv.FormatUint(l.Memory, 10), stopEnv+"="+(l.Time+stopGrace).String(),
		"RAYON_NUM_THREADS="+strconv.Itoa(l.Threads))
	cmd.SysProcAttr = dieWithParent()
	cmd.Stdin = bytes.NewReader(wasm)
	out, errw := &limitedBuffer{n: l.Compiled}, &limitedBuffer{n: 64 << 10}
	cmd.Stdout, cmd.Stderr = out, errw
	cmd.WaitDelay = time.Second
	began := time.Now()
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err() // the caller stopped it: no fault of the module's
	case timed.Err() != nil:
		return nil, fmt.Errorf("arena: compiling the module took longer than %s on this computer, the limit (under File and compile limits in docs/runtime.md). A busy computer compiles slower",
			seconds(l.Time))
	case out.over:
		return nil, fmt.Errorf("arena: the module compiled to more than %s, the limit (under File and compile limits in docs/runtime.md)", bytesOf(uint64(l.Compiled)))
	case err == nil:
		p, err := arena.Deserialize(wasm, out.b.Bytes())
		if err != nil { // the child is this program: its answer not loading is this computer's trouble
			return nil, local(fmt.Errorf("the compiled module it sent back does not load: %w", err))
		}
		return p, nil
	case !errors.As(err, &exit): // no child ended by itself: it didn't start, or its pipes failed
		return nil, local(err)
	case exit.ExitCode() == refused:
		return nil, errors.New(errw.b.String())
	case exit.ExitCode() == failed || killed(exit):
		return nil, local(fmt.Errorf("%w: %s", exit, lastLine(errw.b.String())))
	case outOfMemory(errw.b.String()):
		return nil, fmt.Errorf("arena: compiling the module needed more than %s of memory, the limit (under File and compile limits in docs/runtime.md)", bytesOf(l.Memory))
	default:
		return nil, fmt.Errorf("arena: the compile stopped after %s: %s: %s", time.Since(began).Round(time.Millisecond), exit, lastLine(errw.b.String()))
	}
}

// local is err, a failure of this computer's or of botpoker's own, as the
// *fs.PathError that callers know those by.
func local(err error) error {
	return &os.PathError{Op: "compile", Path: "this program", Err: err}
}

// killed is whether something else ended the child: the system, short of
// memory, or someone. A crash of the compiler's own ends it by other signals.
func killed(exit *exec.ExitError) bool {
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && (ws.Signal() == syscall.SIGKILL || ws.Signal() == syscall.SIGTERM)
}

// executable is the program to run as the child: this one.
var executable = os.Executable

// The child's exit codes. What it has to say is on its standard error.
const (
	failed  = 1 // it could not do its own work, whatever the module
	refused = 3 // it refused the module: the reason
)

// outOfMemory says whether a child's standard error shows it ran out of
// memory: Rust's allocator (the compiler) or Go's runtime said so.
func outOfMemory(stderr string) bool {
	return strings.Contains(stderr, "memory allocation of") || strings.Contains(stderr, "out of memory") ||
		strings.Contains(stderr, "cannot allocate memory")
}

// seconds is d as the docs write a time limit: "60 s", "0.001 s".
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + " s"
}

// bytesOf is n as the docs write a memory limit: "2 GiB", "256 MiB".
func bytesOf(n uint64) string {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return fmt.Sprintf("%d GiB", n>>30)
	}
	return fmt.Sprintf("%d MiB", n>>20)
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if s == "" {
		return "(it said nothing)"
	}
	return botlabel.Escape(s[:min(len(s), 1<<10)]) // a compiler's crash may quote the module
}

// limitedBuffer keeps the first n bytes written to it, and says whether
// more came. It takes the rest and drops it, so the child is not stopped
// writing: the time limit ends it.
type limitedBuffer struct {
	b    bytes.Buffer
	n    int
	over bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	room := max(l.n-l.b.Len(), 0)
	l.b.Write(p[:min(room, len(p))])
	l.over = l.over || len(p) > room
	return len(p), nil
}

// Serve, in a child Compile started, compiles the module on standard
// input, writes it to standard output and exits; elsewhere it returns at
// once. A program that compiles this way calls it first in main.
//
// A child whose parent is killed is killed with it on Linux
// (dieWithParent); everywhere, it stops itself once the time stopEnv
// gives has passed.
func Serve() {
	mem, ok := os.LookupEnv(env)
	if !ok {
		return
	}
	if d, err := time.ParseDuration(os.Getenv(stopEnv)); err == nil {
		time.AfterFunc(d, func() {
			fmt.Fprintf(os.Stderr, "compilechild: still compiling after %s: stopping\n", d)
			os.Exit(failed)
		})
	}
	os.Exit(serve(mem, os.Stdin, os.Stdout, os.Stderr))
}

func serve(mem string, in io.Reader, out, errw io.Writer) int {
	n, err := strconv.ParseUint(mem, 10, 64)
	if err != nil {
		fmt.Fprintf(errw, "compilechild: %s=%q is not a number of bytes\n", env, mem)
		return failed
	}
	if err := limitMemory(n); err != nil {
		fmt.Fprintln(errw, "compilechild: setting the memory limit:", err)
		return failed
	}
	if err := noCoreDump(); err != nil {
		fmt.Fprintln(errw, "compilechild: turning off core dumps:", err)
		return failed
	}
	wasm, err := io.ReadAll(in)
	if err != nil {
		fmt.Fprintln(errw, "compilechild: reading the module:", err)
		return failed
	}
	b, err := arena.CompileSerialized(wasm)
	if err != nil {
		io.WriteString(errw, err.Error()) // as it is: Compile's error, word for word
		return refused
	}
	if _, err := out.Write(b); err != nil {
		fmt.Fprintln(errw, "compilechild: writing the compiled module:", err)
		return failed
	}
	return 0
}
